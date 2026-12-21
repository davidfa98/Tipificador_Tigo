package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/pii"
)

// Pruebas de integración de la autogestión de contraseña. Requieren
// TEST_DATABASE_URL. Los correos van a un proveedor de prueba: ninguno sale
// de verdad. Cada prueba usa direcciones IP propias para que el tope por IP
// de una no afecte a otra.

const (
	resetOldPassword = "Clave2026segura"
	resetNewPassword = "Nueva2027clave"
)

type resetFixture struct {
	t   *testing.T
	a   *app
	ctx context.Context
	f   *userFixture
	h   http.Handler
	mb  *mailbox
	// net son los tres primeros octetos de las direcciones IP de la prueba.
	net     string
	hash    string
	cedulas []string
}

func newResetFixture(t *testing.T) *resetFixture {
	t.Helper()
	a, ctx := testApp(t)
	return resetFixtureOn(t, a, ctx, newUserFixture(t, a, ctx))
}

// resetFixtureOn monta la autogestión sobre una aplicación de prueba ya
// creada, para combinarla con otros fixtures.
func resetFixtureOn(t *testing.T, a *app, ctx context.Context, f *userFixture) *resetFixture {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(resetOldPassword), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	mb, _ := useMailbox(t, a, 100)
	n := time.Now().UnixNano()
	rf := &resetFixture{
		t: t, a: a, ctx: ctx, f: f, h: serve(a), mb: mb, hash: string(hash),
		net: fmt.Sprintf("10.%d.%d", n%251, (n/251)%251),
	}
	// Sin esperas entre reintentos de envío.
	backoff := resetMailBackoff
	resetMailBackoff = []time.Duration{0, 0}
	// Se registra después del fixture de usuarios para ejecutarse antes: la
	// auditoría de una cédula que no existe no se borra con ningún usuario.
	t.Cleanup(func() {
		resetMailBackoff = backoff
		hashes := make([]string, 0, len(rf.cedulas))
		for _, c := range rf.cedulas {
			hashes = append(hashes, a.cipher.Index(pii.Document, c))
		}
		if _, err := a.pool.Exec(ctx, `
			DELETE FROM password_reset_audit
			 WHERE user_id = ANY($1::bigint[]) OR cedula_hash = ANY($2::text[]) OR ip LIKE $3`,
			f.ids, hashes, rf.net+".%"); err != nil {
			t.Error(err)
		}
	})
	return rf
}

func (rf *resetFixture) ip(n int) string { return fmt.Sprintf("%s.%d", rf.net, n) }

// user crea un Asesor Tienda activo con contraseña conocida. Con correo "" no
// le registra correo.
func (rf *resetFixture) user(nombre, correo string) (int64, string) {
	rf.t.Helper()
	id, cedula := rf.f.add(nombre+" "+rf.f.tag, auth.RoleAsesorTienda, anyStore(rf.t, rf.a, rf.ctx), true, rf.hash)
	if correo != "" {
		setEmail(rf.t, rf.a, rf.ctx, id, correo)
	}
	rf.cedulas = append(rf.cedulas, cedula)
	return id, cedula
}

func (rf *resetFixture) mail(local string) string {
	return fmt.Sprintf("%s.%s@example.com", local, rf.f.tag)
}

// post llama a una ruta pública como el navegador, desde la dirección ip.
// Devuelve además el cuerpo tal cual, para comparar respuestas letra por letra.
func (rf *resetFixture) post(ip, path string, body any) (int, map[string]any, string) {
	rf.t.Helper()
	return rf.send(ip, path, body, true)
}

func (rf *resetFixture) send(ip, path string, body any, client bool) (int, map[string]any, string) {
	rf.t.Helper()
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(body); err != nil {
		rf.t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, path, &buf)
	if client {
		req.Header.Set(clientHeader, "web")
	}
	req.Header.Set("X-Forwarded-For", ip)
	rec := httptest.NewRecorder()
	rf.h.ServeHTTP(rec, req)
	out := map[string]any{}
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			rf.t.Fatalf("POST %s: respuesta sin JSON: %s", path, rec.Body.String())
		}
	}
	return rec.Code, out, rec.Body.String()
}

// forgot pide el enlace para la cédula y exige la respuesta de siempre.
func (rf *resetFixture) forgot(ip, cedula string) string {
	rf.t.Helper()
	code, _, raw := rf.post(ip, "/api/auth/password/forgot", map[string]string{"cedula": cedula})
	if code != http.StatusOK {
		rf.t.Fatalf("pedir el enlace para %s: %d %s", cedula, code, raw)
	}
	return raw
}

// link es un enlace guardado en la base.
type storedLink struct {
	id        int64
	tokenHash string
	expires   time.Time
	used      bool
	revoked   bool
}

