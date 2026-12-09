package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/formrules"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/pii"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/ratelimit"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/solicitud"
)

// Pruebas de la entidad por usuario en la cola, del cifrado de los datos del
// cliente y de qué datos ve cada quien. Usan la misma base y la misma variable
// TEST_DATABASE_URL que las demás pruebas de integración del servicio.

// api llama al servicio por sus rutas reales, con el permiso de cada una.
type api struct {
	t      *testing.T
	a      *app
	h      http.Handler
	secret []byte
}

func newAPI(t *testing.T, a *app) *api {
	t.Helper()
	guard, err := auth.NewGuard("secreto-de-prueba-con-mas-de-32-caracteres")
	if err != nil {
		t.Fatal(err)
	}
	return &api{t: t, a: a, h: a.routes(guard), secret: guard.Secret()}
}

func (p *api) token(userID int64, role string) string {
	p.t.Helper()
	tok, _, err := auth.Sign(p.secret, auth.Claims{UserID: userID, Username: "1", Role: role}, time.Minute)
	if err != nil {
		p.t.Fatal(err)
	}
	return tok
}

// call devuelve el código, el cuerpo como mapa y el cuerpo tal como viajó.
func (p *api) call(tok, method, target string, body any) (int, map[string]any, string) {
	p.t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			p.t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, target, &buf)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	p.h.ServeHTTP(rec, req)
	out := map[string]any{}
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			p.t.Fatalf("%s %s: respuesta sin JSON: %s", method, target, rec.Body.String())
		}
	}
	return rec.Code, out, rec.Body.String()
}

func errCode(out map[string]any) string {
	e, _ := out["error"].(map[string]any)
	code, _ := e["code"].(string)
	return code
}

// testEntity es una operación del catálogo creada solo para una prueba.
type testEntity struct {
	id    int64
	label string
}

// testEntities crea dos operaciones (dos entidades) solo para la prueba, para
// que sus colas contengan únicamente lo que la prueba registra, sin importar
// qué más haya en la base ni qué otras pruebas corran a la vez. Se borran al
// terminar, con lo que quede asociado a ellas. Hay que llamarla antes de crear
// usuarios o solicitudes.
func testEntities(t *testing.T, a *app, ctx context.Context) (testEntity, testEntity) {
	t.Helper()
	n := time.Now().UnixNano() % 1_000_000_000
	var out [2]testEntity
	for i, letter := range []string{"A", "B"} {
		out[i].label = fmt.Sprintf("Entidad %s %d", letter, n)
		if err := a.pool.QueryRow(ctx, `
			INSERT INTO catalog_items (catalog_type, code, label, is_active, sort_order)
			VALUES ('OPERACION', $1, $2, FALSE, 9000) RETURNING id`,
			fmt.Sprintf("IT_%s_%d", letter, n), out[i].label).Scan(&out[i].id); err != nil {
			t.Fatal(err)
		}
	}
	ids := []int64{out[0].id, out[1].id}
	t.Cleanup(func() {
		_, _ = a.pool.Exec(ctx, `DELETE FROM solicitudes_cancelacion WHERE operacion_id = ANY($1::bigint[])`, ids)
		_, _ = a.pool.Exec(ctx, `UPDATE users SET entidad_id = NULL WHERE entidad_id = ANY($1::bigint[])`, ids)
		if _, err := a.pool.Exec(ctx, `DELETE FROM catalog_items WHERE id = ANY($1::bigint[])`, ids); err != nil {
			t.Errorf("no se pudieron borrar las entidades de prueba: %v", err)
		}
	})
	return out[0], out[1]
}

func setEntity(t *testing.T, a *app, ctx context.Context, userID int64, entidad *int64) {
	t.Helper()
	if _, err := a.pool.Exec(ctx, `UPDATE users SET entidad_id = $2::bigint WHERE id = $1::bigint`, userID, entidad); err != nil {
		t.Fatal(err)
	}
}

// lead es una solicitud de prueba con sus datos en claro.
type lead struct {
	id                   int64
	documento, telefono1 string
	telefono2, qr        string
}

