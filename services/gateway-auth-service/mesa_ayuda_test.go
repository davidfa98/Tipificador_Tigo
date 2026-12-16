package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// Pruebas de la mesa de ayuda que no necesitan base de datos: lo que se
// rechaza antes de guardar nada.

// helpDeskCase es un caso válido; cada prueba cambia lo que necesita.
func helpDeskCase(cedula string) map[string]any {
	return map[string]any{
		"motivo":   "OLVIDE_CONTRASENA",
		"cedula":   cedula,
		"nombre":   "ana maría  pérez",
		"telefono": "300 123 4567",
		"correo":   " Ana.Perez@Correo.com ",
	}
}

// helpDeskPost envía un caso como lo hace la interfaz, desde la dirección ip.
func helpDeskPost(t *testing.T, a *app, ip string, body any) (int, map[string]any, http.Header) {
	t.Helper()
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(body); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/mesa-ayuda/casos", &buf)
	req.RemoteAddr = ip + ":40000"
	req.Header.Set(clientHeader, "web")
	req.Header.Set("User-Agent", "Navegador de prueba")
	rec := httptest.NewRecorder()
	a.handleHelpDeskCase(rec, req)
	out := map[string]any{}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("respuesta sin JSON: %s", rec.Body.String())
	}
	return rec.Code, out, rec.Header()
}

// errorFields devuelve los errores por campo de una respuesta 422.
func errorFields(out map[string]any) map[string]any {
	e, _ := out["error"].(map[string]any)
	fields, _ := e["fields"].(map[string]any)
	return fields
}

// offlineHelpDesk arma el servicio sin base de datos: sirve mientras la
// petición se rechace antes de guardar.
func offlineHelpDesk(t *testing.T) *app {
	t.Helper()
	ts, err := newTurnstile("", "", "")
	if err != nil {
		t.Fatal(err)
	}
	return &app{turnstile: ts, helpdesk: newHelpDesk(1000, 0), cfg: settings{lockDuration: 15 * time.Minute}}
}