func (rf *resetFixture) links(userID int64) []storedLink {
	rf.t.Helper()
	rows, err := rf.a.pool.Query(rf.ctx, `
		SELECT id, token_hash, expires_at, used_at IS NOT NULL, revoked_at IS NOT NULL
		  FROM password_resets WHERE user_id = $1::bigint ORDER BY id`, userID)
	if err != nil {
		rf.t.Fatal(err)
	}
	defer rows.Close()
	var out []storedLink
	for rows.Next() {
		var l storedLink
		if err := rows.Scan(&l.id, &l.tokenHash, &l.expires, &l.used, &l.revoked); err != nil {
			rf.t.Fatal(err)
		}
		out = append(out, l)
	}
	return out
}

// sent devuelve los correos que el proveedor recibió con esa llave.
func (rf *resetFixture) sent(key string) []map[string]any {
	rf.mb.mu.Lock()
	defer rf.mb.mu.Unlock()
	return rf.mb.sent[key]
}

// mails cuenta los correos con el enlace que recibió el usuario.
func (rf *resetFixture) mails(userID int64) int {
	rf.t.Helper()
	n := 0
	for _, l := range rf.links(userID) {
		n += len(rf.sent(fmt.Sprintf("clave-enlace-%d", l.id)))
	}
	return n
}

// mailsTo devuelve los asuntos de todos los correos enviados a una dirección.
func (rf *resetFixture) mailsTo(correo string) []string {
	rf.mb.mu.Lock()
	defer rf.mb.mu.Unlock()
	var asuntos []string
	for _, envios := range rf.mb.sent {
		for _, m := range envios {
			if to, _ := m["to"].([]any); len(to) == 1 && to[0] == correo {
				asunto, _ := m["subject"].(string)
				asuntos = append(asuntos, asunto)
			}
		}
	}
	return asuntos
}

// token pide el enlace y lo saca del correo, como lo haría el usuario.
func (rf *resetFixture) token(ip string, userID int64, cedula string) string {
	rf.t.Helper()
	rf.forgot(ip, cedula)
	ls := rf.links(userID)
	if len(ls) == 0 {
		rf.t.Fatalf("no quedó ningún enlace para el usuario %d", userID)
	}
	last := ls[len(ls)-1]
	sent := rf.sent(fmt.Sprintf("clave-enlace-%d", last.id))
	if len(sent) != 1 {
		rf.t.Fatalf("se esperaba un correo con el enlace %d, llegaron %d", last.id, len(sent))
	}
	text, _ := sent[0]["text"].(string)
	const mark = "https://gestion.example.com/restablecer#token="
	i := strings.Index(text, mark)
	if i < 0 {
		rf.t.Fatalf("el correo no trae el enlace: %s", text)
	}
	tok := strings.Fields(text[i+len(mark):])[0]
	if html, _ := sent[0]["html"].(string); !strings.Contains(html, mark+tok) {
		rf.t.Fatal("el botón del correo no lleva el mismo enlace que el texto")
	}
	return tok
}

func (rf *resetFixture) audit(userID int64, accion string) int {
	rf.t.Helper()
	var n int
	if err := rf.a.pool.QueryRow(rf.ctx,
		`SELECT count(*) FROM password_reset_audit WHERE user_id = $1::bigint AND accion = $2`, userID, accion).Scan(&n); err != nil {
		rf.t.Fatal(err)
	}
	return n
}

func (rf *resetFixture) auditCedula(cedula, accion string) int {
	rf.t.Helper()
	var n int
	if err := rf.a.pool.QueryRow(rf.ctx,
		`SELECT count(*) FROM password_reset_audit WHERE cedula_hash = $1 AND accion = $2`,
		rf.a.cipher.Index(pii.Document, cedula), accion).Scan(&n); err != nil {
		rf.t.Fatal(err)
	}
	return n
}

func (rf *resetFixture) login(cedula, password string) (int, map[string]any) {
	rf.t.Helper()
	return request(rf.t, rf.h, "", http.MethodPost, "/api/auth/login", map[string]string{"username": cedula, "password": password})
}

func (rf *resetFixture) reset(ip, token, password string) (int, map[string]any) {
	rf.t.Helper()
	status, out, _ := rf.post(ip, "/api/auth/password/reset", map[string]string{"token": token, "new_password": password})
	return status, out
}

func (rf *resetFixture) validate(ip, token string) (int, map[string]any) {
	rf.t.Helper()
	status, out, _ := rf.post(ip, "/api/auth/password/reset/validate", map[string]string{"token": token})
	return status, out
}