// leadFactory registra solicitudes como lo hace el formulario (cifradas) y las
// deja con una fecha de creación muy antigua, para que queden al frente de la
// cola sin importar qué más haya en la base.
type leadFactory struct {
	t       *testing.T
	a       *app
	ctx     context.Context
	form    formrules.Normalized
	creator int64
	n       int
	base    time.Time
	ids     []int64
}

func newLeadFactory(t *testing.T, a *app, ctx context.Context, creator int64) *leadFactory {
	t.Helper()
	form, _, _ := clientForm(t, a, ctx)
	lf := &leadFactory{t: t, a: a, ctx: ctx, form: form, creator: creator,
		// Cada prueba usa su propio tramo de fechas, anterior al de seed.
		base: time.Date(1990, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(time.Now().UnixNano()%80_000) * time.Hour)}
	t.Cleanup(func() {
		_, _ = a.pool.Exec(ctx, `DELETE FROM solicitudes_cancelacion WHERE id = ANY($1::bigint[])`, lf.ids)
	})
	return lf
}

func (lf *leadFactory) add(operacionID int64) lead {
	lf.t.Helper()
	lf.n++
	seq := time.Now().UnixNano()%100_000_000*100 + int64(lf.n)
	in := lf.form
	in.OperacionID = operacionID
	in.NombreCliente = "MARIA FERNANDA PEÑA"
	in.NumeroDocumento = fmt.Sprintf("7%010d", seq)
	in.NumeroContacto1 = fmt.Sprintf("31%08d", seq%100_000_000)
	tel2 := fmt.Sprintf("32%08d", seq%100_000_000)
	in.NumeroContacto2 = &tel2
	in.NumeroQR = fmt.Sprintf("30%08d", seq%100_000_000)
	id, err := lf.a.createSolicitud(lf.ctx, in, lf.creator)
	if err != nil {
		lf.t.Fatal(err)
	}
	lf.ids = append(lf.ids, id)
	if _, err := lf.a.pool.Exec(lf.ctx, `UPDATE solicitudes_cancelacion SET created_at = $2::timestamptz WHERE id = $1::bigint`,
		id, lf.base.Add(time.Duration(lf.n)*time.Second)); err != nil {
		lf.t.Fatal(err)
	}
	lf.a.queueCache.Clear()
	return lead{id: id, documento: in.NumeroDocumento, telefono1: in.NumeroContacto1, telefono2: tel2, qr: in.NumeroQR}
}

// queueIDs devuelve los ids de la cola que ve el asesor, en el orden en que
// llegan, y de qué operaciones son.
func (p *api) queueIDs(tok string) (ids []int64, ops map[int64]bool, out map[string]any, raw string) {
	p.t.Helper()
	p.a.queueCache.Clear()
	code, out, raw := p.call(tok, http.MethodGet, "/api/queue", nil)
	if code != http.StatusOK {
		p.t.Fatalf("GET /api/queue: %d %v", code, out)
	}
	ops = map[int64]bool{}
	for _, it := range out["items"].([]any) {
		m := it.(map[string]any)
		ids = append(ids, int64(m["id"].(float64)))
		ops[int64(m["operacion_id"].(float64))] = true
	}
	return ids, ops, out, raw
}

func idOf(out map[string]any) int64 {
	s, _ := out["solicitud"].(map[string]any)
	id, _ := s["id"].(float64)
	return int64(id)
}

