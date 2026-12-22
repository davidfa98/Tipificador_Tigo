package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/pii"
)

// Pruebas de integración de los avisos por correo. Requieren
// TEST_DATABASE_URL. El proveedor es un servidor de prueba que responde como
// Resend: ningún correo sale de verdad. Los avisos van al correo registrado
// del usuario de la cédula del caso.

// mailbox es el proveedor de prueba. Guarda cada correo por su llave de
// idempotencia, que lleva el id del aviso.
type mailbox struct {
	mu     sync.Mutex
	status int
	sent   map[string][]map[string]any
	auth   map[string]string
	n      int
}

func (mb *mailbox) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	body := map[string]any{}
	_ = json.Unmarshal(raw, &body)
	mb.mu.Lock()
	defer mb.mu.Unlock()
	key := r.Header.Get("Idempotency-Key")
	mb.sent[key] = append(mb.sent[key], body)
	mb.auth[key] = r.Header.Get("Authorization")
	w.Header().Set("Content-Type", "application/json")
	if mb.status != http.StatusOK {
		w.WriteHeader(mb.status)
		_, _ = fmt.Fprintf(w, `{"statusCode":%d,"message":"respuesta de prueba %d"}`, mb.status, mb.status)
		return
	}
	mb.n++
	_, _ = fmt.Fprintf(w, `{"id":"prueba-%d"}`, mb.n)
}

func (mb *mailbox) respond(status int) {
	mb.mu.Lock()
	mb.status = status
	mb.mu.Unlock()
}

// to devuelve los correos que recibió el proveedor para el aviso id.
func (mb *mailbox) to(aviso int64) []map[string]any {
	mb.mu.Lock()
	defer mb.mu.Unlock()
	return mb.sent[fmt.Sprintf("mesa-ayuda-aviso-%d", aviso)]
}

// useMailbox enciende los avisos de a contra un proveedor de prueba.
func useMailbox(t *testing.T, a *app, perAddress int) (*mailbox, *helpDeskMailer) {
	t.Helper()
	mb := &mailbox{status: http.StatusOK, sent: map[string][]map[string]any{}, auth: map[string]string{}}
	srv := httptest.NewServer(mb)
	t.Cleanup(srv.Close)
	loc, err := time.LoadLocation("America/Bogota")
	if err != nil {
		t.Fatal(err)
	}
	a.mailCfg = mailConfig{
		apiKey: "re_prueba", apiURL: srv.URL, from: mailDefaultFrom, appURL: "https://gestion.example.com",
		perAddress: perAddress, timeout: 5 * time.Second, loc: loc,
	}
	a.mailer = newHelpDeskMailer(a.pool, a.cipher, a.mailCfg, a.helpDeskLabels)
	return mb, a.mailer
}

// notice es un aviso de la cola, leído de la base.
type notice struct {
	id        int64
	estado    string
	intentos  int
	proveedor *string
	err       *string
	enviado   *time.Time
	espera    time.Duration
}

func readNotice(t *testing.T, a *app, caso int64, tipo string) notice {
	t.Helper()
	var n notice
	var secs float64
	err := a.pool.QueryRow(t.Context(), `
		SELECT id, estado, intentos, proveedor_id, error, enviado_at,
		       extract(epoch FROM proximo_intento_at - now())::float8
		  FROM mesa_ayuda_correos WHERE caso_id = $1::bigint AND tipo = $2`, caso, tipo).
		Scan(&n.id, &n.estado, &n.intentos, &n.proveedor, &n.err, &n.enviado, &secs)
	if err != nil {
		t.Fatalf("aviso %s del caso %d: %v", tipo, caso, err)
	}
	n.espera = time.Duration(secs * float64(time.Second))
	return n
}

// registered crea un usuario con esa cédula, ese nombre y ese correo
// registrado, y lo borra al terminar la prueba.
func registered(t *testing.T, a *app, cedula, fullName, correo string) int64 {
	t.Helper()
	var id int64
	if err := a.pool.QueryRow(t.Context(), `
		INSERT INTO users (username, password_hash, full_name, role, must_change_password)
		VALUES ($1, 'x', $2, $3, FALSE) RETURNING id`, cedula, fullName, auth.RoleLider).Scan(&id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = a.pool.Exec(context.Background(), `DELETE FROM mesa_ayuda_casos WHERE cedula = $1`, cedula)
		_, _ = a.pool.Exec(context.Background(), `DELETE FROM users WHERE id = $1::bigint`, id)
	})
	setEmail(t, a, t.Context(), id, correo)
	return id
}