// Nadie puede adivinar qué cédulas están registradas: la respuesta es la
// misma, letra por letra, para una cuenta con correo, una sin correo, una
// inactiva, una cédula que no existe y una solicitud por encima del límite.
// Solo la cuenta activa con correo recibe el enlace.
func TestClaveLaRespuestaNoDelataSiLaCedulaExiste(t *testing.T) {
	rf := newResetFixture(t)
	conCorreo, cedulaConCorreo := rf.user("Con Correo", rf.mail("con"))
	sinCorreo, cedulaSinCorreo := rf.user("Sin Correo", "")
	inactivo, cedulaInactivo := rf.user("Inactivo", rf.mail("inactivo"))
	if _, err := rf.a.pool.Exec(rf.ctx, `UPDATE users SET is_active = FALSE WHERE id = $1::bigint`, inactivo); err != nil {
		t.Fatal(err)
	}
	// Una cédula con el formato correcto que no es de ningún usuario.
	noExiste := fmt.Sprintf("%d99", rf.f.base)
	rf.cedulas = append(rf.cedulas, noExiste)

	want := rf.forgot(rf.ip(1), cedulaConCorreo)
	if !strings.Contains(want, "Si la cédula tiene un correo registrado") || !strings.Contains(want, "15 minutos") ||
		!strings.Contains(want, "mesa de ayuda") {
		t.Fatalf("mensaje inesperado: %s", want)
	}
	for nombre, cedula := range map[string]string{
		"sin correo": cedulaSinCorreo, "inactivo": cedulaInactivo, "no existe": noExiste,
	} {
		if got := rf.forgot(rf.ip(2), cedula); got != want {
			t.Errorf("%s: la respuesta cambia\n  con correo: %s\n  %s: %s", nombre, want, nombre, got)
		}
	}
	// Por encima del tope por cédula (3 en una hora) la respuesta sigue igual.
	for i := 0; i < 4; i++ {
		if got := rf.forgot(rf.ip(10+i), noExiste); got != want {
			t.Errorf("solicitud %d de la cédula que no existe: la respuesta cambia: %s", i+2, got)
		}
	}

	if n := rf.mails(conCorreo); n != 1 {
		t.Errorf("la cuenta con correo debía recibir un enlace, recibió %d", n)
	}
	for nombre, id := range map[string]int64{"sin correo": sinCorreo, "inactivo": inactivo} {
		if ls := rf.links(id); len(ls) != 0 {
			t.Errorf("%s: no debía crearse ningún enlace, hay %d", nombre, len(ls))
		}
	}
	rf.mb.mu.Lock()
	total := len(rf.mb.sent)
	rf.mb.mu.Unlock()
	if total != 1 {
		t.Errorf("solo debía salir un correo, salieron %d", total)
	}

	// Cada desenlace queda en la auditoría, con la cédula como huella.
	if rf.audit(conCorreo, resetEnviado) != 1 || rf.audit(sinCorreo, resetSinCorreo) != 1 ||
		rf.audit(inactivo, resetInactivo) != 1 {
		t.Error("falta el desenlace de alguna solicitud en la auditoría")
	}
	if n := rf.auditCedula(noExiste, resetSinUsuario); n != 3 {
		t.Errorf("la cédula que no existe debía quedar 3 veces como SIN_USUARIO, quedó %d", n)
	}
	if n := rf.auditCedula(noExiste, resetLimite); n != 2 {
		t.Errorf("las solicitudes sobre el tope debían quedar como SOLICITUD_LIMITE, quedaron %d", n)
	}
	var enClaro int
	if err := rf.a.pool.QueryRow(rf.ctx, `
		SELECT count(*) FROM password_reset_audit
		 WHERE ip LIKE $1 AND (cedula_hash = ANY($2::text[]) OR coalesce(detalle, '') ~ '[0-9]{6,}')`,
		rf.net+".%", rf.cedulas).Scan(&enClaro); err != nil {
		t.Fatal(err)
	}
	if enClaro != 0 {
		t.Error("la auditoría guarda una cédula en claro")
	}

	// El formato de la cédula se valida sin mirar la base, y un formulario de
	// otro sitio (sin la cabecera del cliente) no puede pedir enlaces.
	if code, out, _ := rf.post(rf.ip(3), "/api/auth/password/forgot", map[string]string{"cedula": "abc"}); code != http.StatusUnprocessableEntity {
		t.Errorf("cédula con letras: %d %v", code, out)
	}
	if code, _, _ := rf.send(rf.ip(3), "/api/auth/password/forgot", map[string]string{"cedula": cedulaConCorreo}, false); code != http.StatusBadRequest {
		t.Errorf("sin la cabecera del cliente debía rechazarse, respondió %d", code)
	}
	if n := rf.mails(conCorreo); n != 1 {
		t.Errorf("la solicitud sin cabecera no debía enviar otro enlace: %d", n)
	}
}