// Al asesor solo le llegan solicitudes de su entidad: en la cola, en la toma
// manual y en la toma automática. El asesor Mixto las ve todas, en orden FIFO.
// El cambio de entidad aplica de inmediato. La prueba usa dos entidades
// propias; las variables se llaman tigo y coltel para leerla como el caso real.
func TestColaPorEntidad(t *testing.T) {
	a, ctx := testApp(t)
	entA, entB := testEntities(t, a, ctx)
	tigo, coltel := entA.id, entB.id
	f := seed(t, a, ctx, 4, 0)
	p := newAPI(t, a)
	deTigo, deColtel, deMixto, tienda := f.agents[0], f.agents[1], f.agents[2], f.agents[3]
	setEntity(t, a, ctx, deTigo, &tigo)
	setEntity(t, a, ctx, deColtel, &coltel)
	tokTigo, tokColtel, tokMixto := p.token(deTigo, auth.RoleAsesorCall), p.token(deColtel, auth.RoleAsesorCall), p.token(deMixto, auth.RoleAsesorCall)

	// Cuatro solicitudes intercaladas, de la más antigua a la más reciente.
	lf := newLeadFactory(t, a, ctx, tienda)
	t1, c1, t2, c2 := lf.add(tigo), lf.add(coltel), lf.add(tigo), lf.add(coltel)

	// Cola: cada asesor ve solo su entidad; el Mixto, todas y en orden FIFO.
	ids, ops, out, raw := p.queueIDs(tokTigo)
	if !slices.Equal(ids, []int64{t1.id, t2.id}) || ops[coltel] || out["entidad"] != entA.label ||
		out["entidad_id"] != float64(tigo) || out["total_pendientes"] != float64(2) {
		t.Fatalf("cola del asesor de la entidad A: %v (operaciones %v, entidad %v, total %v)", ids, ops, out["entidad"], out["total_pendientes"])
	}
	// En la cola los datos del cliente van ocultos: el dato completo no viaja.
	first := out["items"].([]any)[0].(map[string]any)
	if first["datos_ocultos"] != true || first["numero_documento"] != "******"+t1.documento[len(t1.documento)-3:] ||
		first["numero_contacto_1"] != "******"+t1.telefono1[7:] || first["nombre_cliente"] != "MA*** FE*** PE***" {
		t.Fatalf("la cola debía traer los datos ocultos: %v", first)
	}
	for _, secret := range []string{t1.documento, t1.telefono1, t1.telefono2, t1.qr, "MARIA FERNANDA"} {
		if strings.Contains(raw, secret) {
			t.Fatalf("la cola dejó viajar un dato completo del cliente: %q", secret)
		}
	}
	ids, ops, out, _ = p.queueIDs(tokColtel)
	if !slices.Equal(ids, []int64{c1.id, c2.id}) || ops[tigo] || out["entidad"] != entB.label || out["total_pendientes"] != float64(2) {
		t.Fatalf("cola del asesor de la entidad B: %v (operaciones %v)", ids, ops)
	}
	ids, _, out, _ = p.queueIDs(tokMixto)
	if len(ids) < 4 || !slices.Equal(ids[:4], []int64{t1.id, c1.id, t2.id, c2.id}) ||
		out["entidad"] != "Mixto" || out["entidad_id"] != nil || out["total_pendientes"].(float64) < 4 {
		t.Fatalf("cola del asesor Mixto (FIFO de todas las operaciones): %v", ids)
	}

	// Toma manual: no se puede tomar una solicitud de otra entidad, ni
	// pidiéndola por su número.
	code, out, _ := p.call(tokTigo, http.MethodPost, fmt.Sprintf("/api/queue/%d/take", c1.id), nil)
	if code != http.StatusForbidden || errCode(out) != "other_entity" {
		t.Fatalf("toma manual de otra entidad: %d %v", code, out)
	}
	if got := estadoOf(t, a, ctx, c1.id); got != "PENDIENTE" {
		t.Fatalf("la solicitud de otra entidad no debía cambiar: %s", got)
	}
	// De su entidad sí, y la recibe con los datos completos para llamar.
	code, out, _ = p.call(tokTigo, http.MethodPost, fmt.Sprintf("/api/queue/%d/take", t2.id), nil)
	taken, _ := out["solicitud"].(map[string]any)
	if code != http.StatusOK || taken["numero_documento"] != t2.documento || taken["numero_contacto_1"] != t2.telefono1 ||
		taken["numero_contacto_2"] != t2.telefono2 || taken["numero_qr"] != t2.qr ||
		taken["nombre_cliente"] != "MARIA FERNANDA PEÑA" || taken["datos_ocultos"] != false {
		t.Fatalf("toma manual de su entidad: %d %v", code, out)
	}

	// Toma automática: a cada uno le llega la más antigua de su entidad. Al
	// de Coltel no le llega la de Tigo aunque sea más antigua.
	code, out, _ = p.call(tokColtel, http.MethodPost, "/api/queue/take-next", nil)
	if code != http.StatusOK || idOf(out) != c1.id {
		t.Fatalf("toma automática del asesor de Coltel: %d id=%d, se esperaba %d", code, idOf(out), c1.id)
	}
	code, out, _ = p.call(tokMixto, http.MethodPost, "/api/queue/take-next", nil)
	if code != http.StatusOK || idOf(out) != t1.id {
		t.Fatalf("toma automática del asesor Mixto (la más antigua de todas): %d id=%d, se esperaba %d", code, idOf(out), t1.id)
	}

	// El supervisor pasa al asesor de Tigo a Mixto para apoyar la cola de
	// Coltel: aplica de inmediato, con la misma sesión.
	if _, err := a.returnToQueue(ctx, deTigo, t2.id, "Se libera para la prueba"); err != nil {
		t.Fatal(err)
	}
	setEntity(t, a, ctx, deTigo, nil)
	if ids, _, out, _ := p.queueIDs(tokTigo); out["entidad"] != "Mixto" || len(ids) < 2 || ids[0] != t2.id || ids[1] != c2.id {
		t.Fatalf("tras pasar a Mixto debía ver las dos colas: %v", ids)
	}
	code, out, _ = p.call(tokTigo, http.MethodPost, fmt.Sprintf("/api/queue/%d/take", c2.id), nil)
	if code != http.StatusOK || idOf(out) != c2.id {
		t.Fatalf("ya en Mixto debía poder tomar la de Coltel: %d %v", code, out)
	}
	// Y al volver a una entidad deja de verla, también de inmediato.
	setEntity(t, a, ctx, deMixto, &coltel)
	if _, ops, _, _ := p.queueIDs(tokMixto); ops[tigo] {
		t.Fatal("tras asignarle Coltel no debía ver solicitudes de Tigo")
	}
}

