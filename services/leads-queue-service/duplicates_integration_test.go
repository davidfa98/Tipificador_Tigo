package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/dbschema"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/formrules"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/pii"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/scope"
)

// Pruebas de integración de la regla de duplicados: un cliente (tipo y número
// de documento) solo puede tener una solicitud abierta. Usan la misma base y
// la misma variable TEST_DATABASE_URL que las pruebas de la cola.

// clientForm arma un formulario válido, con catálogos reales, para un cliente
// que no existe en la base. Devuelve también un segundo producto y otro tipo
// de documento, y borra al terminar todo lo que se registre para ese cliente.
func clientForm(t *testing.T, a *app, ctx context.Context) (form formrules.Normalized, otherProduct, otherDocType int64) {
	t.Helper()
	var products, docTypes []int64
	err := a.pool.QueryRow(ctx, `
		SELECT t.parent_id, t.id,
		       (SELECT id FROM catalog_items WHERE catalog_type = 'OPERACION' AND is_active ORDER BY id LIMIT 1),
		       (SELECT array_agg(id ORDER BY id) FROM catalog_items WHERE catalog_type = 'PRODUCTO' AND is_active),
		       (SELECT array_agg(id ORDER BY code) FROM catalog_items
		         WHERE catalog_type = 'TIPO_DOCUMENTO' AND code IN ('CC', 'CE') AND is_active),
		       (SELECT id FROM catalog_items
		         WHERE catalog_type = 'MOTIVO_ESCALAMIENTO' AND is_active ORDER BY sort_order LIMIT 1)
		  FROM catalog_items t
		 WHERE t.catalog_type = 'TIENDA' AND t.parent_id IS NOT NULL AND t.is_active
		 ORDER BY t.id LIMIT 1`).Scan(&form.RegionalID, &form.TiendaID, &form.OperacionID, &products, &docTypes,
		&form.MotivoEscalamientoID)
	if err != nil {
		t.Fatal(err)
	}
	if len(products) < 2 || len(docTypes) < 2 {
		t.Fatal("faltan catálogos iniciales: se necesitan dos productos y los tipos de documento CC y CE")
	}
	form.ProductoID, form.TipoDocumentoID = products[0], docTypes[0]
	form.NombreCliente = "CLIENTE DE PRUEBA DUPLICADOS"
	form.NumeroDocumento = fmt.Sprintf("9%09d", time.Now().UnixNano()%1_000_000_000)
	form.NumeroContacto1, form.NumeroQR = "3000000001", "3000000002"
	t.Cleanup(func() {
		_, _ = a.pool.Exec(ctx, `DELETE FROM solicitudes_cancelacion WHERE numero_documento_hash = $1`,
			a.cipher.Index(pii.Document, form.NumeroDocumento))
	})
	return form, products[1], docTypes[1]
}