// El enlace sirve una sola vez. En la base solo queda la huella del token.
// Al usarlo cambia la contraseña con las reglas de siempre y se cierran todas
// las sesiones del usuario. El cambio no envía un correo de confirmación: el
// único correo de todo el flujo es el del enlace.
func TestClaveElEnlaceSirveUnaSolaVez(t *testing.T) {
	rf := newResetFixture(t)
	id, cedula := rf.user("Un Uso", rf.mail("uso"))

	// Dos sesiones abiertas antes del cambio.
	for i := 0; i < 2; i++ {
		if code, out := rf.login(cedula, resetOldPassword); code != http.StatusOK || out["access_token"] == nil {
			t.Fatalf("ingreso inicial: %d %v", code, out)
		}
	}
	tok := rf.token(rf.ip(1), id, cedula)

	ls := rf.links(id)
	if len(ls) != 1 || ls[0].tokenHash != hashToken(tok) || ls[0].tokenHash == tok {
		t.Fatalf("la base debe guardar solo la huella del token: %+v", ls)
	}
	var enClaro int
	if err := rf.a.pool.QueryRow(rf.ctx,
		`SELECT count(*) FROM password_resets pr WHERE pr.user_id = $1::bigint AND to_jsonb(pr)::text LIKE '%' || $2 || '%'`,
		id, tok).Scan(&enClaro); err != nil {
		t.Fatal(err)
	}
	if enClaro != 0 {
		t.Fatal("el token quedó en claro en la base")
	}
	if ttl := time.Until(ls[0].expires); ttl > 15*time.Minute || ttl < 14*time.Minute {
		t.Errorf("el enlace debe vencer en 15 minutos, vence en %s", ttl)
	}

	if code, out := rf.validate(rf.ip(1), tok); code != http.StatusOK || out["valid"] != true {
		t.Fatalf("comprobar el enlace: %d %v", code, out)
	}
	// Una contraseña que no cumple las reglas se rechaza y no gasta el enlace.
	for _, weak := range []string{"corta1A", "sinnumeros", cedula} {
		if code, out := rf.reset(rf.ip(1), tok, weak); code != http.StatusUnprocessableEntity {
			t.Errorf("contraseña %q: se esperaba 422, respondió %d %v", weak, code, out)
		}
	}
	if code, _ := rf.login(cedula, resetOldPassword); code != http.StatusOK {
		t.Fatal("una contraseña rechazada no debía cambiar la anterior")
	}

	code, out := rf.reset(rf.ip(1), tok, resetNewPassword)
	if code != http.StatusOK || out["unlocked"] != false {
		t.Fatalf("cambiar la contraseña: %d %v", code, out)
	}
	// El mismo enlace ya no sirve: ni para cambiarla otra vez ni para comprobarlo.
	if code, out := rf.reset(rf.ip(1), tok, "Otra2028clave"); code != http.StatusBadRequest || errorCode(out) != "invalid_reset_token" {
		t.Fatalf("reutilizar el enlace debía rechazarse: %d %v", code, out)
	}
	if code, out := rf.validate(rf.ip(1), tok); code != http.StatusBadRequest || errorCode(out) != "invalid_reset_token" {
		t.Fatalf("un enlace usado no debía verse vigente: %d %v", code, out)
	}
	if code, _ := rf.login(cedula, "Otra2028clave"); code == http.StatusOK {
		t.Fatal("el segundo uso del enlace cambió la contraseña")
	}
	if code, out := rf.login(cedula, resetOldPassword); code != http.StatusUnauthorized {
		t.Errorf("la contraseña anterior debía dejar de servir: %d %v", code, out)
	}

	// Las tres sesiones abiertas con la contraseña anterior quedaron cerradas.
	var abiertas, cerradas int
	if err := rf.a.pool.QueryRow(rf.ctx, `
		SELECT count(*) FILTER (WHERE revoked_at IS NULL), count(*) FILTER (WHERE revoked_at IS NOT NULL)
		  FROM user_sessions WHERE user_id = $1::bigint`, id).Scan(&abiertas, &cerradas); err != nil {
		t.Fatal(err)
	}
	if abiertas != 0 || cerradas != 3 {
		t.Errorf("sesiones tras el cambio: %d abiertas y %d cerradas, se esperaban 0 y 3", abiertas, cerradas)
	}
	if code, out := rf.login(cedula, resetNewPassword); code != http.StatusOK || out["access_token"] == nil {
		t.Fatalf("ingreso con la contraseña nueva: %d %v", code, out)
	}

	// Cambiar la contraseña no envía nada más: al correo registrado solo le
	// llegó el enlace.
	if got := rf.mailsTo(rf.mail("uso")); len(got) != 1 || got[0] != "Crea tu contraseña nueva" {
		t.Errorf("al usuario solo debía llegarle el correo del enlace, le llegaron: %q", got)
	}

	if rf.auditCedula(cedula, resetSolicitud) != 1 || rf.audit(id, resetEnviado) != 1 || rf.audit(id, resetCambiada) != 1 {
		t.Error("faltan la solicitud, el envío o el cambio en la auditoría")
	}
	if rf.audit(id, resetDesbloqueada) != 0 {
		t.Error("la cuenta no estaba bloqueada: no debía quedar un desbloqueo en la auditoría")
	}
	var invalidos int
	if err := rf.a.pool.QueryRow(rf.ctx,
		`SELECT count(*) FROM password_reset_audit WHERE accion = $1 AND ip = $2`, resetEnlaceInvalido, rf.ip(1)).Scan(&invalidos); err != nil {
		t.Fatal(err)
	}
	if invalidos != 2 {
		t.Errorf("los dos intentos con el enlace usado debían quedar en la auditoría, quedaron %d", invalidos)
	}
}