// Retomar y reabrir también respetan la entidad, salvo las gestiones que el
// asesor ya tiene a su nombre.
func TestRetomarYReabrirRespetanLaEntidad(t *testing.T) {
	a, ctx := testApp(t)
	entA, entB := testEntities(t, a, ctx)
	tigo, coltel := entA.id, entB.id
	f := seed(t, a, ctx, 4, 0)
	p := newAPI(t, a)
	deTigo, deColtel, inactivo, tienda := f.agents[0], f.agents[1], f.agents[2], f.agents[3]
	setEntity(t, a, ctx, deTigo, &tigo)
	setEntity(t, a, ctx, deColtel, &coltel)
	if _, err := a.pool.Exec(ctx, `UPDATE users SET is_active = FALSE WHERE id = $1::bigint`, inactivo); err != nil {
		t.Fatal(err)
	}
	tokTigo, tokColtel := p.token(deTigo, auth.RoleAsesorCall), p.token(deColtel, auth.RoleAsesorCall)
	lf := newLeadFactory(t, a, ctx, tienda)
	propia, huerfana, cerrada := lf.add(coltel), lf.add(coltel), lf.add(coltel)
	porRetomar := func(id, agent int64) {
		t.Helper()
		if _, err := a.pool.Exec(ctx, `
			UPDATE solicitudes_cancelacion SET estado_gestion = 'RETOMAR', assigned_agent_id = $2::bigint, assigned_at = now()
			 WHERE id = $1::bigint`, id, agent); err != nil {
			t.Fatal(err)
		}
	}
	// Una de Coltel que el asesor (hoy de Tigo) ya tenía a su nombre: la puede
	// retomar, porque nadie más la podría terminar.
	porRetomar(propia.id, deTigo)
	code, out, _ := p.call(tokTigo, http.MethodPost, fmt.Sprintf("/api/gestion/%d/retomar", propia.id), nil)
	if code != http.StatusOK || idOf(out) != propia.id {
		t.Fatalf("retomar una gestión propia de otra entidad: %d %v", code, out)
	}
	if _, err := a.returnToQueue(ctx, deTigo, propia.id, "Se libera para la prueba"); err != nil {
		t.Fatal(err)
	}
	// Una huérfana (su asesor está inactivo) de Coltel: el de Tigo no la asume.
	porRetomar(huerfana.id, inactivo)
	code, out, _ = p.call(tokTigo, http.MethodPost, fmt.Sprintf("/api/gestion/%d/retomar", huerfana.id), nil)
	if code != http.StatusForbidden || errCode(out) != "other_entity" {
		t.Fatalf("asumir una huérfana de otra entidad: %d %v", code, out)
	}
	// Reabrir una cerrada de Coltel: el de Tigo no; el de Coltel sí.
	setEstado(t, a, ctx, cerrada.id, "GESTIONADO")
	body := map[string]any{"observacion": "Quedó mal tipificada"}
	code, out, _ = p.call(tokTigo, http.MethodPost, fmt.Sprintf("/api/gestion/%d/reopen", cerrada.id), body)
	if code != http.StatusForbidden || errCode(out) != "other_entity" || estadoOf(t, a, ctx, cerrada.id) != "GESTIONADO" {
		t.Fatalf("reabrir una solicitud de otra entidad: %d %v", code, out)
	}
	code, out, _ = p.call(tokColtel, http.MethodPost, fmt.Sprintf("/api/gestion/%d/reopen", cerrada.id), body)
	if code != http.StatusOK || estadoOf(t, a, ctx, cerrada.id) != "RETOMAR" {
		t.Fatalf("reabrir una solicitud de su entidad: %d %v", code, out)
	}
	// La reabierta queda por retomar: vuelve con los datos ocultos.
	if s, _ := out["solicitud"].(map[string]any); s["datos_ocultos"] != true || s["numero_documento"] == cerrada.documento {
		t.Fatalf("la reabierta debía volver con los datos ocultos: %v", s)
	}
	// El de Coltel sí asume la huérfana.
	code, out, _ = p.call(tokColtel, http.MethodPost, fmt.Sprintf("/api/gestion/%d/retomar", huerfana.id), nil)
	if code != http.StatusOK || idOf(out) != huerfana.id {
		t.Fatalf("asumir una huérfana de su entidad: %d %v", code, out)
	}
}

