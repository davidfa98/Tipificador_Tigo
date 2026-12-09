package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/ratelimit"
)

// Pruebas de las barreras del ingreso contra bots: límite de intentos por
// dirección IP, bloqueo temporal tras varios fallos y verificación anti-bot.

type loginFixture struct {
	t        *testing.T
	a        *app
	cedula   string
	password string
}

func newLoginFixture(t *testing.T) *loginFixture {
	t.Helper()
	a, ctx := testApp(t)
	f := newUserFixture(t, a, ctx)
	const password = "Clave2026segura"
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	_, cedula := f.add("Asesora De Ingreso", auth.RoleAsesorCall, nil, true, string(hash))
	// La comparación de relleno usa el costo real de bcrypt; para la prueba basta el mínimo.
	old := dummyHash
	dummyHash = hash
	t.Cleanup(func() { dummyHash = old })
	return &loginFixture{t: t, a: a, cedula: cedula, password: password}
}

// login intenta ingresar desde la dirección ip.
func (f *loginFixture) login(ip, username, password, token string) (int, string, http.Header) {
	f.t.Helper()
	body := map[string]string{"username": username, "password": password}
	if token != "" {
		body["turnstile_token"] = token
	}
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(body); err != nil {
		f.t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", &buf)
	req.RemoteAddr = ip + ":40000"
	rec := httptest.NewRecorder()
	f.a.handleLogin(rec, req)
	out := map[string]any{}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		f.t.Fatalf("respuesta sin JSON: %s", rec.Body.String())
	}
	return rec.Code, errorCode(out), rec.Header()
}

// Una dirección que acumula ingresos fallidos queda bloqueada un rato, aunque
// pruebe con cédulas distintas y aunque después acierte la contraseña. Las
// demás direcciones no se afectan.
func TestBloqueoTemporalPorIngresosFallidos(t *testing.T) {
	f := newLoginFixture(t)
	f.a.failures = ratelimit.New(3, 15*time.Minute)
	const bot, persona = "203.0.113.7", "198.51.100.20"

	// Tres fallos con cédulas distintas: ninguna cuenta llega a bloquearse,
	// pero la dirección sí.
	for _, username := range []string{"777000000011", "777000000012", f.cedula} {
		if code, errCode, _ := f.login(bot, username, "clave-equivocada-2026", ""); code != http.StatusUnauthorized || errCode != "invalid_credentials" {
			t.Fatalf("intento fallido con %s: %d %s", username, code, errCode)
		}
	}
	code, errCode, header := f.login(bot, f.cedula, f.password, "")
	if code != http.StatusTooManyRequests || errCode != "too_many_failures" || header.Get("Retry-After") == "" {
		t.Fatalf("tras los fallos la dirección debía quedar bloqueada, incluso con la clave correcta: %d %s", code, errCode)
	}
	// Otra dirección ingresa con normalidad.
	if code, errCode, _ := f.login(persona, f.cedula, f.password, ""); code != http.StatusOK {
		t.Fatalf("otra dirección debía poder ingresar: %d %s", code, errCode)
	}
}

// Límite de intentos de ingreso por dirección y por minuto.
func TestLimiteDeIntentosDeIngresoPorMinuto(t *testing.T) {
	f := newLoginFixture(t)
	f.a.limiter = ratelimit.New(3, time.Minute)
	const ip = "203.0.113.8"
	for i := range 3 {
		if code, _, _ := f.login(ip, "777000000013", "clave-equivocada-2026", ""); code != http.StatusUnauthorized {
			t.Fatalf("intento %d: %d", i+1, code)
		}
	}
	if code, errCode, _ := f.login(ip, f.cedula, f.password, ""); code != http.StatusTooManyRequests || errCode != "too_many_requests" {
		t.Fatalf("el cuarto intento en un minuto debía rechazarse: %d %s", code, errCode)
	}
	if code, _, _ := f.login("198.51.100.21", f.cedula, f.password, ""); code != http.StatusOK {
		t.Fatalf("el límite es por dirección: otra debía poder ingresar: %d", code)
	}
}

// La cuenta se bloquea tras varios intentos fallidos, venga de donde venga.
func TestBloqueoDeLaCuentaPorIntentosFallidos(t *testing.T) {
	f := newLoginFixture(t)
	f.a.cfg.maxAttempts = 3
	for i := range 2 {
		if code, errCode, _ := f.login("198.51.100.3"+string(rune('0'+i)), f.cedula, "clave-equivocada-2026", ""); code != http.StatusUnauthorized {
			t.Fatalf("intento %d: %d %s", i+1, code, errCode)
		}
	}
	if code, errCode, _ := f.login("198.51.100.40", f.cedula, "clave-equivocada-2026", ""); code != http.StatusLocked || errCode != "account_locked" {
		t.Fatalf("el tercer fallo debía bloquear la cuenta: %d %s", code, errCode)
	}
	if code, errCode, _ := f.login("198.51.100.41", f.cedula, f.password, ""); code != http.StatusLocked || errCode != "account_locked" {
		t.Fatalf("con la cuenta bloqueada no se ingresa ni con la clave correcta: %d %s", code, errCode)
	}
}