// Varios intentos simultáneos con el mismo enlace: pasa uno solo.
func TestClaveEnlaceUsadoALaVezSoloPasaUno(t *testing.T) {
	rf := newResetFixture(t)
	id, cedula := rf.user("A La Vez", rf.mail("vez"))
	tok := rf.token(rf.ip(1), id, cedula)

	const intentos = 6
	codes := make([]int, intentos)
	var wg sync.WaitGroup
	for i := 0; i < intentos; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			codes[i], _ = rf.reset(rf.ip(1), tok, fmt.Sprintf("Carrera%d2027clave", i))
		}(i)
	}
	wg.Wait()
	ok, winner := 0, -1
	for i, c := range codes {
		switch c {
		case http.StatusOK:
			ok++
			winner = i
		case http.StatusBadRequest:
		default:
			t.Errorf("intento %d: respuesta inesperada %d", i, c)
		}
	}
	if ok != 1 {
		t.Fatalf("con el mismo enlace debía pasar un solo intento, pasaron %d: %v", ok, codes)
	}
	if code, _ := rf.login(cedula, fmt.Sprintf("Carrera%d2027clave", winner)); code != http.StatusOK {
		t.Error("la contraseña vigente debe ser la del único intento que pasó")
	}
	if n := rf.audit(id, resetCambiada); n != 1 {
		t.Errorf("la auditoría debía tener un solo cambio, tiene %d", n)
	}
}

// El enlace vence, se anula al pedir otro y deja de servir si la cuenta se
// desactiva. Un token inventado tampoco sirve.
func TestClaveEnlaceVenceYSeAnulaAlPedirOtro(t *testing.T) {
	rf := newResetFixture(t)
	id, cedula := rf.user("Vence", rf.mail("vence"))

	primero := rf.token(rf.ip(1), id, cedula)
	segundo := rf.token(rf.ip(1), id, cedula)
	if primero == segundo {
		t.Fatal("cada solicitud debe crear un enlace distinto")
	}
	ls := rf.links(id)
	if len(ls) != 2 || !ls[0].revoked || ls[1].revoked || ls[1].used {
		t.Fatalf("pedir otro enlace debía anular el anterior y dejar uno solo vigente: %+v", ls)
	}
	if code, out := rf.reset(rf.ip(1), primero, resetNewPassword); code != http.StatusBadRequest || errorCode(out) != "invalid_reset_token" {
		t.Fatalf("el enlace anterior debía dejar de servir: %d %v", code, out)
	}
	if code, _ := rf.validate(rf.ip(1), segundo); code != http.StatusOK {
		t.Fatal("el enlace nuevo debía seguir vigente")
	}

	// Con la cuenta desactivada el enlace no sirve; al reactivarla, sí.
	setActive := func(active bool) {
		if _, err := rf.a.pool.Exec(rf.ctx, `UPDATE users SET is_active = $2::boolean WHERE id = $1::bigint`, id, active); err != nil {
			t.Fatal(err)
		}
	}
	setActive(false)
	if code, _ := rf.reset(rf.ip(1), segundo, resetNewPassword); code != http.StatusBadRequest {
		t.Fatalf("una cuenta inactiva no debía poder cambiar su contraseña: %d", code)
	}
	setActive(true)

	// Pasados los 15 minutos el enlace vence.
	if _, err := rf.a.pool.Exec(rf.ctx,
		`UPDATE password_resets SET created_at = now() - interval '15 minutes 1 second', expires_at = now() - interval '1 second'
		  WHERE id = $1::bigint`, ls[1].id); err != nil {
		t.Fatal(err)
	}
	if code, out := rf.validate(rf.ip(1), segundo); code != http.StatusBadRequest || errorCode(out) != "invalid_reset_token" {
		t.Fatalf("un enlace vencido no debía verse vigente: %d %v", code, out)
	}
	if code, out := rf.reset(rf.ip(1), segundo, resetNewPassword); code != http.StatusBadRequest || errorCode(out) != "invalid_reset_token" {
		t.Fatalf("un enlace vencido no debía servir: %d %v", code, out)
	}
	for _, inventado := range []string{"", "corto", strings.Repeat("A", 43), segundo + "x"} {
		if code, _ := rf.reset(rf.ip(1), inventado, resetNewPassword); code != http.StatusBadRequest {
			t.Errorf("token inventado %q: se esperaba 400, respondió %d", inventado, code)
		}
	}
	if code, _ := rf.login(cedula, resetOldPassword); code != http.StatusOK {
		t.Fatal("ningún enlace inválido debía cambiar la contraseña")
	}
	if rf.audit(id, resetCambiada) != 0 {
		t.Error("no debía quedar ningún cambio de contraseña en la auditoría")
	}
}