// En Gestión el asesor ve completos los datos de la solicitud que tiene tomada
// y solo de esa: las que tiene por retomar van ocultas, y al cerrar la gestión
// los datos dejan de viajar.
func TestGestionMuestraDatosCompletosSoloDeLaSolicitudTomada(t *testing.T) {
	a, ctx := testApp(t)
	entA, _ := testEntities(t, a, ctx)
	tigo := entA.id
	f := seed(t, a, ctx, 3, 0)
	p := newAPI(t, a)
	asesor, otro, tienda := f.agents[0], f.agents[1], f.agents[2]
	tok, tokOtro := p.token(asesor, auth.RoleAsesorCall), p.token(otro, auth.RoleAsesorCall)
	lf := newLeadFactory(t, a, ctx, tienda)
	tomada, pendiente := lf.add(tigo), lf.add(tigo)
	if _, err := a.pool.Exec(ctx, `
		UPDATE solicitudes_cancelacion SET estado_gestion = 'RETOMAR', assigned_agent_id = $2::bigint, assigned_at = now()
		 WHERE id = $1::bigint`, pendiente.id, asesor); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := p.call(tok, http.MethodPost, fmt.Sprintf("/api/queue/%d/take", tomada.id), nil); code != http.StatusOK {
		t.Fatalf("toma: %d %v", code, out)
	}

	code, out, raw := p.call(tok, http.MethodGet, "/api/gestion/mine", nil)
	actual, _ := out["actual"].(map[string]any)
	if code != http.StatusOK || actual["numero_documento"] != tomada.documento || actual["numero_contacto_1"] != tomada.telefono1 ||
		actual["numero_qr"] != tomada.qr || actual["datos_ocultos"] != false || out["entidad"] != "Mixto" {
		t.Fatalf("la gestión en curso debía traer los datos completos: %d %v", code, out)
	}
	retomar := out["por_retomar"].([]any)
	if len(retomar) != 1 || retomar[0].(map[string]any)["datos_ocultos"] != true {
		t.Fatalf("las solicitudes por retomar debían ir ocultas: %v", retomar)
	}
	for _, secret := range []string{pendiente.documento, pendiente.telefono1, pendiente.telefono2, pendiente.qr} {
		if strings.Contains(raw, secret) {
			t.Fatalf("viajó un dato completo de una solicitud que el asesor no tiene tomada: %q", secret)
		}
	}
	// Otro asesor no ve esa gestión.
	if code, out, raw := p.call(tokOtro, http.MethodGet, "/api/gestion/mine", nil); code != http.StatusOK || out["actual"] != nil || strings.Contains(raw, tomada.documento) {
		t.Fatalf("otro asesor no debía ver la gestión ajena: %d %v", code, out)
	}
	// Guardar avances: sigue tomada, sigue completa.
	code, out, _ = p.call(tok, http.MethodPatch, fmt.Sprintf("/api/gestion/%d", tomada.id), map[string]any{"observacion": "Cliente pide que lo llamen en la tarde"})
	if s, _ := out["solicitud"].(map[string]any); code != http.StatusOK || s["numero_documento"] != tomada.documento {
		t.Fatalf("guardar avances: %d %v", code, out)
	}
	// Al cerrar, la respuesta ya no trae los datos del cliente; el estado y
	// las observaciones sí van completos.
	var resultado int64
	if err := a.pool.QueryRow(ctx, `
		SELECT id FROM catalog_items WHERE catalog_type = 'RESULTADO_GESTION' AND code = 'RETENIDO' AND is_active`).Scan(&resultado); err != nil {
		t.Fatal(err)
	}
	code, out, raw = p.call(tok, http.MethodPost, fmt.Sprintf("/api/gestion/%d/close", tomada.id),
		map[string]any{"resultado_id": resultado, "observacion": "Cliente retenido con descuento"})
	s, _ := out["solicitud"].(map[string]any)
	if code != http.StatusOK || s["estado_gestion"] != "GESTIONADO" || s["datos_ocultos"] != true ||
		s["observaciones_gestion"] != "Cliente retenido con descuento" || strings.Contains(raw, tomada.documento) || strings.Contains(raw, tomada.telefono1) {
		t.Fatalf("al cerrar debían ocultarse los datos y conservarse la gestión: %d %v", code, out)
	}
}

