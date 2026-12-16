package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/pii"
)

// Pruebas de integración de la mesa de ayuda. Requieren TEST_DATABASE_URL.
// Usan cédulas propias y borran sus casos al terminar.

type helpDeskFixture struct {
	t    *testing.T
	a    *app
	ctx  context.Context
	base int64
	next int64
	used []string
}

func newHelpDeskFixture(t *testing.T) *helpDeskFixture {
	t.Helper()
	a, ctx := testApp(t)
	f := &helpDeskFixture{t: t, a: a, ctx: ctx, base: 6_000_000_000 + time.Now().UnixNano()%1_000_000_000*10}
	t.Cleanup(func() {
		_, _ = a.pool.Exec(ctx, `DELETE FROM mesa_ayuda_casos WHERE cedula = ANY($1::text[])`, f.used)
	})
	return f
}

// cedula devuelve una cédula que ninguna otra prueba usa.
func (f *helpDeskFixture) cedula() string {
	c := fmt.Sprintf("%d", f.base+f.next)
	f.next++
	f.used = append(f.used, c)
	return c
}

// track anota una cédula ajena a la que la prueba le creó casos.
func (f *helpDeskFixture) track(cedula string) { f.used = append(f.used, cedula) }

// notices devuelve los avisos por correo de un caso, como TIPO:ESTADO.
func (f *helpDeskFixture) notices(caseID int64) []string {
	f.t.Helper()
	var out []string
	if err := f.a.pool.QueryRow(f.ctx, `
		SELECT coalesce(array_agg(tipo || ':' || estado ORDER BY id), '{}')
		  FROM mesa_ayuda_correos WHERE caso_id = $1`, caseID).Scan(&out); err != nil {
		f.t.Fatal(err)
	}
	return out
}