// postCase envía un caso de esa cédula y motivo y devuelve su id.
func postCase(t *testing.T, a *app, cedula, motivo string) int64 {
	t.Helper()
	body := helpDeskCase(cedula)
	body["motivo"] = motivo
	body["detalle"] = "La pantalla muestra un aviso y no deja seguir."
	if code, out, _ := helpDeskPost(t, a, "198.51.100.30", body); code != http.StatusCreated {
		t.Fatalf("el caso debía recibirse: %d %v", code, out)
	}
	var id int64
	if err := a.pool.QueryRow(t.Context(), `SELECT max(id) FROM mesa_ayuda_casos WHERE cedula = $1 AND motivo = $2`,
		cedula, motivo).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// El caso toma el correo registrado del usuario de la cédula, no uno que se
// escriba en el formulario. Sin usuario, o sin correo, el caso llega igual y
// no hay aviso; la respuesta es la misma en los tres casos.
func TestAvisosVanAlCorreoRegistrado(t *testing.T) {
	f := newHelpDeskFixture(t)
	conCorreo, sinCorreo, sinUsuario := f.cedula(), f.cedula(), f.cedula()
	correo := "registrado." + conCorreo + "@correo.com"
	registered(t, f.a, conCorreo, "Ana Registrada Pérez", correo)
	f.user(sinCorreo, "Sin Correo Registrado", "")
	var first map[string]any
	ids := map[string]int64{}
	for _, cedula := range []string{conCorreo, sinCorreo, sinUsuario} {
		code, out, _ := helpDeskPost(t, f.a, "198.51.100.31", helpDeskCase(cedula))
		if code != http.StatusCreated || (first != nil && !reflect.DeepEqual(out, first)) {
			t.Fatalf("la respuesta debía ser la misma con o sin usuario: %d %v", code, out)
		}
		first = out
		var id int64
		if err := f.a.pool.QueryRow(f.ctx, `SELECT id FROM mesa_ayuda_casos WHERE cedula = $1`, cedula).Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids[cedula] = id
	}
	var stored, hash *string
	if err := f.a.pool.QueryRow(f.ctx, `SELECT correo, correo_hash FROM mesa_ayuda_casos WHERE id = $1::bigint`,
		ids[conCorreo]).Scan(&stored, &hash); err != nil {
		t.Fatal(err)
	}
	got, _ := f.a.cipher.DecryptPtr(pii.Email, stored)
	if got == nil || *got != correo || hash == nil || *hash != f.a.cipher.Index(pii.Email, correo) {
		t.Fatalf("el caso debía quedar con el correo registrado: %v %v", got, hash)
	}
	if n := f.notices(ids[conCorreo]); !reflect.DeepEqual(n, []string{"RECIBIDO:PENDIENTE"}) {
		t.Errorf("con correo registrado debía quedar el aviso en cola: %v", n)
	}
	for _, cedula := range []string{sinCorreo, sinUsuario} {
		if f.count(`id = $1::bigint AND correo IS NULL`, ids[cedula]) != 1 || len(f.notices(ids[cedula])) != 0 {
			t.Errorf("la cédula %s no tiene correo registrado: el caso debía quedar sin correo ni avisos", cedula)
		}
	}
}

// Un caso nuevo manda el aviso de recibido; al cerrarlo, el de cierre con la
// nota. La bandeja muestra el correo y cómo va cada aviso.
func TestAvisosAlRecibirYAlCerrar(t *testing.T) {
	tf := newTrayFixture(t)
	_, _, back := tf.user(auth.RoleBack)
	// Sin proveedor la bandeja lo dice.
	if code, out := request(t, tf.h, back, http.MethodGet, "/api/mesa-ayuda/bandeja", nil); code != http.StatusOK || out["correo_activo"] != false {
		t.Fatalf("sin proveedor, correo_activo debía ser false: %d %v", code, out["correo_activo"])
	}
	mb, mailer := useMailbox(t, tf.a, 3)
	cedula := fmt.Sprintf("%d97", tf.f.base)
	correo := "ana." + cedula + "@correo.com"
	registered(t, tf.a, cedula, "Ana Registrada Pérez", correo)
	id := tf.newCase(cedula, "OLVIDE_CONTRASENA")
	numero := helpDeskCaseNumber(id)

	recibido := readNotice(t, tf.a, id, mailTipoRecibido)
	if recibido.estado != mailPendiente || recibido.intentos != 0 {
		t.Fatalf("el aviso de recibido debía quedar en cola: %+v", recibido)
	}
	mailer.drain(t.Context())
	sent := mb.to(recibido.id)
	if len(sent) != 1 {
		t.Fatalf("el aviso de recibido debía enviarse una vez: %d", len(sent))
	}
	got := sent[0]
	to, _ := got["to"].([]any)
	// Saluda con el nombre registrado, no con el que se escribió en el formulario.
	if len(to) != 1 || to[0] != correo || got["from"] != mailDefaultFrom ||
		got["subject"] != "Recibimos tu solicitud · Caso "+numero ||
		!strings.Contains(fmt.Sprint(got["text"]), "Hola, Ana Registrada Pérez:") ||
		!strings.Contains(fmt.Sprint(got["text"]), "celular terminado en 567") ||
		mb.auth[fmt.Sprintf("mesa-ayuda-aviso-%d", recibido.id)] != "Bearer re_prueba" {
		t.Fatalf("aviso de recibido mal armado: %v", got)
	}
	recibido = readNotice(t, tf.a, id, mailTipoRecibido)
	if recibido.estado != mailEnviado || recibido.intentos != 1 || recibido.proveedor == nil ||
		recibido.enviado == nil || recibido.err != nil {
		t.Fatalf("el aviso debía quedar enviado: %+v", recibido)
	}

	// La bandeja muestra el correo, el celular y el aviso enviado.
	code, out := request(t, tf.h, back, http.MethodGet, "/api/mesa-ayuda/bandeja", nil)
	if code != http.StatusOK || out["correo_activo"] != true {
		t.Fatalf("con proveedor, correo_activo debía ser true: %d %v", code, out["correo_activo"])
	}
	caso := tf.tray(back, "abiertos", id)
	avisos, _ := caso["avisos"].([]any)
	if caso["correo"] != correo || caso["telefono"] != "3001234567" || len(avisos) != 1 {
		t.Fatalf("la bandeja debía mostrar el correo y el aviso: %v", caso)
	}
	if a := avisos[0].(map[string]any); a["tipo"] != mailTipoRecibido || a["estado"] != mailEnviado || a["enviado_at"] == nil {
		t.Fatalf("aviso en la bandeja: %v", a)
	}

	// Al cerrar sale el aviso de cierre, con la nota de quien atendió.
	nota := "Te restablecimos la contraseña y te la dimos por llamada."
	code, out = tf.action(back, id, "cerrar", map[string]string{"resultado": "RESUELTO", "nota": nota})
	if code != http.StatusOK {
		t.Fatalf("cerrar: %d %v", code, out)
	}
	if avisos, _ := casoDe(out)["avisos"].([]any); len(avisos) != 2 || avisos[1].(map[string]any)["estado"] != mailPendiente {
		t.Fatalf("al cerrar debía quedar en cola el aviso de cierre: %v", casoDe(out)["avisos"])
	}
	mailer.drain(t.Context())
	cerrado := readNotice(t, tf.a, id, mailTipoCerrado)
	sent = mb.to(cerrado.id)
	if cerrado.estado != mailEnviado || len(sent) != 1 || sent[0]["subject"] != "Tu caso "+numero+" quedó resuelto" ||
		!strings.Contains(fmt.Sprint(sent[0]["text"]), nota) || !strings.Contains(fmt.Sprint(sent[0]["html"]), "https://gestion.example.com") {
		t.Fatalf("aviso de cierre: %+v %v", cerrado, sent)
	}
	// Nada más que enviar: otra vuelta no repite avisos.
	mailer.drain(t.Context())
	if len(mb.to(recibido.id)) != 1 || len(mb.to(cerrado.id)) != 1 {
		t.Fatal("una vuelta más no debía repetir avisos")
	}
}

// Si el proveedor falla, el aviso espera y se reintenta; un rechazo
// definitivo o demasiados intentos lo dejan FALLIDO, y uno que pasa 24 horas
// sin salir ya no se envía.
func TestAvisosReintentanFallanYVencen(t *testing.T) {
	f := newHelpDeskFixture(t)
	mb, mailer := useMailbox(t, f.a, 0)

	// El proveedor no está disponible: queda para dentro de un minuto.
	nuevo := func(nombre string) int64 {
		cedula := f.cedula()
		registered(t, f.a, cedula, "Persona De Prueba", nombre+"."+cedula+"@correo.com")
		return postCase(t, f.a, cedula, "OLVIDE_CONTRASENA")
	}
	caso := nuevo("reintento")
	mb.respond(http.StatusServiceUnavailable)
	mailer.drain(t.Context())
	n := readNotice(t, f.a, caso, mailTipoRecibido)
	if n.estado != mailPendiente || n.intentos != 1 || n.err == nil || !strings.Contains(*n.err, "503") ||
		n.espera < 50*time.Second || n.espera > 70*time.Second {
		t.Fatalf("el aviso debía esperar un minuto para reintentar: %+v", n)
	}
	mb.respond(http.StatusOK)
	mailer.drain(t.Context())
	if len(mb.to(n.id)) != 1 {
		t.Fatal("antes del minuto no debía reintentarse")
	}
	if _, err := f.a.pool.Exec(t.Context(), `UPDATE mesa_ayuda_correos SET proximo_intento_at = now() WHERE id = $1::bigint`, n.id); err != nil {
		t.Fatal(err)
	}
	mailer.drain(t.Context())
	if n = readNotice(t, f.a, caso, mailTipoRecibido); n.estado != mailEnviado || n.intentos != 2 || n.err != nil || len(mb.to(n.id)) != 2 {
		t.Fatalf("el reintento debía enviarlo: %+v", n)
	}

	// Un rechazo de validación no se reintenta.
	caso = nuevo("rechazo")
	mb.respond(http.StatusUnprocessableEntity)
	mailer.drain(t.Context())
	if n = readNotice(t, f.a, caso, mailTipoRecibido); n.estado != mailFallido || n.intentos != 1 ||
		n.err == nil || !strings.Contains(*n.err, "respuesta de prueba 422") {
		t.Fatalf("un rechazo definitivo debía dejarlo FALLIDO: %+v", n)
	}

	// Después del último intento queda FALLIDO.
	caso = nuevo("intentos")
	n = readNotice(t, f.a, caso, mailTipoRecibido)
	if _, err := f.a.pool.Exec(t.Context(), `UPDATE mesa_ayuda_correos SET intentos = $2 WHERE id = $1::bigint`,
		n.id, len(mailBackoff)); err != nil {
		t.Fatal(err)
	}
	mb.respond(http.StatusInternalServerError)
	mailer.drain(t.Context())
	if n = readNotice(t, f.a, caso, mailTipoRecibido); n.estado != mailFallido || n.intentos != len(mailBackoff)+1 {
		t.Fatalf("agotados los intentos debía quedar FALLIDO: %+v", n)
	}

	// Un aviso que pasó 24 horas en cola ya no se envía.
	mb.respond(http.StatusOK)
	caso = nuevo("vencido")
	n = readNotice(t, f.a, caso, mailTipoRecibido)
	if _, err := f.a.pool.Exec(t.Context(), `UPDATE mesa_ayuda_correos SET created_at = now() - interval '25 hours' WHERE id = $1::bigint`, n.id); err != nil {
		t.Fatal(err)
	}
	mailer.drain(t.Context())
	if n = readNotice(t, f.a, caso, mailTipoRecibido); n.estado != mailOmitido || n.intentos != 0 ||
		n.err == nil || *n.err != "Venció sin enviarse." || len(mb.to(n.id)) != 0 {
		t.Fatalf("el aviso vencido debía omitirse sin enviarse: %+v", n)
	}
}

// Hay tope de avisos de recibido por dirección en 24 horas: una persona puede
// abrir un caso por motivo, y alguien que use su cédula no le llena la
// bandeja. Pasado el tope el caso se recibe igual, sin aviso, y al cerrarlo
// tampoco se avisa.
func TestAvisosTopePorDireccion(t *testing.T) {
	tf := newTrayFixture(t)
	_, _, back := tf.user(auth.RoleBack)
	mb, mailer := useMailbox(t, tf.a, 2)
	cedula := fmt.Sprintf("%d81", tf.f.base)
	registered(t, tf.a, cedula, "Persona Con Tope", "tope."+cedula+"@correo.com")
	var casos []int64
	for _, motivo := range []string{"OLVIDE_CONTRASENA", "USUARIO_BLOQUEADO", "ERROR_APLICACION"} {
		casos = append(casos, postCase(t, tf.a, cedula, motivo))
	}
	for i, want := range []string{mailPendiente, mailPendiente, mailOmitido} {
		if n := readNotice(t, tf.a, casos[i], mailTipoRecibido); n.estado != want {
			t.Errorf("caso %d: el aviso debía quedar %s: %+v", i+1, want, n)
		}
	}
	if n := readNotice(t, tf.a, casos[2], mailTipoRecibido); n.err == nil || !strings.Contains(*n.err, "Tope de avisos") {
		t.Errorf("el aviso omitido debía decir por qué: %+v", n)
	}
	// Otra persona no se ve afectada.
	otra := fmt.Sprintf("%d82", tf.f.base)
	registered(t, tf.a, otra, "Otra Persona", "otra."+otra+"@correo.com")
	if n := readNotice(t, tf.a, postCase(t, tf.a, otra, "OLVIDE_CONTRASENA"), mailTipoRecibido); n.estado != mailPendiente {
		t.Errorf("otra dirección debía recibir su aviso: %+v", n)
	}
	// Al cerrar el caso que no recibió aviso, tampoco sale el de cierre.
	code, out := tf.action(back, casos[2], "cerrar", map[string]string{"resultado": "DESCARTADO", "nota": "Solicitud repetida"})
	if code != http.StatusOK {
		t.Fatalf("cerrar: %d %v", code, out)
	}
	cerrado := readNotice(t, tf.a, casos[2], mailTipoCerrado)
	if cerrado.estado != mailOmitido || cerrado.err == nil || *cerrado.err != "Tampoco se envió el aviso de recibido." {
		t.Fatalf("el aviso de cierre debía omitirse: %+v", cerrado)
	}
	mailer.drain(t.Context())
	if len(mb.to(cerrado.id)) != 0 {
		t.Fatal("no debía enviarse el aviso de cierre omitido")
	}
}

// Los casos de antes de los avisos no tienen correo y su celular quedó sin
// cifrar: se ven y se cierran igual, sin aviso.
func TestBandejaCasosSinCorreo(t *testing.T) {
	tf := newTrayFixture(t)
	_, _, back := tf.user(auth.RoleBack)
	useMailbox(t, tf.a, 3)
	cedula := fmt.Sprintf("%d96", tf.f.base)
	tf.cedulas = append(tf.cedulas, cedula)
	var id int64
	if err := tf.a.pool.QueryRow(t.Context(), `
		INSERT INTO mesa_ayuda_casos (motivo, cedula, nombre, telefono_contacto)
		VALUES ('OLVIDE_CONTRASENA', $1, 'Caso Antiguo', '3105550000') RETURNING id`, cedula).Scan(&id); err != nil {
		t.Fatal(err)
	}
	caso := tf.tray(back, "abiertos", id)
	if caso == nil || caso["correo"] != nil || caso["telefono"] != "3105550000" {
		t.Fatalf("el caso antiguo debía verse con su celular y sin correo: %v", caso)
	}
	if avisos, _ := caso["avisos"].([]any); len(avisos) != 0 {
		t.Fatalf("el caso antiguo no tiene avisos: %v", avisos)
	}
	code, out := tf.action(back, id, "cerrar", map[string]string{"resultado": "RESUELTO", "nota": "Se atendió por llamada"})
	if avisos, _ := casoDe(out)["avisos"].([]any); code != http.StatusOK || len(avisos) != 0 {
		t.Fatalf("cerrar un caso sin correo no debía encolar avisos: %d %v", code, out)
	}
}