// El documento y los teléfonos quedan cifrados en la base. Las solicitudes que
// ya existían en claro se cifran solas, sin dejar de funcionar mientras tanto.
func TestCifradoDeLoQueYaExistia(t *testing.T) {
	a, ctx := testApp(t)
	// seed inserta en claro y sin huella, como una solicitud anterior al cifrado.
	f := seed(t, a, ctx, 1, 3)
	stored := func(id int64) (doc, tel1, qr string, docHash, tel1Hash, qrHash *string) {
		t.Helper()
		if err := a.pool.QueryRow(ctx, `
			SELECT numero_documento, numero_contacto_1, numero_qr, numero_documento_hash, numero_contacto_1_hash, numero_qr_hash
			  FROM solicitudes_cancelacion WHERE id = $1::bigint`, id).Scan(&doc, &tel1, &qr, &docHash, &tel1Hash, &qrHash); err != nil {
			t.Fatal(err)
		}
		return
	}
	plain := map[int64]string{}
	for _, id := range f.leads {
		doc, _, _, hash, _, _ := stored(id)
		if pii.IsEncrypted(doc) || hash != nil {
			t.Fatalf("la solicitud %d debía empezar en claro", id)
		}
		plain[id] = doc
	}
	// Antes de cifrarse ya se encuentra por su documento (regla de duplicados).
	var tipoDoc int64
	if err := a.pool.QueryRow(ctx, `SELECT tipo_documento_id FROM solicitudes_cancelacion WHERE id = $1::bigint`, f.leads[0]).Scan(&tipoDoc); err != nil {
		t.Fatal(err)
	}
	if open, err := findOpen(ctx, a.pool, a.clientOf(tipoDoc, plain[f.leads[0]]), 0); err != nil || open == nil || open.ID != f.leads[0] {
		t.Fatalf("una solicitud aún sin cifrar debía encontrarse por documento: %v %v", open, err)
	}

	if _, _, err := a.encryptPending(ctx); err != nil {
		t.Fatal(err)
	}
	for _, id := range f.leads {
		doc, tel1, qr, docHash, tel1Hash, qrHash := stored(id)
		if !pii.IsEncrypted(doc) || !pii.IsEncrypted(tel1) || !pii.IsEncrypted(qr) {
			t.Fatalf("la solicitud %d no quedó cifrada: %q %q %q", id, doc, tel1, qr)
		}
		if strings.Contains(doc, plain[id]) || strings.Contains(tel1, "3000000000") {
			t.Fatalf("el dato cifrado de la solicitud %d deja ver el original", id)
		}
		if docHash == nil || *docHash != a.cipher.Index(pii.Document, plain[id]) ||
			tel1Hash == nil || *tel1Hash != a.cipher.Index(pii.Phone, "3000000000") || qrHash == nil {
			t.Fatalf("la solicitud %d no quedó con sus huellas", id)
		}
		s, err := solicitud.Get(ctx, a.pool, a.cipher, id)
		if err != nil || s.NumeroDocumento != plain[id] || s.NumeroContacto1 != "3000000000" {
			t.Fatalf("la solicitud %d no se descifra a su valor original: %+v %v", id, s, err)
		}
	}
	// Dos solicitudes con el mismo teléfono no quedan con el mismo texto
	// cifrado: mirando la base no se sabe quiénes comparten número.
	_, telA, _, _, _, _ := stored(f.leads[0])
	_, telB, _, _, _, _ := stored(f.leads[1])
	if telA == telB {
		t.Fatal("el mismo teléfono se cifró igual en dos solicitudes")
	}
	// Ya cifrada sigue encontrándose por su documento, ahora por la huella.
	if open, err := findOpen(ctx, a.pool, a.clientOf(tipoDoc, plain[f.leads[0]]), 0); err != nil || open == nil || open.ID != f.leads[0] {
		t.Fatalf("la solicitud cifrada debía encontrarse por documento: %v %v", open, err)
	}
	// Repetir no cambia nada.
	docBefore, _, _, _, _, _ := stored(f.leads[0])
	if _, _, err := a.encryptPending(ctx); err != nil {
		t.Fatal(err)
	}
	if docAfter, _, _, _, _, _ := stored(f.leads[0]); docAfter != docBefore {
		t.Fatal("una solicitud ya cifrada no debía volver a cifrarse")
	}
	// Con otra llave no se pueden leer los datos.
	other, err := pii.New("ZmVkY2JhOTg3NjU0MzIxMGZlZGNiYTk4NzY1NDMyMTA=")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := solicitud.Get(ctx, a.pool, other, f.leads[0]); err == nil {
		t.Fatal("con otra llave los datos no debían poder leerse")
	}
}

