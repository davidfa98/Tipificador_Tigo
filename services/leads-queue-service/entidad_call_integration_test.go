package main

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/governance"
)

// Pruebas de las entidades de Call Center (ABAI, Emtelco y la general) en la
// cola y en la gestión, y del motivo de escalamiento al registrar. Usan la
// misma base y la misma variable TEST_DATABASE_URL que las demás pruebas de
// integración del servicio.

// callEntityIDs devuelve los dos aliados del catálogo y la entidad general.
func callEntityIDs(t *testing.T, a *app, ctx context.Context) (abai, emtelco, general int64) {
	t.Helper()
	if err := a.pool.QueryRow(ctx, `
		SELECT (SELECT id FROM catalog_items WHERE catalog_type = 'ENTIDAD' AND code = 'ABAI'),
		       (SELECT id FROM catalog_items WHERE catalog_type = 'ENTIDAD' AND code = 'EMTELCO'),
		       (SELECT id FROM catalog_items WHERE catalog_type = 'ENTIDAD' AND alcance_general ORDER BY id LIMIT 1)`).
		Scan(&abai, &emtelco, &general); err != nil {
		t.Fatalf("faltan las entidades de Call Center en el catálogo: %v", err)
	}
	return abai, emtelco, general
}

func setCallEntity(t *testing.T, a *app, ctx context.Context, userID int64, entidad *int64) {
	t.Helper()
	if _, err := a.pool.Exec(ctx, `UPDATE users SET entidad_call_id = $2::bigint WHERE id = $1::bigint`, userID, entidad); err != nil {
		t.Fatal(err)
	}
}

// callEntityOf devuelve la entidad de Call Center que tiene una solicitud.
func callEntityOf(t *testing.T, a *app, ctx context.Context, id int64) *int64 {
	t.Helper()
	var entidad *int64
	if err := a.pool.QueryRow(ctx, `SELECT entidad_call_id FROM solicitudes_cancelacion WHERE id = $1::bigint`, id).Scan(&entidad); err != nil {
		t.Fatal(err)
	}
	return entidad
}

func wantCallEntity(t *testing.T, a *app, ctx context.Context, what string, id int64, want *int64) {
	t.Helper()
	got := callEntityOf(t, a, ctx, id)
	if (got == nil) != (want == nil) || (got != nil && *got != *want) {
		g, w := "ninguna", "ninguna"
		if got != nil {
			g = fmt.Sprint(*got)
		}
		if want != nil {
			w = fmt.Sprint(*want)
		}
		t.Fatalf("%s: la solicitud %d quedó con la entidad %s, se esperaba %s", what, id, g, w)
	}
}