// Tres solicitudes por cédula y tres por dirección IP en una hora. La cuarta
// recibe la misma respuesta, pero no crea enlace ni envía correo.
func TestClaveLimiteDeSolicitudesPorCedulaYPorIP(t *testing.T) {
	rf := newResetFixture(t)

	// Por cédula, aunque cada solicitud venga de otra dirección.
	id, cedula := rf.user("Tope Cedula", rf.mail("tope"))
	for i := 0; i < 3; i++ {
		rf.forgot(rf.ip(1+i), cedula)
	}
	if n := rf.mails(id); n != 3 {
		t.Fatalf("las tres primeras solicitudes debían enviar el enlace, se enviaron %d", n)
	}
	rf.forgot(rf.ip(4), cedula)
	rf.forgot(rf.ip(5), cedula)
	if n, l := rf.mails(id), len(rf.links(id)); n != 3 || l != 3 {
		t.Fatalf("sobre el tope por cédula no debía salir otro enlace: %d correos, %d enlaces", n, l)
	}
	if n := rf.auditCedula(cedula, resetSolicitud); n != 3 {
		t.Errorf("solicitudes contadas: %d, se esperaban 3", n)
	}
	if n := rf.auditCedula(cedula, resetLimite); n != 2 {
		t.Errorf("las solicitudes sobre el tope debían quedar en la auditoría, quedaron %d", n)
	}
	// El último enlace enviado sigue sirviendo: el tope no lo anula.
	ls := rf.links(id)
	if ls[2].revoked || !ls[0].revoked || !ls[1].revoked {
		t.Errorf("solo el último enlace debía seguir vigente: %+v", ls)
	}

	// Por dirección IP, aunque cada solicitud sea de otra cédula.
	var ids []int64
	var cedulas []string
	for i := 0; i < 4; i++ {
		uid, c := rf.user(fmt.Sprintf("Tope Ip %d", i), rf.mail(fmt.Sprintf("ip%d", i)))
		ids, cedulas = append(ids, uid), append(cedulas, c)
	}
	const mismaIP = 50
	for i := 0; i < 4; i++ {
		rf.forgot(rf.ip(mismaIP), cedulas[i])
	}
	for i := 0; i < 3; i++ {
		if n := rf.mails(ids[i]); n != 1 {
			t.Errorf("la solicitud %d desde la misma dirección debía enviar el enlace: %d", i+1, n)
		}
	}
	if n, l := rf.mails(ids[3]), len(rf.links(ids[3])); n != 0 || l != 0 {
		t.Fatalf("la cuarta solicitud desde la misma dirección no debía crear enlace: %d correos, %d enlaces", n, l)
	}
	// Desde otra dirección esa cédula sí puede pedirlo.
	rf.forgot(rf.ip(mismaIP+1), cedulas[3])
	if n := rf.mails(ids[3]); n != 1 {
		t.Errorf("desde otra dirección debía enviarse el enlace: %d", n)
	}

	// Pasada una hora, el tope se libera.
	if _, err := rf.a.pool.Exec(rf.ctx, `
		UPDATE password_reset_audit SET created_at = created_at - interval '61 minutes'
		 WHERE ip LIKE $1`, rf.net+".%"); err != nil {
		t.Fatal(err)
	}
	rf.forgot(rf.ip(mismaIP), cedula)
	if n := rf.mails(id); n != 4 {
		t.Errorf("pasada una hora debía enviarse un enlace nuevo: %d", n)
	}
}

// Dos solicitudes simultáneas no pasan las dos por encima del tope.
func TestClaveLimiteAguantaSolicitudesSimultaneas(t *testing.T) {
	rf := newResetFixture(t)
	id, cedula := rf.user("Rafaga", rf.mail("rafaga"))
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			rf.post(rf.ip(1+i), "/api/auth/password/forgot", map[string]string{"cedula": cedula})
		}(i)
	}
	wg.Wait()
	if n := rf.auditCedula(cedula, resetSolicitud); n != 3 {
		t.Errorf("de ocho solicitudes simultáneas debían aceptarse tres, se aceptaron %d", n)
	}
	if n := rf.auditCedula(cedula, resetLimite); n != 5 {
		t.Errorf("las otras cinco debían quedar como sobre el tope, quedaron %d", n)
	}
	if n := rf.mails(id); n != 3 {
		t.Errorf("debían salir tres enlaces, salieron %d", n)
	}
	vivos := 0
	for _, l := range rf.links(id) {
		if !l.revoked && !l.used {
			vivos++
		}
	}
	if vivos != 1 {
		t.Errorf("debía quedar un solo enlace vigente, quedaron %d", vivos)
	}
}