// Un cliente con una solicitud abierta ya cifrada y otra abierta en claro (un
// duplicado anterior a la regla): la segunda se cifra igual, sin romper el
// lote, y su huella de documento se completa cuando deja de haber conflicto.
func TestCifradoConDuplicadosAntiguos(t *testing.T) {
	a, ctx := testApp(t)
	f := seed(t, a, ctx, 1, 0)
	form, _, _ := clientForm(t, a, ctx)
	first, err := a.createSolicitud(ctx, form, f.agents[0])
	if err != nil {
		t.Fatal(err)
	}
	var legacy int64
	if err := a.pool.QueryRow(ctx, `
		INSERT INTO solicitudes_cancelacion (regional_id, tienda_id, operacion_id, producto_id, nombre_cliente,
			tipo_documento_id, numero_documento, numero_contacto_1, numero_qr, created_by_user_id)
		VALUES ($1::bigint, $2::bigint, $3::bigint, $4::bigint, 'CLIENTE DUPLICADO ANTIGUO', $5::bigint, $6, '3000000009', '3000000009', $7::bigint)
		RETURNING id`, form.RegionalID, form.TiendaID, form.OperacionID, form.ProductoID, form.TipoDocumentoID,
		form.NumeroDocumento, f.agents[0]).Scan(&legacy); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = a.pool.Exec(ctx, `DELETE FROM solicitudes_cancelacion WHERE id = $1::bigint`, legacy)
	})
	state := func() (doc string, docHash, telHash *string) {
		t.Helper()
		if err := a.pool.QueryRow(ctx, `
			SELECT numero_documento, numero_documento_hash, numero_contacto_1_hash
			  FROM solicitudes_cancelacion WHERE id = $1::bigint`, legacy).Scan(&doc, &docHash, &telHash); err != nil {
			t.Fatal(err)
		}
		return
	}
	_, conflicts, err := a.encryptPending(ctx)
	if err != nil || conflicts < 1 {
		t.Fatalf("debía cifrar y reportar el conflicto: conflictos=%d err=%v", conflicts, err)
	}
	doc, docHash, telHash := state()
	if !pii.IsEncrypted(doc) || docHash != nil || telHash == nil {
		t.Fatalf("la repetida debía quedar cifrada y sin huella de documento: %q %v %v", doc, docHash, telHash)
	}
	// Cerrada la primera, la huella se completa en la siguiente pasada.
	setEstado(t, a, ctx, first, "GESTIONADO")
	if _, _, err := a.encryptPending(ctx); err != nil {
		t.Fatal(err)
	}
	if _, docHash, _ := state(); docHash == nil || *docHash != a.cipher.Index(pii.Document, form.NumeroDocumento) {
		t.Fatalf("sin conflicto la huella debía completarse: %v", docHash)
	}
}