func TestMesaDeAyudaMotivos(t *testing.T) {
	a := offlineHelpDesk(t)
	rec := httptest.NewRecorder()
	a.handleHelpDeskReasons(rec, httptest.NewRequest(http.MethodGet, "/api/mesa-ayuda/motivos", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("motivos: %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Motivos    []helpDeskReason `json:"motivos"`
		DetalleMin int              `json:"detalle_min"`
		DetalleMax int              `json:"detalle_max"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.DetalleMin != helpDeskDetailMin || out.DetalleMax != helpDeskDetailMax {
		t.Errorf("límites del detalle: %d a %d", out.DetalleMin, out.DetalleMax)
	}
	// El código debe cumplir la regla de la base (mesa_ayuda_casos_motivo_chk).
	code := regexp.MustCompile(`^[A-Z0-9_]{1,40}$`)
	seen := map[string]bool{}
	for _, m := range out.Motivos {
		if !code.MatchString(m.Code) || seen[m.Code] || strings.TrimSpace(m.Label) == "" {
			t.Errorf("motivo inválido o repetido: %+v", m)
		}
		seen[m.Code] = true
	}
	for _, want := range []string{"OLVIDE_CONTRASENA", "USUARIO_BLOQUEADO", "CODIGO_DOS_PASOS", "ERROR_APLICACION", "OTRO"} {
		if !seen[want] {
			t.Errorf("falta el motivo %s", want)
		}
	}
	// El consejo del bloqueo dice el tiempo real configurado.
	a.cfg.lockDuration = 20 * time.Minute
	for _, m := range a.helpDeskReasons() {
		if m.Code == "USUARIO_BLOQUEADO" && !strings.Contains(m.Ayuda, "20 minutos") {
			t.Errorf("el consejo del bloqueo debía decir 20 minutos: %q", m.Ayuda)
		}
	}
}

// Otro sitio no puede hacer que el navegador de un visitante envíe casos: sin
// la cabecera de la interfaz la petición se rechaza.
func TestMesaDeAyudaSoloAceptaLaInterfaz(t *testing.T) {
	a := offlineHelpDesk(t)
	body, _ := json.Marshal(helpDeskCase("80111222"))
	req := httptest.NewRequest(http.MethodPost, "/api/mesa-ayuda/casos", bytes.NewReader(body))
	req.Header.Set("Content-Type", "text/plain")
	rec := httptest.NewRecorder()
	a.handleHelpDeskCase(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_request") {
		t.Fatalf("sin la cabecera de la interfaz debía rechazarse: %d %s", rec.Code, rec.Body.String())
	}
}

func TestMesaDeAyudaValidaLosCampos(t *testing.T) {
	a := offlineHelpDesk(t)
	const ip = "198.51.100.60"
	long := strings.Repeat("á", helpDeskDetailMax+1)
	cases := []struct {
		name   string
		change map[string]any
		field  string
	}{
		{"motivo fuera de la lista", map[string]any{"motivo": "DAME_ACCESO"}, "motivo"},
		{"motivo vacío", map[string]any{"motivo": ""}, "motivo"},
		{"cédula con letras", map[string]any{"cedula": "admin"}, "cedula"},
		{"cédula corta", map[string]any{"cedula": "1234"}, "cedula"},
		{"cédula con inyección", map[string]any{"cedula": "1' OR '1'='1"}, "cedula"},
		{"nombre corto", map[string]any{"nombre": "Al"}, "nombre"},
		{"nombre con números", map[string]any{"nombre": "Ana 123"}, "nombre"},
		{"nombre con HTML", map[string]any{"nombre": "<script>alert(1)</script>"}, "nombre"},
		{"nombre largo", map[string]any{"nombre": strings.Repeat("Ana ", 21)}, "nombre"},
		{"teléfono de 9 dígitos", map[string]any{"telefono": "300123456"}, "telefono"},
		{"teléfono con letras", map[string]any{"telefono": "30012345ab"}, "telefono"},
		{"teléfono solo con caracteres de control", map[string]any{"telefono": "\x00\x01\x02"}, "telefono"},
		{"correo vacío", map[string]any{"correo": ""}, "correo"},
		{"correo sin arroba", map[string]any{"correo": "ana.perez.correo.com"}, "correo"},
		{"correo sin dominio", map[string]any{"correo": "ana@correo"}, "correo"},
		{"correo con espacios", map[string]any{"correo": "ana perez@correo.com"}, "correo"},
		{"correo con HTML", map[string]any{"correo": "<b>ana</b>@correo.com"}, "correo"},
		{"correo con dos destinatarios", map[string]any{"correo": "ana@correo.com,otro@correo.com"}, "correo"},
		{"correo con cabecera", map[string]any{"correo": "ana@correo.com\r\nBcc: otro@correo.com"}, "correo"},
		{"correo larguísimo", map[string]any{"correo": strings.Repeat("a", 250) + "@correo.com"}, "correo"},
		{"detalle largo", map[string]any{"detalle": long}, "detalle"},
		{"error sin detalle", map[string]any{"motivo": "ERROR_APLICACION"}, "detalle"},
		{"otro con detalle corto", map[string]any{"motivo": "OTRO", "detalle": "ayuda"}, "detalle"},
	}
	for _, tc := range cases {
		body := helpDeskCase("80111222")
		for k, v := range tc.change {
			body[k] = v
		}
		code, out, _ := helpDeskPost(t, a, ip, body)
		fields := errorFields(out)
		if code != http.StatusUnprocessableEntity || len(fields) != 1 || fields[tc.field] == nil {
			t.Errorf("%s: se esperaba 422 solo en %q y llegó %d %v", tc.name, tc.field, code, out)
		}
	}
	// Todos los campos mal: se informan todos a la vez.
	code, out, _ := helpDeskPost(t, a, ip, map[string]any{})
	if fields := errorFields(out); code != http.StatusUnprocessableEntity || len(fields) != 5 {
		t.Errorf("un formulario vacío debía marcar motivo, cédula, nombre, teléfono y correo: %d %v", code, out)
	}
	// Un campo que el formulario no tiene se rechaza.
	body := helpDeskCase("80111222")
	body["estado"] = "RESUELTO"
	if code, out, _ := helpDeskPost(t, a, ip, body); code != http.StatusBadRequest || errorCode(out) != "invalid_json" {
		t.Errorf("un campo desconocido debía rechazarse: %d %v", code, out)
	}
}

// Límite de envíos por dirección: cuenta también los envíos inválidos, y no
// afecta a las demás direcciones.
func TestMesaDeAyudaLimiteDeEnviosPorDireccion(t *testing.T) {
	a := offlineHelpDesk(t)
	a.helpdesk = newHelpDesk(3, 0)
	const bot, persona = "203.0.113.70", "198.51.100.70"
	invalid := map[string]any{"motivo": "NO_EXISTE"}
	for i := range 3 {
		if code, _, _ := helpDeskPost(t, a, bot, invalid); code != http.StatusUnprocessableEntity {
			t.Fatalf("envío %d: %d", i+1, code)
		}
	}
	code, out, header := helpDeskPost(t, a, bot, invalid)
	if code != http.StatusTooManyRequests || errorCode(out) != "too_many_requests" || header.Get("Retry-After") == "" {
		t.Fatalf("el cuarto envío en una hora debía rechazarse con Retry-After: %d %v", code, out)
	}
	if code, _, _ := helpDeskPost(t, a, persona, invalid); code != http.StatusUnprocessableEntity {
		t.Fatalf("el límite es por dirección: otra debía poder enviar: %d", code)
	}
}

// Con la verificación anti-bot activa, sin un token válido no se llega ni a
// validar el formulario.
func TestMesaDeAyudaVerificacionAntiBot(t *testing.T) {
	a := offlineHelpDesk(t)
	down := false
	cloudflare := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "application/json")
		if r.PostForm.Get("response") == "token-valido" {
			_, _ = w.Write([]byte(`{"success":true}`))
			return
		}
		_, _ = w.Write([]byte(`{"success":false,"error-codes":["invalid-input-response"]}`))
	}))
	defer cloudflare.Close()
	ts, err := newTurnstile("llave-publica-de-prueba", "llave-secreta-de-prueba", cloudflare.URL)
	if err != nil {
		t.Fatal(err)
	}
	a.turnstile = ts
	const ip = "198.51.100.80"
	body := helpDeskCase("80111222")
	for _, token := range []string{"", "token-falso"} {
		body["turnstile_token"] = token
		if code, out, _ := helpDeskPost(t, a, ip, body); code != http.StatusForbidden || errorCode(out) != "bot_check_failed" {
			t.Fatalf("token %q debía rechazarse: %d %v", token, code, out)
		}
	}
	// Con un token válido la petición sigue: aquí llega a la validación.
	body["turnstile_token"] = "token-valido"
	body["telefono"] = "123"
	if code, out, _ := helpDeskPost(t, a, ip, body); code != http.StatusUnprocessableEntity {
		t.Fatalf("con token válido debía validarse el formulario: %d %v", code, out)
	}
	down = true
	if code, out, _ := helpDeskPost(t, a, ip, body); code != http.StatusServiceUnavailable || errorCode(out) != "bot_check_unavailable" {
		t.Fatalf("sin verificación disponible no se recibe el caso: %d %v", code, out)
	}
}

func TestCleanHelpDeskText(t *testing.T) {
	cases := map[string]string{
		"":                                "",
		"   \n\t ":                        "",
		"  No   puedo  entrar  ":          "No puedo entrar",
		"Línea 1\r\n  Línea   2\n":        "Línea 1\nLínea 2",
		"byte\x00 nulo y \x1b[31mcontrol": "byte nulo y [31mcontrol",
		"texto \xff\xfe roto":             "texto roto",
		"<b>se guarda como texto</b> ñ ü": "<b>se guarda como texto</b> ñ ü",
		"tab\tentre\tpalabras":            "tab entre palabras",
		"espacio duro y ancho x":          "espacio duro y ancho x",
	}
	for in, want := range cases {
		got := cleanHelpDeskText(in)
		if got != want || !utf8.ValidString(got) {
			t.Errorf("cleanHelpDeskText(%q) = %q, se esperaba %q", in, got, want)
		}
	}
}

func TestCleanHelpDeskMeta(t *testing.T) {
	if got := cleanHelpDeskMeta("  \x00 \n ", 10); got != nil {
		t.Errorf("un dato vacío debía guardarse como NULL: %q", *got)
	}
	got := cleanHelpDeskMeta("Mozilla/5.0\r\n(X11;\x00 Linux)  \xff", 300)
	if got == nil || *got != "Mozilla/5.0 (X11; Linux)" {
		t.Errorf("navegador mal limpiado: %v", got)
	}
	// El recorte cuenta caracteres, no bytes: no parte una letra con tilde.
	got = cleanHelpDeskMeta(strings.Repeat("ñ", 400), helpDeskUserAgentMax)
	if got == nil || utf8.RuneCountInString(*got) != helpDeskUserAgentMax || !utf8.ValidString(*got) {
		t.Errorf("el recorte debía dejar %d caracteres válidos", helpDeskUserAgentMax)
	}
}