// Quien quedó bloqueado por intentos fallidos se desbloquea al crear su
// contraseña nueva.
func TestClaveDesbloqueaLaCuenta(t *testing.T) {
	rf := newResetFixture(t)
	id, cedula := rf.user("Bloqueado", rf.mail("bloqueado"))
	if _, err := rf.a.pool.Exec(rf.ctx, `
		UPDATE users SET failed_attempts = 5, locked_until = now() + interval '15 minutes' WHERE id = $1::bigint`, id); err != nil {
		t.Fatal(err)
	}
	if code, out := rf.login(cedula, resetOldPassword); code != http.StatusLocked {
		t.Fatalf("la cuenta debía estar bloqueada: %d %v", code, out)
	}
	tok := rf.token(rf.ip(1), id, cedula)
	if code, out := rf.reset(rf.ip(1), tok, resetNewPassword); code != http.StatusOK || out["unlocked"] != true {
		t.Fatalf("cambiar la contraseña de una cuenta bloqueada: %d %v", code, out)
	}
	var bloqueada bool
	var fallidos int
	if err := rf.a.pool.QueryRow(rf.ctx,
		`SELECT locked_until IS NOT NULL, failed_attempts FROM users WHERE id = $1::bigint`, id).Scan(&bloqueada, &fallidos); err != nil {
		t.Fatal(err)
	}
	if bloqueada || fallidos != 0 {
		t.Errorf("la cuenta debía quedar desbloqueada y sin intentos fallidos: bloqueada=%v fallidos=%d", bloqueada, fallidos)
	}
	if code, out := rf.login(cedula, resetNewPassword); code != http.StatusOK {
		t.Fatalf("ingreso tras el desbloqueo: %d %v", code, out)
	}
	if rf.audit(id, resetCambiada) != 1 || rf.audit(id, resetDesbloqueada) != 1 {
		t.Error("el cambio y el desbloqueo deben quedar en la auditoría")
	}
}

// La verificación en dos pasos se retiró: quienes antes debían dar el código
// de su app (el Administrador, el Líder y el Back de Accesos) ingresan solo
// con su contraseña y cambian la contraseña solo con el enlace del correo. Un
// campo "code" que todavía envíe una pantalla anterior se rechaza como
// cualquier campo desconocido, sin gastar el enlace.
func TestClaveEIngresoSinVerificacionEnDosPasos(t *testing.T) {
	m := newAccountFixture(t)
	rf := resetFixtureOn(t, m.a, m.ctx, m.f)
	for _, role := range []string{auth.RoleAdministrador, auth.RoleLider, auth.RoleBack} {
		id, cedula, _ := m.user(role)
		rf.cedulas = append(rf.cedulas, cedula)
		setEmail(t, m.a, m.ctx, id, rf.mail(strings.ToLower(role)))

		code, out := m.login(cedula)
		if code != http.StatusOK || out["access_token"] == nil {
			t.Fatalf("%s debía ingresar solo con la contraseña: %d %v", role, code, out)
		}
		for _, campo := range []string{"mfa_required", "mfa", "backup_codes"} {
			if _, ok := out[campo]; ok {
				t.Errorf("%s: el ingreso ya no debe responder %s", role, campo)
			}
		}

		tok := rf.token(rf.ip(1), id, cedula)
		code, out = rf.validate(rf.ip(1), tok)
		if _, pide := out["mfa_required"]; code != http.StatusOK || out["valid"] != true || pide {
			t.Fatalf("%s: comprobar el enlace: %d %v", role, code, out)
		}
		if status, _, _ := rf.post(rf.ip(1), "/api/auth/password/reset",
			map[string]string{"token": tok, "new_password": resetNewPassword, "code": "123456"}); status != http.StatusBadRequest {
			t.Fatalf("%s: un campo que ya no existe debía rechazarse: %d", role, status)
		}
		if code, out := rf.reset(rf.ip(1), tok, resetNewPassword); code != http.StatusOK {
			t.Fatalf("%s: el enlace debía bastar para cambiar la contraseña: %d %v", role, code, out)
		}
		code, out = request(t, rf.h, "", http.MethodPost, "/api/auth/login",
			map[string]string{"username": cedula, "password": resetNewPassword})
		if code != http.StatusOK || out["access_token"] == nil {
			t.Fatalf("%s debía ingresar con la contraseña nueva: %d %v", role, code, out)
		}
	}
	// Las rutas del segundo paso ya no existen.
	for _, path := range []string{"/api/auth/mfa/verify", "/api/auth/mfa/enroll"} {
		noRoute(t, rf.h, "", path)
	}
}