// Con la verificación anti-bot activa, el ingreso exige un token válido antes
// de mirar la contraseña. Cloudflare se reemplaza por un servidor de prueba.
func TestVerificacionAntiBotEnElIngreso(t *testing.T) {
	f := newLoginFixture(t)
	const siteKey, secret = "llave-publica-de-prueba", "llave-secreta-de-prueba"
	down := false
	var seenIP string
	cloudflare := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		seenIP = r.PostForm.Get("remoteip")
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.PostForm.Get("secret") != secret:
			_, _ = w.Write([]byte(`{"success":false,"error-codes":["invalid-input-secret"]}`))
		case r.PostForm.Get("response") == "token-valido":
			_, _ = w.Write([]byte(`{"success":true}`))
		default:
			_, _ = w.Write([]byte(`{"success":false,"error-codes":["invalid-input-response"]}`))
		}
	}))
	defer cloudflare.Close()
	ts, err := newTurnstile(siteKey, secret, cloudflare.URL)
	if err != nil {
		t.Fatal(err)
	}
	f.a.turnstile = ts
	const ip = "198.51.100.50"

	// La interfaz recibe la llave pública para mostrar la verificación.
	rec := httptest.NewRecorder()
	f.a.handleAuthConfig(rec, httptest.NewRequest(http.MethodGet, "/api/auth/config", nil))
	var cfg map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &cfg); err != nil || cfg["turnstile_site_key"] != siteKey {
		t.Fatalf("configuración del ingreso: %s %v", rec.Body.String(), err)
	}

	// Sin token o con un token inválido no se ingresa, ni con la clave correcta.
	for _, token := range []string{"", "token-falso"} {
		if code, errCode, _ := f.login(ip, f.cedula, f.password, token); code != http.StatusForbidden || errCode != "bot_check_failed" {
			t.Fatalf("token %q debía rechazarse: %d %s", token, code, errCode)
		}
	}
	// Un bot que no pasa la verificación no llega a probar contraseñas: la
	// cuenta no acumula intentos fallidos.
	var failed int
	if err := f.a.pool.QueryRow(t.Context(), `SELECT failed_attempts FROM users WHERE username = $1`, f.cedula).Scan(&failed); err != nil || failed != 0 {
		t.Fatalf("sin verificación no debía revisarse la contraseña: intentos=%d err=%v", failed, err)
	}
	// Con token válido y clave errada: credenciales incorrectas.
	if code, errCode, _ := f.login(ip, f.cedula, "clave-equivocada-2026", "token-valido"); code != http.StatusUnauthorized || errCode != "invalid_credentials" {
		t.Fatalf("token válido con clave errada: %d %s", code, errCode)
	}
	// Con token válido y clave correcta: ingresa. Cloudflare recibió la
	// dirección del visitante.
	if code, errCode, _ := f.login(ip, f.cedula, f.password, "token-valido"); code != http.StatusOK {
		t.Fatalf("token válido con clave correcta: %d %s", code, errCode)
	}
	if seenIP != ip {
		t.Fatalf("la verificación debía recibir la dirección del visitante: %q", seenIP)
	}
	// Si no se puede consultar a Cloudflare tampoco se deja ingresar.
	down = true
	if code, errCode, _ := f.login(ip, f.cedula, f.password, "token-valido"); code != http.StatusServiceUnavailable || errCode != "bot_check_unavailable" {
		t.Fatalf("sin verificación disponible no se ingresa: %d %s", code, errCode)
	}
	down = false
	// Una llave secreta mal configurada es un problema del servidor, no del visitante.
	bad, err := newTurnstile(siteKey, "otra-llave", cloudflare.URL)
	if err != nil {
		t.Fatal(err)
	}
	f.a.turnstile = bad
	if code, errCode, _ := f.login(ip, f.cedula, f.password, "token-valido"); code != http.StatusServiceUnavailable || errCode != "bot_check_unavailable" {
		t.Fatalf("llave secreta inválida: %d %s", code, errCode)
	}

	// Las dos llaves van juntas; sin ninguna, la verificación queda apagada.
	if _, err := newTurnstile(siteKey, "", ""); err == nil {
		t.Fatal("definir solo la llave pública debía ser un error de configuración")
	}
	off, err := newTurnstile("", "", "")
	if err != nil || off.enabled() {
		t.Fatalf("sin llaves la verificación debía quedar apagada: %v", err)
	}
}