// Límite de envíos del formulario por usuario y por minuto.
func TestLimiteDeEnviosDelFormulario(t *testing.T) {
	a, ctx := testApp(t)
	f := seed(t, a, ctx, 2, 0)
	a.formLimiter = ratelimit.New(3, time.Minute)
	a.lookupLimiter = ratelimit.New(2, time.Minute)
	p := newAPI(t, a)
	uno, dos := p.token(f.agents[0], auth.RoleAsesorTienda), p.token(f.agents[1], auth.RoleAsesorTienda)

	// El formulario va vacío a propósito: cada envío cuenta aunque no guarde nada.
	for i := range 3 {
		if code, out, _ := p.call(uno, http.MethodPost, "/api/solicitudes", map[string]any{}); code != http.StatusUnprocessableEntity {
			t.Fatalf("envío %d: %d %v", i+1, code, out)
		}
	}
	code, out, _ := p.call(uno, http.MethodPost, "/api/solicitudes", map[string]any{})
	if code != http.StatusTooManyRequests || errCode(out) != "too_many_requests" {
		t.Fatalf("el cuarto envío en un minuto debía rechazarse: %d %v", code, out)
	}
	// El límite es por usuario: otro asesor sigue registrando.
	if code, _, _ := p.call(dos, http.MethodPost, "/api/solicitudes", map[string]any{}); code != http.StatusUnprocessableEntity {
		t.Fatalf("otro usuario no debía verse afectado: %d", code)
	}
	// La consulta previa de duplicados tiene su propio límite.
	lookup := "/api/solicitudes/abierta?tipo_documento_id=1&numero_documento=1234567890"
	for range 2 {
		if code, out, _ := p.call(dos, http.MethodGet, lookup, nil); code != http.StatusOK {
			t.Fatalf("consulta previa: %d %v", code, out)
		}
	}
	if code, out, _ := p.call(dos, http.MethodGet, lookup, nil); code != http.StatusTooManyRequests {
		t.Fatalf("la tercera consulta en un minuto debía rechazarse: %d %v", code, out)
	}
}