// Pedir el enlace es público y cada solicitud escribe en la base: tiene un
// tope por minuto por dirección IP que corta antes de llegar a ella. Pasado el
// tope no queda ni un renglón más en la auditoría, y otra dirección sigue
// siendo atendida.
func TestClaveTopeDeSolicitudesPorMinuto(t *testing.T) {
	rf := newResetFixture(t)
	rf.a.resets.requests = testPasswordResetAttempts(2)
	renglones := func() int {
		t.Helper()
		var n int
		if err := rf.a.pool.QueryRow(rf.ctx,
			`SELECT count(*) FROM password_reset_audit WHERE ip = $1`, rf.ip(1)).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	// Cédulas que no existen: el tope no depende de la cuenta.
	cedula := func(i int) string { return fmt.Sprintf("%d%d", rf.f.base, 90+i) }
	for i := 1; i <= 2; i++ {
		rf.cedulas = append(rf.cedulas, cedula(i))
		rf.forgot(rf.ip(1), cedula(i))
	}
	antes := renglones()
	if antes == 0 {
		t.Fatal("las dos primeras solicitudes debían quedar en la auditoría")
	}
	for i := 3; i <= 6; i++ {
		rf.cedulas = append(rf.cedulas, cedula(i))
		code, out, _ := rf.post(rf.ip(1), "/api/auth/password/forgot", map[string]string{"cedula": cedula(i)})
		if code != http.StatusTooManyRequests || errorCode(out) != "too_many_requests" {
			t.Fatalf("la solicitud %d desde la misma dirección debía frenarse: %d %v", i, code, out)
		}
	}
	if despues := renglones(); despues != antes {
		t.Errorf("una solicitud frenada no debía llegar a la base: había %d renglones y quedaron %d", antes, despues)
	}
	// Otra dirección no paga por la primera.
	rf.cedulas = append(rf.cedulas, cedula(7))
	rf.forgot(rf.ip(2), cedula(7))
}

// Las comprobaciones de enlaces tienen tope por dirección IP: nadie puede
// probar tokens en masa.
func TestClaveTopeDeIntentosConEnlaces(t *testing.T) {
	rf := newResetFixture(t)
	rf.a.resets.attempts = testPasswordResetAttempts(3)
	for i := 1; i <= 3; i++ {
		if code, _ := rf.validate(rf.ip(1), strings.Repeat("B", 43)); code != http.StatusBadRequest {
			t.Fatalf("intento %d: se esperaba 400, respondió %d", i, code)
		}
	}
	if code, out := rf.validate(rf.ip(1), strings.Repeat("B", 43)); code != http.StatusTooManyRequests {
		t.Fatalf("el cuarto intento desde la misma dirección debía frenarse: %d %v", code, out)
	}
	if code, out := rf.reset(rf.ip(1), strings.Repeat("B", 43), resetNewPassword); code != http.StatusTooManyRequests {
		t.Fatalf("el tope también vale para usar enlaces: %d %v", code, out)
	}
	if code, _ := rf.validate(rf.ip(2), strings.Repeat("B", 43)); code != http.StatusBadRequest {
		t.Errorf("otra dirección no debía verse afectada: %d", code)
	}
}

// Si el proveedor rechaza el correo, el enlace no queda vivo y el fallo queda
// en la auditoría. La respuesta a quien lo pidió no cambia.
func TestClaveEnlaceQueNoLlegaNoQuedaVivo(t *testing.T) {
	rf := newResetFixture(t)
	id, cedula := rf.user("Sin Entrega", rf.mail("entrega"))
	want := rf.forgot(rf.ip(1), fmt.Sprintf("%d98", rf.f.base))
	rf.cedulas = append(rf.cedulas, fmt.Sprintf("%d98", rf.f.base))
	rf.mb.respond(http.StatusInternalServerError)
	if got := rf.forgot(rf.ip(2), cedula); got != want {
		t.Errorf("la respuesta no debe delatar un fallo de envío: %s", got)
	}
	ls := rf.links(id)
	if len(ls) != 1 || !ls[0].revoked {
		t.Fatalf("el enlace que no llegó debía quedar anulado: %+v", ls)
	}
	if rf.audit(id, resetEnvioFallido) != 1 || rf.audit(id, resetEnviado) != 0 {
		t.Error("el fallo de envío debía quedar en la auditoría")
	}
}

// El correo usa la plantilla de la mesa de ayuda, sin el recuadro del caso.
func TestClaveCorreoConLaPlantillaDeLaMesaDeAyuda(t *testing.T) {
	const link = "https://gestion.example.com/restablecer#token=abc123"
	msg, err := renderResetMail("Ana Pérez <b>", link, 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{link, "Crear mi contraseña nueva", "15 minutos", "una sola vez", "#0119B9"} {
		if !strings.Contains(msg.HTML, want) {
			t.Errorf("al correo del enlace le falta %q", want)
		}
	}
	if strings.Contains(msg.HTML, "<b>") || !strings.Contains(msg.Text, link) || !strings.Contains(msg.Text, "15 minutos") {
		t.Error("el correo del enlace debe escapar el nombre y llevar el enlace en la versión de texto")
	}
	if strings.Contains(msg.HTML, "Caso") || strings.Contains(msg.Text, "Caso") {
		t.Error("el correo del enlace no debe llevar el recuadro del caso de la mesa de ayuda")
	}
}