// countByDocument cuenta las solicitudes del documento, que está cifrado en la
// base: se busca por su huella.
func countByDocument(t *testing.T, a *app, ctx context.Context, documento, extra string) int {
	t.Helper()
	var n int
	if err := a.pool.QueryRow(ctx, `SELECT count(*) FROM solicitudes_cancelacion WHERE numero_documento_hash = $1`+extra,
		a.cipher.Index(pii.Document, documento)).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func setEstado(t *testing.T, a *app, ctx context.Context, id int64, estado string) {
	t.Helper()
	if _, err := a.pool.Exec(ctx, `
		UPDATE solicitudes_cancelacion
		   SET estado_gestion = $2, managed_at = CASE WHEN $2 = 'GESTIONADO' THEN now() END
		 WHERE id = $1::bigint`, id, estado); err != nil {
		t.Fatal(err)
	}
}

func estadoOf(t *testing.T, a *app, ctx context.Context, id int64) string {
	t.Helper()
	var estado string
	if err := a.pool.QueryRow(ctx, `SELECT estado_gestion FROM solicitudes_cancelacion WHERE id = $1::bigint`, id).Scan(&estado); err != nil {
		t.Fatal(err)
	}
	return estado
}

// wantOpen exige que err sea "el cliente ya tiene abierta la solicitud id".
func wantOpen(t *testing.T, err error, id int64, estado, when string) {
	t.Helper()
	var dup *errClientHasOpen
	if !errors.As(err, &dup) {
		t.Fatalf("%s: se esperaba el bloqueo por solicitud abierta, se obtuvo: %v", when, err)
	}
	if dup.open.ID != id || dup.open.Estado != estado || dup.open.CreatedAt.IsZero() {
		t.Fatalf("%s: se informó la solicitud %+v, se esperaba la %d en %s", when, dup.open, id, estado)
	}
}

// Con una solicitud abierta el cliente no se puede registrar otra vez, aunque
// cambie el producto. Cuando se cierra, sí. Reabrir sigue la misma regla.
func TestOneOpenRequestPerClient(t *testing.T) {
	a, ctx := testApp(t)
	f := seed(t, a, ctx, 2, 0)
	tienda, call := f.agents[0], f.agents[1]
	form, otherProduct, otherDocType := clientForm(t, a, ctx)

	first, err := a.createSolicitud(ctx, form, tienda)
	if err != nil {
		t.Fatalf("primer registro: %v", err)
	}
	var creaciones int
	if err := a.pool.QueryRow(ctx, `SELECT count(*) FROM gestion_historial
		WHERE solicitud_id = $1::bigint AND accion = 'CREACION' AND agent_id = $2::bigint`, first, tienda).Scan(&creaciones); err != nil || creaciones != 1 {
		t.Fatalf("falta el registro de creación en el historial: n=%d err=%v", creaciones, err)
	}

	// Mismo cliente: bloqueado en cualquier estado abierto y con cualquier producto.
	again := form
	again.ProductoID = otherProduct
	again.NombreCliente = "EL MISMO CLIENTE CON OTRO NOMBRE"
	for _, estado := range []string{"PENDIENTE", "RETOMAR"} {
		setEstado(t, a, ctx, first, estado)
		_, err := a.createSolicitud(ctx, again, tienda)
		wantOpen(t, err, first, estado, "registro con la primera en "+estado)
	}
	if _, err := a.pool.Exec(ctx, `
		UPDATE solicitudes_cancelacion SET estado_gestion = 'EN_GESTION', assigned_agent_id = $2::bigint, assigned_at = now()
		 WHERE id = $1::bigint`, first, call); err != nil {
		t.Fatal(err)
	}
	_, err = a.createSolicitud(ctx, again, tienda)
	wantOpen(t, err, first, "EN_GESTION", "registro con la primera en gestión")
	if total := countByDocument(t, a, ctx, form.NumeroDocumento, ""); total != 1 {
		t.Fatalf("los intentos bloqueados no debían guardar nada: n=%d", total)
	}

	// El mismo número con otro tipo de documento es otro cliente.
	other := form
	other.TipoDocumentoID = otherDocType
	if _, err := a.createSolicitud(ctx, other, tienda); err != nil {
		t.Fatalf("otro tipo de documento debía poder registrarse: %v", err)
	}

	// Cerrada la primera, el cliente se puede registrar de nuevo.
	setEstado(t, a, ctx, first, "GESTIONADO")
	second, err := a.createSolicitud(ctx, again, tienda)
	if err != nil || second == first {
		t.Fatalf("con la anterior cerrada debía registrarse: id=%d err=%v", second, err)
	}

	// La cerrada no se puede reabrir mientras la nueva siga abierta.
	wantOpen(t, a.reopen(ctx, call, todas, first, "Se intenta reabrir"), second, "PENDIENTE", "reapertura con otra abierta")
	if got := estadoOf(t, a, ctx, first); got != "GESTIONADO" {
		t.Fatalf("la reapertura bloqueada no debía cambiar el estado: %s", got)
	}
	// Solo se reabre lo que está cerrado y existe.
	if err := a.reopen(ctx, call, todas, second, "No está cerrada"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("reabrir una solicitud abierta: %v", err)
	}
	if err := a.reopen(ctx, call, todas, 1<<60, "No existe"); !errors.Is(err, errNotVisible) {
		t.Fatalf("reabrir una solicitud inexistente: %v", err)
	}
	// Fuera del alcance es lo mismo que inexistente, y no cambia nada.
	otraEntidad := scope.Filter{OperacionID: new(int64)}
	if err := a.reopen(ctx, call, otraEntidad, second, "Es de otra entidad"); !errors.Is(err, errNotVisible) {
		t.Fatalf("reabrir una solicitud fuera del alcance: %v", err)
	}
	if err := a.reopen(ctx, call, scope.Filter{None: true}, second, "Sin alcance"); !errors.Is(err, errNotVisible) {
		t.Fatalf("reabrir sin alcance: %v", err)
	}

	// Cerrada la nueva, la primera se reabre y vuelve a bloquear el registro.
	setEstado(t, a, ctx, second, "GESTIONADO")
	if err := a.reopen(ctx, call, todas, first, "Quedó mal tipificada"); err != nil {
		t.Fatalf("reapertura: %v", err)
	}
	if got := estadoOf(t, a, ctx, first); got != "RETOMAR" {
		t.Fatalf("la reabierta debía quedar por retomar: %s", got)
	}
	_, err = a.createSolicitud(ctx, form, tienda)
	wantOpen(t, err, first, "RETOMAR", "registro con la primera reabierta")
}

// Veinte registros simultáneos del mismo cliente: entra uno solo y los demás
// reciben el aviso con esa solicitud. Se prueba con los índices únicos y sin
// ellos: ahí la regla depende únicamente del candado por cliente.
func TestConcurrentRegistrationsSameClient(t *testing.T) {
	for _, withIndex := range []bool{true, false} {
		t.Run(fmt.Sprintf("indice=%v", withIndex), func(t *testing.T) {
			a, ctx := testApp(t)
			if !withIndex {
				// Se registra primero para que se ejecute de último, cuando los
				// datos de la prueba ya se borraron.
				t.Cleanup(func() {
					steps := []dbschema.Step{dbschema.OneOpenPerClient, dbschema.EncryptedData}
					if pending := dbschema.Apply(ctx, a.pool, steps, 0); len(pending) > 0 {
						t.Error("no se pudieron volver a crear los índices de duplicados")
					}
				})
				if _, err := a.pool.Exec(ctx,
					`DROP INDEX solicitudes_cliente_abierta_key, solicitudes_cliente_abierta_hash_key`); err != nil {
					t.Fatal(err)
				}
			}
			f := seed(t, a, ctx, 1, 0)
			form, otherProduct, _ := clientForm(t, a, ctx)

			const attempts = 20
			// Se abren antes las conexiones: si cada registro tuviera que esperar
			// la suya, entrarían de uno en uno y no se probaría la simultaneidad.
			conns := make([]*pgxpool.Conn, attempts)
			for i := range conns {
				c, err := a.pool.Acquire(ctx)
				if err != nil {
					t.Fatal(err)
				}
				conns[i] = c
			}
			for _, c := range conns {
				c.Release()
			}
			ids := make([]int64, attempts)
			errs := make([]error, attempts)
			start := make(chan struct{})
			var wg sync.WaitGroup
			for i := range attempts {
				wg.Add(1)
				go func() {
					defer wg.Done()
					in := form
					if i%2 == 1 {
						in.ProductoID = otherProduct
					}
					<-start
					ids[i], errs[i] = a.createSolicitud(ctx, in, f.agents[0])
				}()
			}
			close(start)
			wg.Wait()

			var created int64
			for i, err := range errs {
				if err == nil {
					if created != 0 {
						t.Fatalf("se registraron dos solicitudes abiertas del mismo cliente: %d y %d", created, ids[i])
					}
					created = ids[i]
				}
			}
			if created == 0 {
				t.Fatalf("ningún registro entró: %v", errs[0])
			}
			for _, err := range errs {
				if err != nil {
					wantOpen(t, err, created, "PENDIENTE", "registro simultáneo")
				}
			}
			if open := countByDocument(t, a, ctx, form.NumeroDocumento, ` AND estado_gestion <> 'GESTIONADO'`); open != 1 {
				t.Fatalf("debía quedar una sola solicitud abierta: n=%d", open)
			}
		})
	}
}

// El formulario recibe el aviso de duplicado con los datos de la solicitud
// abierta, y puede consultar antes de guardar si el cliente ya tiene una.
func TestFormularioEndpointsReportOpenRequest(t *testing.T) {
	a, ctx := testApp(t)
	f := seed(t, a, ctx, 1, 0)
	form, otherProduct, _ := clientForm(t, a, ctx)

	guard, err := auth.NewGuard("secreto-de-prueba-con-mas-de-32-caracteres")
	if err != nil {
		t.Fatal(err)
	}
	mux := a.routes(guard)
	token := func(role string, tienda *int64) string {
		tok, _, err := auth.Sign(guard.Secret(), auth.Claims{UserID: f.agents[0], Username: "1", Role: role, TiendaID: tienda}, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	asesor := token(auth.RoleAsesorTienda, &form.TiendaID)
	call := func(tok, method, target string, body any) (int, map[string]any) {
		t.Helper()
		var buf bytes.Buffer
		if body != nil {
			if err := json.NewEncoder(&buf).Encode(body); err != nil {
				t.Fatal(err)
			}
		}
		req := httptest.NewRequest(method, target, &buf)
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		out := map[string]any{}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s %s: respuesta sin JSON: %s", method, target, rec.Body.String())
		}
		return rec.Code, out
	}
	// El formulario envía los datos como los escribe el asesor: se normalizan.
	payload := func(producto int64) map[string]any {
		return map[string]any{
			"regional_id": form.RegionalID, "tienda_id": form.TiendaID, "operacion_id": form.OperacionID,
			"producto_id": producto, "nombre_cliente": "  maría   peña ", "tipo_documento_id": form.TipoDocumentoID,
			"numero_documento":  form.NumeroDocumento[:1] + "." + form.NumeroDocumento[1:4] + " " + form.NumeroDocumento[4:],
			"numero_contacto_1": form.NumeroContacto1, "numero_contacto_2": "", "numero_qr": form.NumeroQR,
			"motivo_escalamiento_id": form.MotivoEscalamientoID,
		}
	}
	openURL := func(tipo any, doc string) string {
		return fmt.Sprintf("/api/solicitudes/abierta?tipo_documento_id=%v&numero_documento=%s", tipo, url.QueryEscape(doc))
	}

	// Antes de registrar: el cliente no tiene solicitud abierta.
	code, out := call(asesor, http.MethodGet, openURL(form.TipoDocumentoID, form.NumeroDocumento), nil)
	if v, ok := out["abierta"]; code != http.StatusOK || !ok || v != nil {
		t.Fatalf("consulta sin solicitud abierta: %d %v", code, out)
	}

	code, out = call(asesor, http.MethodPost, "/api/solicitudes", payload(form.ProductoID))
	if code != http.StatusCreated {
		t.Fatalf("registro: %d %v", code, out)
	}
	created := out["solicitud"].(map[string]any)
	id := created["id"].(float64)
	// La confirmación vuelve con los datos del cliente ocultos.
	wantDoc := "******" + form.NumeroDocumento[len(form.NumeroDocumento)-3:]
	if created["numero_documento"] != wantDoc || created["nombre_cliente"] != "MA*** PE***" ||
		created["numero_contacto_1"] != "******001" || created["datos_ocultos"] != true || created["estado_gestion"] != "PENDIENTE" {
		t.Fatalf("la confirmación debía volver con los datos ocultos: %v", created)
	}
	// En la base quedó normalizada y cifrada: ni el documento ni los
	// teléfonos están en claro, y se descifran con la llave.
	var doc, tel1, qr, nombre string
	var tel2 *string
	if err := a.pool.QueryRow(ctx, `
		SELECT numero_documento, numero_contacto_1, numero_contacto_2, numero_qr, nombre_cliente
		  FROM solicitudes_cancelacion WHERE id = $1::bigint`, int64(id)).Scan(&doc, &tel1, &tel2, &qr, &nombre); err != nil {
		t.Fatal(err)
	}
	for campo, guardado := range map[string]string{"documento": doc, "contacto 1": tel1, "qr": qr} {
		if !pii.IsEncrypted(guardado) {
			t.Fatalf("el %s quedó en claro en la base: %q", campo, guardado)
		}
	}
	if tel2 != nil || nombre != "MARIA PEÑA" {
		t.Fatalf("contacto 2 = %v, nombre = %q", tel2, nombre)
	}
	if plain, err := a.cipher.Decrypt(pii.Document, doc); err != nil || plain != form.NumeroDocumento {
		t.Fatalf("el documento no se descifra al valor normalizado: %q %v", plain, err)
	}

	// Segundo intento, con otro producto: 409 con la solicitud que ya está abierta.
	code, out = call(asesor, http.MethodPost, "/api/solicitudes", payload(otherProduct))
	e, _ := out["error"].(map[string]any)
	if code != http.StatusConflict || e["code"] != "duplicate_request" || e["solicitud_id"] != id || e["estado"] != "PENDIENTE" ||
		e["created_at"] == nil || e["message"] == "" {
		t.Fatalf("aviso de duplicado: %d %v", code, out)
	}

	// La consulta previa la encuentra aunque el documento se escriba con puntos.
	code, out = call(asesor, http.MethodGet, openURL(form.TipoDocumentoID, " "+form.NumeroDocumento[:3]+"."+form.NumeroDocumento[3:]), nil)
	open, _ := out["abierta"].(map[string]any)
	if code != http.StatusOK || open["id"] != id || open["estado_gestion"] != "PENDIENTE" || open["created_at"] == nil {
		t.Fatalf("consulta con solicitud abierta: %d %v", code, out)
	}
	// Parámetros incompletos: error de validación, no una respuesta engañosa.
	for _, target := range []string{openURL("", form.NumeroDocumento), openURL("x", form.NumeroDocumento), openURL(form.TipoDocumentoID, " . ")} {
		if code, out := call(asesor, http.MethodGet, target, nil); code != http.StatusUnprocessableEntity && code != http.StatusBadRequest {
			t.Fatalf("%s debía rechazarse: %d %v", target, code, out)
		}
	}
	// Quien gestiona no registra: el Call Center no tiene acceso a estas rutas.
	asesorCall := token(auth.RoleAsesorCall, nil)
	if code, _ := call(asesorCall, http.MethodGet, openURL(form.TipoDocumentoID, form.NumeroDocumento), nil); code != http.StatusForbidden {
		t.Fatalf("un Asesor Call no debía poder consultar: %d", code)
	}
	if code, _ := call(asesorCall, http.MethodPost, "/api/solicitudes", payload(form.ProductoID)); code != http.StatusForbidden {
		t.Fatalf("un Asesor Call no debía poder registrar: %d", code)
	}

	// Cerrada la solicitud, el cliente se puede registrar otra vez.
	setEstado(t, a, ctx, int64(id), "GESTIONADO")
	code, out = call(asesor, http.MethodGet, openURL(form.TipoDocumentoID, form.NumeroDocumento), nil)
	if v := out["abierta"]; code != http.StatusOK || v != nil {
		t.Fatalf("con la solicitud cerrada no debía informarse ninguna abierta: %d %v", code, out)
	}
	if code, out := call(asesor, http.MethodPost, "/api/solicitudes", payload(otherProduct)); code != http.StatusCreated {
		t.Fatalf("registro tras el cierre: %d %v", code, out)
	}
}