// La cola es compartida: una solicitud pendiente le aparece a los asesores de
// ABAI y a los de Emtelco que atienden esa operación. Quien la toma la deja en
// su entidad, y desde ahí la otra entidad no la ve ni la toca. Si vuelve a la
// cola, vuelve a ser de todos.
func TestColaCompartidaEntreEntidadesDeCallCenter(t *testing.T) {
	a, ctx := testApp(t)
	op, otraOp := testEntities(t, a, ctx)
	abai, emtelco, _ := callEntityIDs(t, a, ctx)
	u := callUsers(t, a, ctx, &op.id, &op.id, &op.id, &otraOp.id, nil)
	deAbai, deEmtelco, sinEntidadCall, abaiOtraOp, tienda := u[0], u[1], u[2], u[3], u[4]
	setCallEntity(t, a, ctx, deAbai, &abai)
	setCallEntity(t, a, ctx, deEmtelco, &emtelco)
	setCallEntity(t, a, ctx, sinEntidadCall, nil)
	setCallEntity(t, a, ctx, abaiOtraOp, &abai)
	p := newAPI(t, a)
	tokAbai, tokEmtelco := p.token(deAbai, auth.RoleAsesorCall), p.token(deEmtelco, auth.RoleAsesorCall)
	tokSin, tokOtraOp := p.token(sinEntidadCall, auth.RoleAsesorCall), p.token(abaiOtraOp, auth.RoleAsesorCall)

	lf := newLeadFactory(t, a, ctx, tienda)
	l1, l2, l3 := lf.add(op.id), lf.add(op.id), lf.add(op.id)
	deOtraOp := lf.add(otraOp.id)
	todas := []int64{l1.id, l2.id, l3.id}

	// Pendientes: las ven los dos aliados, en el mismo orden FIFO.
	for name, tok := range map[string]string{"ABAI": tokAbai, "Emtelco": tokEmtelco} {
		ids, _, out, _ := p.queueIDs(tok)
		if !slices.Equal(ids, todas) || out["total_pendientes"] != float64(3) {
			t.Fatalf("la cola de %s debía traer las tres pendientes: %v", name, ids)
		}
	}
	for _, l := range todas {
		wantCallEntity(t, a, ctx, "una pendiente no es de ninguna entidad", l, nil)
	}
	// La operación sigue mandando: el asesor de ABAI que atiende la otra
	// operación solo ve la de esa operación.
	if ids, _, _, _ := p.queueIDs(tokOtraOp); !slices.Equal(ids, []int64{deOtraOp.id}) {
		t.Fatalf("la cola compartida no debe saltarse la operación: %v", ids)
	}
	// Un asesor de Call Center sin entidad asignada no ve ni toma nada.
	ids, _, out, _ := p.queueIDs(tokSin)
	if aviso, _ := out["aviso"].(string); len(ids) != 0 || !strings.Contains(aviso, "entidad") {
		t.Fatalf("un asesor sin entidad de Call Center no debía ver la cola: %v %v", ids, out)
	}
	code, out, _ := p.call(tokSin, http.MethodPost, "/api/queue/take-next", nil)
	wantUnassigned(t, "la toma automática", code, out)
	code, out, _ = p.call(tokSin, http.MethodPost, fmt.Sprintf("/api/queue/%d/take", l1.id), nil)
	wantUnassigned(t, "la toma manual", code, out)

	// ABAI toma la más antigua: queda en ABAI.
	if code, out, _ := p.call(tokAbai, http.MethodPost, "/api/queue/take-next", nil); code != http.StatusOK || idOf(out) != l1.id {
		t.Fatalf("toma automática de ABAI: %d %v", code, out)
	}
	wantCallEntity(t, a, ctx, "tomada por ABAI", l1.id, &abai)
	// Emtelco ya no la ve en la cola ni la puede tomar por su número: para él
	// no existe.
	ids, _, _, raw := p.queueIDs(tokEmtelco)
	if !slices.Equal(ids, []int64{l2.id, l3.id}) || strings.Contains(raw, fmt.Sprintf(`"id":%d,`, l1.id)) {
		t.Fatalf("la cola de Emtelco no debía traer la que tomó ABAI: %v", ids)
	}
	code, out, _ = p.call(tokEmtelco, http.MethodPost, fmt.Sprintf("/api/queue/%d/take", l1.id), nil)
	wantNotFound(t, "tomar una solicitud que tiene la otra entidad", code, out)
	// Emtelco toma la siguiente a mano: queda en Emtelco.
	if code, out, _ := p.call(tokEmtelco, http.MethodPost, fmt.Sprintf("/api/queue/%d/take", l2.id), nil); code != http.StatusOK || idOf(out) != l2.id {
		t.Fatalf("toma manual de Emtelco: %d %v", code, out)
	}
	wantCallEntity(t, a, ctx, "tomada por Emtelco", l2.id, &emtelco)

	// Ninguna acción de gestión sobre la solicitud de la otra entidad: ni
	// retomar, ni guardar avance, ni cerrar, ni devolver, ni reabrir.
	var resultado int64
	if err := a.pool.QueryRow(ctx, `
		SELECT id FROM catalog_items WHERE catalog_type = 'RESULTADO_GESTION' AND code = 'RETENIDO' AND is_active`).Scan(&resultado); err != nil {
		t.Fatal(err)
	}
	cierre := map[string]any{"resultado_id": resultado, "observacion": "Cliente retenido"}
	for name, c := range map[string]struct {
		method, path string
		body         any
	}{
		"retomar":        {http.MethodPost, "/api/gestion/%d/retomar", nil},
		"marcar avance":  {http.MethodPost, "/api/gestion/%d/heartbeat", nil},
		"guardar avance": {http.MethodPatch, "/api/gestion/%d", map[string]any{"observacion": "Intento de otra entidad"}},
		"cerrar":         {http.MethodPost, "/api/gestion/%d/close", cierre},
		"devolver":       {http.MethodPost, "/api/gestion/%d/devolver", map[string]any{"observacion": "Intento de otra entidad"}},
		"reabrir":        {http.MethodPost, "/api/gestion/%d/reopen", map[string]any{"observacion": "Intento de otra entidad"}},
	} {
		code, out, raw := p.call(tokEmtelco, c.method, fmt.Sprintf(c.path, l1.id), c.body)
		if code < 400 {
			t.Fatalf("%s una solicitud de ABAI desde Emtelco debía rechazarse: %d %v", name, code, out)
		}
		if strings.Contains(raw, l1.documento) || strings.Contains(raw, l1.telefono1) {
			t.Fatalf("%s: el rechazo dejó viajar datos del cliente de la otra entidad", name)
		}
	}
	if got, agent := estadoOf(t, a, ctx, l1.id), agentOf(t, a, ctx, l1.id); got != "EN_GESTION" || agent == nil || *agent != deAbai {
		t.Fatalf("la solicitud de ABAI no debía cambiar: %s %v", got, agent)
	}

	// ABAI la deja por retomar: sigue siendo de ABAI. Emtelco no la retoma
	// aunque su asesor quede inactivo; otro asesor de ABAI sí.
	porRetomar(t, a, ctx, l1.id, deAbai)
	wantCallEntity(t, a, ctx, "por retomar de ABAI", l1.id, &abai)
	if _, err := a.pool.Exec(ctx, `UPDATE users SET is_active = FALSE WHERE id = $1::bigint`, deAbai); err != nil {
		t.Fatal(err)
	}
	// Emtelco libera la suya para poder intentar la retoma.
	if _, err := a.returnToQueue(ctx, deEmtelco, l2.id, "Se libera para la prueba"); err != nil {
		t.Fatal(err)
	}
	wantCallEntity(t, a, ctx, "devuelta a la cola", l2.id, nil)
	code, out, _ = p.call(tokEmtelco, http.MethodPost, fmt.Sprintf("/api/gestion/%d/retomar", l1.id), nil)
	wantNotFound(t, "asumir una huérfana de la otra entidad", code, out)
	setCallEntity(t, a, ctx, sinEntidadCall, &abai)
	if code, out, _ := p.call(tokSin, http.MethodPost, fmt.Sprintf("/api/gestion/%d/retomar", l1.id), nil); code != http.StatusOK || idOf(out) != l1.id {
		t.Fatalf("otro asesor de ABAI debía asumir la huérfana de su entidad: %d %v", code, out)
	}
	wantCallEntity(t, a, ctx, "asumida por otro asesor de ABAI", l1.id, &abai)

	// Cerrada por ABAI: sigue en ABAI. Emtelco no la reabre; ABAI sí.
	if code, out, _ := p.call(tokSin, http.MethodPost, fmt.Sprintf("/api/gestion/%d/close", l1.id), cierre); code != http.StatusOK {
		t.Fatalf("cerrar la gestión: %d %v", code, out)
	}
	wantCallEntity(t, a, ctx, "cerrada por ABAI", l1.id, &abai)
	reabrir := map[string]any{"observacion": "Quedó mal tipificada"}
	code, out, _ = p.call(tokEmtelco, http.MethodPost, fmt.Sprintf("/api/gestion/%d/reopen", l1.id), reabrir)
	wantNotFound(t, "reabrir una solicitud cerrada por la otra entidad", code, out)
	if got := estadoOf(t, a, ctx, l1.id); got != "GESTIONADO" {
		t.Fatalf("la solicitud cerrada por ABAI no debía reabrirse: %s", got)
	}
	if code, out, _ := p.call(tokSin, http.MethodPost, fmt.Sprintf("/api/gestion/%d/reopen", l1.id), reabrir); code != http.StatusOK {
		t.Fatalf("reabrir una solicitud de su entidad: %d %v", code, out)
	}

	// La que volvió a la cola vuelve a ser de todos: ahora la toma ABAI.
	ids, _, _, _ = p.queueIDs(tokEmtelco)
	if !slices.Equal(ids, []int64{l2.id, l3.id}) {
		t.Fatalf("la devuelta debía volver a la cola compartida: %v", ids)
	}
	if code, out, _ := p.call(tokSin, http.MethodPost, fmt.Sprintf("/api/queue/%d/take", l2.id), nil); code != http.StatusOK || idOf(out) != l2.id {
		t.Fatalf("ABAI debía poder tomar la que Emtelco devolvió a la cola: %d %v", code, out)
	}
	wantCallEntity(t, a, ctx, "tomada por ABAI tras volver a la cola", l2.id, &abai)
}

