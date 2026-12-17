package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Pruebas de los avisos por correo que no necesitan base de datos: el número
// de caso, las fechas, las plantillas y el envío al proveedor.

func bogota(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("America/Bogota")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func TestNumeroDeCaso(t *testing.T) {
	for id, want := range map[int64]string{1: "MA-000001", 123: "MA-000123", 999999: "MA-999999", 1234567: "MA-1234567"} {
		if got := helpDeskCaseNumber(id); got != want {
			t.Errorf("caso %d: %q, se esperaba %q", id, got, want)
		}
	}
}

func TestFechaDeLosAvisos(t *testing.T) {
	loc := bogota(t)
	cases := map[time.Time]string{
		time.Date(2026, 12, 16, 20, 5, 0, 0, time.UTC): "16 de diciembre de 2026, 3:05 p. m.",
		time.Date(2026, 1, 1, 5, 0, 0, 0, time.UTC):    "1 de enero de 2026, 12:00 a. m.",
		time.Date(2026, 6, 30, 17, 30, 0, 0, time.UTC): "30 de junio de 2026, 12:30 p. m.",
		time.Date(2026, 9, 9, 14, 59, 0, 0, time.UTC):  "9 de septiembre de 2026, 9:59 a. m.",
	}
	for in, want := range cases {
		if got := mailDate(in, loc); got != want {
			t.Errorf("%v: %q, se esperaba %q", in, got, want)
		}
	}
	if got := mailDatePtr(nil, loc); got != "—" {
		t.Errorf("sin fecha: %q", got)
	}
}

func TestErroresDelProveedor(t *testing.T) {
	for status, permanent := range map[int]bool{
		400: true, 401: true, 403: true, 404: true, 422: true,
		408: false, 429: false, 500: false, 502: false, 503: false,
	} {
		if got := (&mailError{status: status}).permanent(); got != permanent {
			t.Errorf("respuesta %d: definitivo=%v, se esperaba %v", status, got, permanent)
		}
	}
}

func testMailCase(t *testing.T, motivo, estado string) mailCase {
	t.Helper()
	recibida := time.Date(2026, 12, 16, 20, 5, 0, 0, time.UTC)
	atendida := recibida.Add(90 * time.Minute)
	nota := "Te restablecimos la contraseña.\nTe la dimos por llamada."
	return mailCase{
		ID: 123, Motivo: motivo, MotivoLabel: "Olvidé mi contraseña", Nombre: "Ana María Pérez",
		Telefono: "3001234567", Estado: estado, Nota: &nota, CreatedAt: recibida, AtendidoAt: &atendida,
	}
}

func testMailConfig(t *testing.T) mailConfig {
	return mailConfig{appURL: "https://gestion.example.com", loc: bogota(t)}
}

func TestAvisoDeRecibido(t *testing.T) {
	c := testMailCase(t, "OLVIDE_CONTRASENA", helpDeskEstadoAbierto)
	m, err := renderHelpDeskMail(mailTipoRecibido, c, testMailConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	if m.Subject != "Recibimos tu solicitud · Caso MA-000123" {
		t.Errorf("asunto: %q", m.Subject)
	}
	for name, body := range map[string]string{"html": m.HTML, "texto": m.Text} {
		for _, want := range []string{
			"Ana María Pérez", "MA-000123", "Olvidé mi contraseña", "16 de diciembre de 2026, 3:05 p. m.",
			"2 horas hábiles", "celular terminado en 567", "Nunca te pediremos tu contraseña", "no lo respondas",
			"Si no hiciste esta solicitud, avísale a tu supervisor",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: falta %q", name, want)
			}
		}
		// Ni el celular completo, ni la nota (aún no hay), ni el botón.
		for _, unwanted := range []string{"3001234567", "Te restablecimos", "Ingresar a la plataforma", "gestion.example.com"} {
			if strings.Contains(body, unwanted) {
				t.Errorf("%s: no debía llevar %q", name, unwanted)
			}
		}
	}
	// Un motivo que no es de acceso no habla de contraseñas ni de llamadas.
	c = testMailCase(t, "ERROR_APLICACION", helpDeskEstadoAbierto)
	m, err = renderHelpDeskMail(mailTipoRecibido, c, testMailConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(m.Text, "terminado en") {
		t.Errorf("un error de la aplicación no debía mencionar la llamada:\n%s", m.Text)
	}
}

func TestAvisoDeCierre(t *testing.T) {
	cfg := testMailConfig(t)
	m, err := renderHelpDeskMail(mailTipoCerrado, testMailCase(t, "OLVIDE_CONTRASENA", helpDeskEstadoResuelto), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if m.Subject != "Tu caso MA-000123 quedó resuelto" {
		t.Errorf("asunto: %q", m.Subject)
	}
	for name, body := range map[string]string{"html": m.HTML, "texto": m.Text} {
		for _, want := range []string{
			"Tu caso quedó resuelto", "Lo que hicimos", "Te restablecimos la contraseña.", "Te la dimos por llamada.",
			"Resuelta", "4:35 p. m.", "contraseña temporal", "https://gestion.example.com", "Nunca te pediremos tu contraseña",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("resuelto, %s: falta %q", name, want)
			}
		}
	}
	if !strings.Contains(m.HTML, `href="https://gestion.example.com"`) {
		t.Errorf("el botón debía llevar a la plataforma")
	}

	m, err = renderHelpDeskMail(mailTipoCerrado, testMailCase(t, "OTRO", helpDeskEstadoDescartado), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if m.Subject != "Tu caso MA-000123 se cerró" || !strings.Contains(m.Text, "Motivo del cierre") ||
		!strings.Contains(m.Text, "sin hacer cambios en tu cuenta") || strings.Contains(m.Text, "contraseña temporal") {
		t.Errorf("descartado: %q\n%s", m.Subject, m.Text)
	}

	// Sin la dirección de la plataforma no hay botón.
	cfg.appURL = ""
	m, err = renderHelpDeskMail(mailTipoCerrado, testMailCase(t, "OLVIDE_CONTRASENA", helpDeskEstadoResuelto), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(m.HTML, "Ingresar a la plataforma") || strings.Contains(m.Text, "Ingresar a la plataforma") {
		t.Error("sin APP_PUBLIC_URL no debía haber botón")
	}

	// Un caso abierto no tiene aviso de cierre.
	if _, err := renderHelpDeskMail(mailTipoCerrado, testMailCase(t, "OTRO", helpDeskEstadoAbierto), cfg); err == nil {
		t.Error("un caso abierto no debía tener aviso de cierre")
	}
}

// La nota la escribe quien atiende y el nombre lo escribe la persona: en el
// HTML van escapados, nunca como etiquetas.
func TestAvisoEscapaLoQueEscribenLasPersonas(t *testing.T) {
	c := testMailCase(t, "OTRO", helpDeskEstadoResuelto)
	nota := `<img src=x onerror="alert(1)"> <a href="https://otro.example">clic</a>`
	c.Nota = &nota
	c.Nombre = `Ana <script>alert(1)</script>`
	m, err := renderHelpDeskMail(mailTipoCerrado, c, testMailConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, unwanted := range []string{"<img", "<script", `<a href="https://otro.example"`, "ZgotmplZ"} {
		if strings.Contains(m.HTML, unwanted) {
			t.Errorf("el HTML no debía llevar %q", unwanted)
		}
	}
	if !strings.Contains(m.HTML, "&lt;img") || !strings.Contains(m.HTML, "background-color:#00F52D") {
		t.Errorf("la nota debía ir escapada y el color de acento intacto")
	}
	if !strings.Contains(m.Text, nota) {
		t.Errorf("el texto simple debía llevar la nota tal cual")
	}
}

// Los filtros de correo no deseado leen el color del texto y el del fondo de
// cada bloque. Solo entienden el fondo escrito como background-color (o
// bgcolor): con la forma corta "background" no lo ven, toman el texto blanco
// del encabezado y del botón por texto oculto y le suben el puntaje de spam.
func TestPlantillaDeclaraLosFondosComoLosLeenLosFiltros(t *testing.T) {
	c := testMailCase(t, "OLVIDE_CONTRASENA", helpDeskEstadoResuelto)
	cierre, err := renderHelpDeskMail(mailTipoCerrado, c, testMailConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	enlace, err := renderResetMail("Ana Pérez", "https://gestion.example.com/restablecer#token=abc123", 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []mailMessage{cierre, enlace} {
		if strings.Contains(m.HTML, "background:") {
			t.Errorf("%q: algún fondo quedó con la forma corta background", m.Subject)
		}
		for _, want := range []string{
			`<td bgcolor="#0119B9" style="background-color:#0119B9;`, // encabezado, texto blanco
			`background-color:#0119B9;color:#ffffff;`,                // botón, texto blanco
		} {
			if !strings.Contains(m.HTML, want) {
				t.Errorf("%q: falta el fondo declarado %q", m.Subject, want)
			}
		}
	}
}

// fakeResend responde como la API de Resend y guarda lo que recibió.
type fakeResend struct {
	status  int
	reply   string
	gotReq  *http.Request
	gotBody map[string]any
}

func (f *fakeResend) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	f.gotReq = r
	f.gotBody = map[string]any{}
	_ = json.Unmarshal(raw, &f.gotBody)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(f.status)
	_, _ = io.WriteString(w, f.reply)
}

func TestEnvioPorResend(t *testing.T) {
	fake := &fakeResend{status: http.StatusOK, reply: `{"id":"49a3999c-0ce1-4ea6-ab68-afcd6dc2e794"}`}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	s := &resendSender{url: srv.URL + "/emails", key: "re_prueba", from: mailDefaultFrom, client: srv.Client()}
	msg := mailMessage{To: "ana.perez@correo.com", Subject: "Asunto", HTML: "<p>Hola</p>", Text: "Hola", IdempotencyKey: "mesa-ayuda-aviso-7"}

	id, err := s.Send(context.Background(), msg)
	if err != nil || id != "49a3999c-0ce1-4ea6-ab68-afcd6dc2e794" {
		t.Fatalf("envío: %q %v", id, err)
	}
	r := fake.gotReq
	if r.Method != http.MethodPost || r.URL.Path != "/emails" || r.Header.Get("Authorization") != "Bearer re_prueba" ||
		r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Idempotency-Key") != "mesa-ayuda-aviso-7" {
		t.Errorf("petición: %s %s %v", r.Method, r.URL.Path, r.Header)
	}
	b := fake.gotBody
	to, _ := b["to"].([]any)
	if b["from"] != mailDefaultFrom || len(to) != 1 || to[0] != "ana.perez@correo.com" || b["subject"] != "Asunto" ||
		b["html"] != "<p>Hola</p>" || b["text"] != "Hola" || b["tags"] == nil {
		t.Errorf("cuerpo: %v", b)
	}

	// Un rechazo de validación es definitivo; un error del proveedor, no.
	fake.status, fake.reply = http.StatusUnprocessableEntity, `{"statusCode":422,"name":"validation_error","message":"Invalid to field"}`
	_, err = s.Send(context.Background(), msg)
	var me *mailError
	if !errors.As(err, &me) || me.status != 422 || !me.permanent() || !strings.Contains(err.Error(), "Invalid to field") {
		t.Errorf("422: %v", err)
	}
	fake.status, fake.reply = http.StatusInternalServerError, `no es JSON`
	_, err = s.Send(context.Background(), msg)
	if !errors.As(err, &me) || me.status != 500 || me.permanent() || !strings.Contains(err.Error(), "Internal Server Error") {
		t.Errorf("500: %v", err)
	}
}

// Sin RESEND_API_KEY el envío está apagado y no falla nada.
func TestAvisosApagadosSinLlave(t *testing.T) {
	m := newHelpDeskMailer(nil, nil, mailConfig{}, nil)
	if m.enabled() {
		t.Fatal("sin llave no debía enviar")
	}
	m.notify()
	m.run(context.Background()) // vuelve de una vez
	var nilMailer *helpDeskMailer
	if nilMailer.enabled() {
		t.Fatal("sin servicio de avisos no debía enviar")
	}
	nilMailer.notify()
}

// La nota de cierre llega por correo: la bandeja no deja escribir en ella una
// contraseña temporal.
func TestLaNotaNoLlevaContrasenas(t *testing.T) {
	for range 200 {
		p, err := tempPassword()
		if err != nil {
			t.Fatal(err)
		}
		for _, nota := range []string{p, "Clave: " + p, "Se entregó la clave " + p + " por llamada."} {
			if !tempPasswordRe.MatchString(nota) {
				t.Fatalf("no reconoció la contraseña temporal en %q", nota)
			}
		}
	}
	for _, nota := range []string{
		"Contraseña restablecida y entregada a la persona por llamada.",
		"Verificación en dos pasos reiniciada: se configura de nuevo al ingresar.",
		"Se validó con el jefe Juan Pérez, cédula 1023456789, celular 3001234567.",
		"No se pudo confirmar que fuera la persona.",
		"Caso MA-000123 duplicado del MA-000122.",
	} {
		if tempPasswordRe.MatchString(nota) {
			t.Errorf("una nota normal se tomó por contraseña: %q", nota)
		}
	}
}