func (f *helpDeskFixture) count(where string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.a.pool.QueryRow(f.ctx, `SELECT count(*) FROM mesa_ayuda_casos WHERE `+where, args...).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func TestMesaDeAyudaGuardaElCaso(t *testing.T) {
	f := newHelpDeskFixture(t)
	cedula := f.cedula()
	// Llega con puntos, espacios de más y caracteres que no son texto (un
	// byte nulo haría fallar a la base): se guarda limpio.
	body := helpDeskCase(cedula)
	body["cedula"] = cedula[:1] + "." + cedula[1:4] + "." + cedula[4:]
	body["nombre"] = "ana\x00 maría  pérez"
	body["telefono"] = "300\x00 123 4567"
	body["detalle"] = "  No recuerdo\x00 la clave.\r\n  La cambié   ayer. "
	code, out, _ := helpDeskPost(t, f.a, "198.51.100.90", body)
	if code != http.StatusCreated || !reflect.DeepEqual(out, map[string]any{"recibido": true}) {
		t.Fatalf("el caso debía recibirse: %d %v", code, out)
	}
	var motivo, nombre, telefonoCifrado, correoCifrado, correoHash, estado, ip, ua string
	var detalle *string
	var reintentos int
	var id int64
	err := f.a.pool.QueryRow(f.ctx, `
		SELECT id, motivo, nombre, telefono_contacto, correo, correo_hash, detalle, estado, reintentos, ip, user_agent
		  FROM mesa_ayuda_casos WHERE cedula = $1`, cedula).
		Scan(&id, &motivo, &nombre, &telefonoCifrado, &correoCifrado, &correoHash, &detalle, &estado, &reintentos, &ip, &ua)
	if err != nil {
		t.Fatal(err)
	}
	// El celular y el correo quedan cifrados: en la tabla no se leen.
	if !pii.IsEncrypted(telefonoCifrado) || !pii.IsEncrypted(correoCifrado) ||
		strings.Contains(telefonoCifrado, "3001234567") || strings.Contains(correoCifrado, "correo.com") {
		t.Fatalf("el celular y el correo debían guardarse cifrados: %q %q", telefonoCifrado, correoCifrado)
	}
	telefono, err := f.a.cipher.Decrypt(pii.Phone, telefonoCifrado)
	if err != nil {
		t.Fatal(err)
	}
	correo, err := f.a.cipher.Decrypt(pii.Email, correoCifrado)
	if err != nil {
		t.Fatal(err)
	}
	if motivo != "OLVIDE_CONTRASENA" || nombre != "Ana María Pérez" || telefono != "3001234567" ||
		estado != "ABIERTO" || reintentos != 0 || ip != "198.51.100.90" || ua != "Navegador de prueba" {
		t.Errorf("caso mal guardado: %s | %s | %s | %s | %d | %s | %s", motivo, nombre, telefono, estado, reintentos, ip, ua)
	}
	// El correo se guarda en minúsculas y sin espacios, con su huella.
	if correo != "ana.perez@correo.com" || correoHash != f.a.cipher.Index(pii.Email, "ana.perez@correo.com") {
		t.Errorf("correo mal guardado: %q %q", correo, correoHash)
	}
	// Queda en cola el aviso de recibido, y solo ese.
	if got := f.notices(id); !reflect.DeepEqual(got, []string{"RECIBIDO:PENDIENTE"}) {
		t.Errorf("debía quedar en cola solo el aviso de recibido: %v", got)
	}
	if detalle == nil || *detalle != "No recuerdo la clave.\nLa cambié ayer." {
		t.Errorf("detalle mal guardado: %v", detalle)
	}
	// Sin detalle se guarda vacío (NULL), no un texto en blanco.
	otra := f.cedula()
	body = helpDeskCase(otra)
	body["detalle"] = "   "
	if code, out, _ := helpDeskPost(t, f.a, "198.51.100.90", body); code != http.StatusCreated {
		t.Fatalf("un caso sin detalle debía recibirse: %d %v", code, out)
	}
	if f.count(`cedula = $1 AND detalle IS NULL`, otra) != 1 {
		t.Error("el detalle en blanco debía guardarse como NULL")
	}
}

// La mesa de ayuda no revela si una cédula tiene cuenta ni toca la cuenta: una
// cédula registrada, una bloqueada y una que no existe reciben la misma
// respuesta, y el usuario queda exactamente como estaba.
func TestMesaDeAyudaNoRevelaNiCambiaCuentas(t *testing.T) {
	f := newHelpDeskFixture(t)
	users := newUserFixture(t, f.a, f.ctx)
	id, registrada := users.add("Asesora Con Cuenta", auth.RoleAsesorCall, nil, true, "x")
	idBloqueada, bloqueada := users.add("Asesora Bloqueada", auth.RoleAsesorCall, nil, true, "x")
	if _, err := f.a.pool.Exec(f.ctx,
		`UPDATE users SET locked_until = now() + interval '10 minutes', failed_attempts = 3 WHERE id = $1::bigint`,
		idBloqueada); err != nil {
		t.Fatal(err)
	}
	f.track(registrada)
	f.track(bloqueada)
	state := func(userID int64) string {
		t.Helper()
		var s string
		if err := f.a.pool.QueryRow(f.ctx, `
			SELECT concat_ws('|', password_hash, is_active, must_change_password, failed_attempts,
			                 coalesce(locked_until::text, '-'), updated_at)
			  FROM users WHERE id = $1::bigint`, userID).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	before, beforeLocked := state(id), state(idBloqueada)

	type answer struct {
		code int
		body map[string]any
	}
	var answers []answer
	for _, cedula := range []string{registrada, bloqueada, f.cedula()} {
		for _, motivo := range []string{"OLVIDE_CONTRASENA", "USUARIO_BLOQUEADO", "CODIGO_DOS_PASOS"} {
			body := helpDeskCase(cedula)
			body["motivo"] = motivo
			code, out, header := helpDeskPost(t, f.a, "198.51.100.91", body)
			if header.Get("Set-Cookie") != "" {
				t.Errorf("la mesa de ayuda no debía entregar ninguna cookie")
			}
			answers = append(answers, answer{code, out})
		}
	}
	for i, got := range answers {
		if got.code != http.StatusCreated || !reflect.DeepEqual(got, answers[0]) {
			t.Fatalf("la respuesta %d fue distinta de las demás: %+v y %+v", i, got, answers[0])
		}
	}
	if state(id) != before || state(idBloqueada) != beforeLocked {
		t.Error("pedir ayuda no debía cambiar nada del usuario: ni la contraseña ni el bloqueo")
	}
	var sessions int
	if err := f.a.pool.QueryRow(f.ctx,
		`SELECT count(*) FROM user_sessions WHERE user_id = ANY($1::bigint[])`, []int64{id, idBloqueada}).Scan(&sessions); err != nil {
		t.Fatal(err)
	}
	if sessions != 0 {
		t.Error("pedir ayuda no debía abrir ninguna sesión")
	}
}

// Un solo caso abierto por persona y motivo: insistir no crea otro ni cambia
// el teléfono del primero (así nadie redirige un caso ajeno a su número), y la
// respuesta es la misma. Otro motivo, o el mismo cuando el caso ya se cerró,
// sí crea un caso nuevo.
func TestMesaDeAyudaUnCasoAbiertoPorPersonaYMotivo(t *testing.T) {
	f := newHelpDeskFixture(t)
	cedula := f.cedula()
	const ip = "198.51.100.92"
	first, firstOut, _ := helpDeskPost(t, f.a, ip, helpDeskCase(cedula))
	if first != http.StatusCreated {
		t.Fatalf("primer caso: %d %v", first, firstOut)
	}
	again := helpDeskCase(cedula)
	again["nombre"] = "Otra Persona"
	again["telefono"] = "3209998877"
	for range 2 {
		code, out, _ := helpDeskPost(t, f.a, "203.0.113.92", again)
		if code != first || !reflect.DeepEqual(out, firstOut) {
			t.Fatalf("insistir debía responder igual que el primer envío: %d %v", code, out)
		}
	}
	again["correo"] = "otra.persona@correo.com"
	if code, out, _ := helpDeskPost(t, f.a, "203.0.113.93", again); code != first || !reflect.DeepEqual(out, firstOut) {
		t.Fatalf("insistir con otro correo debía responder igual: %d %v", code, out)
	}
	var n, reintentos int
	var id int64
	var nombre, telefono, correo, caseIP string
	var last *time.Time
	if err := f.a.pool.QueryRow(f.ctx, `
		SELECT count(*) OVER (), id, reintentos, nombre, telefono_contacto, correo, ip, ultimo_intento_at
		  FROM mesa_ayuda_casos WHERE cedula = $1`, cedula).Scan(&n, &id, &reintentos, &nombre, &telefono, &correo, &caseIP, &last); err != nil {
		t.Fatal(err)
	}
	if n != 1 || reintentos != 3 || last == nil {
		t.Errorf("debía quedar un solo caso con 3 reintentos: casos=%d reintentos=%d último=%v", n, reintentos, last)
	}
	telefono, _ = f.a.cipher.Decrypt(pii.Phone, telefono)
	correo, _ = f.a.cipher.Decrypt(pii.Email, correo)
	if nombre != "Ana María Pérez" || telefono != "3001234567" || correo != "ana.perez@correo.com" || caseIP != ip {
		t.Errorf("insistir no debía cambiar los datos del caso: %s | %s | %s | %s", nombre, telefono, correo, caseIP)
	}
	// Insistir tampoco manda otro aviso: sería una forma de llenar de
	// correos la bandeja de alguien.
	if got := f.notices(id); !reflect.DeepEqual(got, []string{"RECIBIDO:PENDIENTE"}) {
		t.Errorf("insistir no debía encolar otro aviso: %v", got)
	}

	// Otro motivo de la misma persona es otro caso.
	other := helpDeskCase(cedula)
	other["motivo"] = "CODIGO_DOS_PASOS"
	if code, out, _ := helpDeskPost(t, f.a, ip, other); code != http.StatusCreated {
		t.Fatalf("otro motivo: %d %v", code, out)
	}
	if got := f.count(`cedula = $1`, cedula); got != 2 {
		t.Fatalf("con otro motivo debían quedar 2 casos: %d", got)
	}
	// Mientras el caso está en proceso tampoco se duplica.
	if _, err := f.a.pool.Exec(f.ctx,
		`UPDATE mesa_ayuda_casos SET estado = 'EN_PROCESO' WHERE cedula = $1 AND motivo = 'OLVIDE_CONTRASENA'`, cedula); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := helpDeskPost(t, f.a, ip, helpDeskCase(cedula)); code != http.StatusCreated {
		t.Fatalf("insistir con el caso en proceso: %d", code)
	}
	if got := f.count(`cedula = $1`, cedula); got != 2 {
		t.Fatalf("con el caso en proceso no debía crearse otro: %d", got)
	}
	// Cerrado el caso, la misma persona puede abrir uno nuevo por ese motivo.
	if _, err := f.a.pool.Exec(f.ctx,
		`UPDATE mesa_ayuda_casos SET estado = 'RESUELTO', atendido_at = now() WHERE cedula = $1 AND motivo = 'OLVIDE_CONTRASENA'`, cedula); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := helpDeskPost(t, f.a, ip, helpDeskCase(cedula)); code != http.StatusCreated {
		t.Fatalf("caso nuevo después de cerrar el anterior: %d", code)
	}
	if got := f.count(`cedula = $1 AND motivo = 'OLVIDE_CONTRASENA'`, cedula); got != 2 {
		t.Fatalf("debían quedar el caso cerrado y el nuevo: %d", got)
	}
	if got := f.count(`cedula = $1 AND motivo = 'OLVIDE_CONTRASENA' AND estado = 'ABIERTO' AND reintentos = 0`, cedula); got != 1 {
		t.Fatalf("el caso nuevo debía nacer abierto y sin reintentos: %d", got)
	}
}

// Tope de casos nuevos en 24 horas entre todas las direcciones: un ataque
// repartido en muchas direcciones no llena la tabla.
func TestMesaDeAyudaTopeDiario(t *testing.T) {
	f := newHelpDeskFixture(t)
	f.a.helpdesk = newHelpDesk(1000, f.count(`created_at > now() - interval '24 hours'`)+2)
	for i := range 2 {
		ip := fmt.Sprintf("203.0.113.%d", 100+i)
		if code, out, _ := helpDeskPost(t, f.a, ip, helpDeskCase(f.cedula())); code != http.StatusCreated {
			t.Fatalf("caso %d dentro del tope: %d %v", i+1, code, out)
		}
	}
	rejected := f.cedula()
	code, out, header := helpDeskPost(t, f.a, "203.0.113.102", helpDeskCase(rejected))
	if code != http.StatusServiceUnavailable || errorCode(out) != "helpdesk_unavailable" || header.Get("Retry-After") == "" {
		t.Fatalf("pasado el tope el caso debía rechazarse: %d %v", code, out)
	}
	if f.count(`cedula = $1`, rejected) != 0 {
		t.Fatal("pasado el tope no debía guardarse el caso")
	}
	// Sin tope (0) vuelve a recibir.
	f.a.helpdesk = newHelpDesk(1000, 0)
	if code, out, _ := helpDeskPost(t, f.a, "203.0.113.102", helpDeskCase(rejected)); code != http.StatusCreated {
		t.Fatalf("sin tope debía recibirse: %d %v", code, out)
	}
}

// Las dos rutas son públicas: quien no puede ingresar no tiene token. No abren
// ninguna otra ruta de la mesa de ayuda.
func TestMesaDeAyudaRutasPublicas(t *testing.T) {
	f := newHelpDeskFixture(t)
	h := serve(f.a)
	code, out := request(t, h, "", http.MethodGet, "/api/mesa-ayuda/motivos", nil)
	if motivos, _ := out["motivos"].([]any); code != http.StatusOK || len(motivos) < 5 {
		t.Fatalf("los motivos debían entregarse sin sesión: %d %v", code, out)
	}
	// Sin la cabecera de la interfaz (request no la envía) el caso no entra.
	cedula := f.cedula()
	if code, out := request(t, h, "", http.MethodPost, "/api/mesa-ayuda/casos", helpDeskCase(cedula)); code != http.StatusBadRequest {
		t.Fatalf("sin la cabecera de la interfaz debía rechazarse: %d %v", code, out)
	}
	if f.count(`cedula = $1`, cedula) != 0 {
		t.Fatal("el caso rechazado no debía guardarse")
	}
	// Los casos no se pueden leer, cambiar ni borrar por la API.
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		req := httptest.NewRequest(method, "/api/mesa-ayuda/casos", nil)
		req.Header.Set(clientHeader, "web")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s /api/mesa-ayuda/casos no debía existir: %d", method, rec.Code)
		}
	}
}