// Quien pertenece a la entidad general, el Administrador y el Líder ven todas
// las entidades. El resumen de asesores de un aliado trae solo a los suyos.
func TestResumenYColaPorEntidadDeCallCenter(t *testing.T) {
	a, ctx := testApp(t)
	op, _ := testEntities(t, a, ctx)
	abai, emtelco, general := callEntityIDs(t, a, ctx)
	u := callUsers(t, a, ctx, &op.id, &op.id, &op.id, &op.id, &op.id, nil)
	deAbai, otroAbai, deEmtelco, supAbai, supGeneral, tienda := u[0], u[1], u[2], u[3], u[4], u[5]
	for id, e := range map[int64]int64{deAbai: abai, otroAbai: abai, deEmtelco: emtelco, supAbai: abai, supGeneral: general} {
		setCallEntity(t, a, ctx, id, &e)
	}
	p := newAPI(t, a)
	lf := newLeadFactory(t, a, ctx, tienda)
	l1, l2, l3, l4 := lf.add(op.id), lf.add(op.id), lf.add(op.id), lf.add(op.id)
	porRetomar(t, a, ctx, l1.id, deAbai)
	porRetomar(t, a, ctx, l2.id, otroAbai)
	porRetomar(t, a, ctx, l3.id, deEmtelco)
	wantCallEntity(t, a, ctx, "asignada a un asesor de Emtelco", l3.id, &emtelco)

	summary := func(tok string) map[int64]map[string]any {
		t.Helper()
		a.summaryCache.Clear()
		code, out, _ := p.call(tok, http.MethodGet, "/api/gestion/agents-summary", nil)
		if code != http.StatusOK {
			t.Fatalf("GET /api/gestion/agents-summary: %d %v", code, out)
		}
		got := map[int64]map[string]any{}
		for _, raw := range out["agentes"].([]any) {
			row := raw.(map[string]any)
			got[int64(row["agent_id"].(float64))] = row
		}
		return got
	}
	propios := func(rows map[int64]map[string]any) []int64 {
		var ids []int64
		for _, id := range u {
			if rows[id] != nil {
				ids = append(ids, id)
			}
		}
		return ids
	}
	// Los usuarios de la prueba salen todos como ASESOR_CALL en la base; el
	// rol con el que consultan va en el token.
	asesoresAbai := []int64{deAbai, otroAbai, supAbai}
	for name, tok := range map[string]string{
		"Supervisor Call de ABAI": p.token(supAbai, auth.RoleSupervisorCall),
		"Asesor Call de ABAI":     p.token(deAbai, auth.RoleAsesorCall),
	} {
		rows := summary(tok)
		if got := propios(rows); !slices.Equal(got, asesoresAbai) || len(rows) != len(asesoresAbai) {
			t.Fatalf("%s debía ver solo a los asesores de ABAI %v: %v (%d filas)", name, asesoresAbai, got, len(rows))
		}
		if rows[deAbai]["por_retomar"] != float64(1) || rows[otroAbai]["por_retomar"] != float64(1) {
			t.Fatalf("%s: conteo por retomar inesperado: %v", name, rows)
		}
	}
	if rows := summary(p.token(deEmtelco, auth.RoleAsesorCall)); !slices.Equal(propios(rows), []int64{deEmtelco}) || len(rows) != 1 {
		t.Fatalf("Emtelco debía ver solo a su asesor: %v", propios(rows))
	}
	// La entidad general, el Administrador y el Líder ven a todos.
	for name, tok := range map[string]string{
		"Supervisor Call de la entidad general": p.token(supGeneral, auth.RoleSupervisorCall),
		"Administrador":                         p.token(tienda, auth.RoleAdministrador),
		"Líder":                                 p.token(tienda, auth.RoleLider),
	} {
		rows := summary(tok)
		for _, id := range []int64{deAbai, otroAbai, deEmtelco} {
			if rows[id] == nil || rows[id]["por_retomar"] != float64(1) {
				t.Fatalf("%s debía ver a los asesores de todas las entidades: falta %d en %v", name, id, propios(rows))
			}
		}
	}

	// Mis gestiones por retomar: solo las de mi entidad, aunque tenga a mi
	// nombre una de cuando estaba en la otra.
	setCallEntity(t, a, ctx, deEmtelco, &abai)
	porRetomar(t, a, ctx, l4.id, deEmtelco) // ya como ABAI: queda en ABAI
	wantCallEntity(t, a, ctx, "asignada tras el cambio de entidad", l4.id, &abai)
	wantCallEntity(t, a, ctx, "asignada antes del cambio de entidad", l3.id, &emtelco)
	code, out, raw := p.call(p.token(deEmtelco, auth.RoleAsesorCall), http.MethodGet, "/api/gestion/mine", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /api/gestion/mine: %d %v", code, out)
	}
	var mias []int64
	for _, it := range out["por_retomar"].([]any) {
		mias = append(mias, int64(it.(map[string]any)["id"].(float64)))
	}
	if !slices.Equal(mias, []int64{l4.id}) || strings.Contains(raw, fmt.Sprintf(`"id":%d,`, l3.id)) {
		t.Fatalf("por retomar debía traer solo lo de su entidad actual: %v", mias)
	}
}

// El formulario exige el motivo de escalamiento, lo valida contra el catálogo
// activo y, con "Otro motivo", exige el texto (normalizado, máximo 200).
// El motivo queda en la solicitud y en su historial.
func TestMotivoDeEscalamientoAlRegistrar(t *testing.T) {
	a, ctx := testApp(t)
	u := callUsers(t, a, ctx, nil)
	p := newAPI(t, a)
	form, _, _ := clientForm(t, a, ctx)
	var created []int64
	t.Cleanup(func() {
		_, _ = a.pool.Exec(ctx, `DELETE FROM solicitudes_cancelacion WHERE id = ANY($1::bigint[])`, created)
	})
	tok := p.token(u[0], auth.RoleAsesorTienda)

	motivo := func(code string) int64 {
		t.Helper()
		var id int64
		if err := a.pool.QueryRow(ctx,
			`SELECT id FROM catalog_items WHERE catalog_type = 'MOTIVO_ESCALAMIENTO' AND code = $1`, code).Scan(&id); err != nil {
			t.Fatalf("falta el motivo %s en el catálogo: %v", code, err)
		}
		return id
	}
	corte, otro := motivo("CORTE_ANTES_DE_OPCION"), motivo(governance.EscalationOtherCode)
	n := 0
	payload := func(motivoID any, otroTexto any) map[string]any {
		n++
		seq := u[0]%1_000_000*100 + int64(n)
		body := map[string]any{
			"regional_id": form.RegionalID, "tienda_id": form.TiendaID, "operacion_id": form.OperacionID,
			"producto_id": form.ProductoID, "nombre_cliente": "cliente de prueba",
			"tipo_documento_id": form.TipoDocumentoID, "numero_documento": fmt.Sprintf("9%09d", seq),
			"numero_contacto_1": fmt.Sprintf("31%08d", seq), "numero_qr": fmt.Sprintf("30%08d", seq),
		}
		if motivoID != nil {
			body["motivo_escalamiento_id"] = motivoID
		}
		if otroTexto != nil {
			body["motivo_escalamiento_otro"] = otroTexto
		}
		return body
	}
	post := func(body map[string]any) (int, map[string]any) {
		t.Helper()
		code, out, _ := p.call(tok, http.MethodPost, "/api/solicitudes", body)
		if code == http.StatusCreated || code == http.StatusOK {
			if id := idOf(out); id != 0 {
				created = append(created, id)
			} else if id, ok := out["id"].(float64); ok {
				created = append(created, int64(id))
			}
		}
		return code, out
	}
	fieldError := func(out map[string]any, field string) string {
		e, _ := out["error"].(map[string]any)
		fields, _ := e["fields"].(map[string]any)
		msg, _ := fields[field].(string)
		return msg
	}

	// Sin motivo, con un motivo que no es del catálogo o con uno inactivo: 422.
	var inactivo int64
	if err := a.pool.QueryRow(ctx, `
		INSERT INTO catalog_items (catalog_type, code, label, is_active, sort_order)
		VALUES ('MOTIVO_ESCALAMIENTO', $1, $2, FALSE, 9000) RETURNING id`,
		fmt.Sprintf("IT_MOTIVO_%d", u[0]), fmt.Sprintf("Motivo inactivo %d", u[0])).Scan(&inactivo); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = a.pool.Exec(ctx, `DELETE FROM catalog_items WHERE id = $1::bigint`, inactivo) })
	for name, id := range map[string]any{"sin motivo": nil, "motivo de otro catálogo": form.ProductoID, "motivo inactivo": inactivo} {
		code, out := post(payload(id, nil))
		if code != http.StatusUnprocessableEntity || fieldError(out, "motivo_escalamiento_id") == "" {
			t.Fatalf("%s: se esperaba 422 en motivo_escalamiento_id: %d %v", name, code, out)
		}
	}
	// "Otro motivo" exige el texto y lo limita a 200 caracteres.
	for name, texto := range map[string]any{"sin texto": nil, "solo espacios": "   ", "más de 200": strings.Repeat("a", 201)} {
		code, out := post(payload(otro, texto))
		if code != http.StatusUnprocessableEntity || fieldError(out, "motivo_escalamiento_otro") == "" {
			t.Fatalf("otro motivo %s: se esperaba 422 en motivo_escalamiento_otro: %d %v", name, code, out)
		}
	}

	// Un motivo del catálogo: queda en la solicitud y en el historial. El
	// texto de "otro" que llegue con un motivo distinto se descarta.
	code, out := post(payload(corte, "no debía guardarse"))
	if code != http.StatusCreated {
		t.Fatalf("registrar con motivo del catálogo: %d %v", code, out)
	}
	read := func(id int64) (motivoID int64, texto *string, historial string) {
		t.Helper()
		if err := a.pool.QueryRow(ctx, `
			SELECT s.motivo_escalamiento_id, s.motivo_escalamiento_otro,
			       (SELECT h.observacion FROM gestion_historial h WHERE h.solicitud_id = s.id AND h.accion = 'CREACION')
			  FROM solicitudes_cancelacion s WHERE s.id = $1::bigint`, id).Scan(&motivoID, &texto, &historial); err != nil {
			t.Fatal(err)
		}
		return
	}
	gotMotivo, gotTexto, hist := read(created[len(created)-1])
	if gotMotivo != corte || gotTexto != nil ||
		!strings.Contains(hist, "Motivo de escalamiento: La llamada se corta antes de elegir una opción") {
		t.Fatalf("motivo guardado: %d %v, historial %q", gotMotivo, gotTexto, hist)
	}
	// "Otro motivo" con texto: se guarda normalizado.
	code, out = post(payload(otro, "  el   IVR repite el menú  sin parar "))
	if code != http.StatusCreated {
		t.Fatalf("registrar con otro motivo: %d %v", code, out)
	}
	gotMotivo, gotTexto, hist = read(created[len(created)-1])
	if gotMotivo != otro || gotTexto == nil || *gotTexto != "El IVR repite el menú sin parar" ||
		!strings.Contains(hist, "Otro motivo (El IVR repite el menú sin parar)") {
		t.Fatalf("otro motivo guardado: %d %v, historial %q", gotMotivo, gotTexto, hist)
	}
	// Exactamente 200 caracteres sí cabe.
	if code, out := post(payload(otro, strings.Repeat("a", 200))); code != http.StatusCreated {
		t.Fatalf("un motivo de 200 caracteres debía aceptarse: %d %v", code, out)
	}
}
