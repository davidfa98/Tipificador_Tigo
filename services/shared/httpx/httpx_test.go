package httpx

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// La IP del cliente no puede salir de un dato que el propio cliente escribe:
// de ella dependen los límites contra bots.
func TestClientIP(t *testing.T) {
	defer func(h string) { clientIPHeader = h }(clientIPHeader)

	req := func(remote, xff, edge string) string {
		r := httptest.NewRequest("POST", "/api/auth/login", nil)
		r.RemoteAddr = remote
		if xff != "" {
			r.Header.Set("X-Forwarded-For", xff)
		}
		if edge != "" {
			r.Header.Set("do-connecting-ip", edge)
		}
		return ClientIP(r)
	}

	clientIPHeader = ""
	if got := req("10.0.0.5:4000", "", ""); got != "10.0.0.5" {
		t.Errorf("sin proxy debía usar la conexión: %q", got)
	}
	// El cliente antepone una IP falsa; el proxy agrega la real al final.
	if got := req("10.0.0.5:4000", "1.2.3.4, 190.25.10.7", ""); got != "190.25.10.7" {
		t.Errorf("debía usar la IP que agregó el proxy, no la que envió el cliente: %q", got)
	}
	// Sin configurar la cabecera del borde, no se confía en ella.
	if got := req("10.0.0.5:4000", "190.25.10.7", "8.8.8.8"); got != "190.25.10.7" {
		t.Errorf("no debía confiar en una cabecera no configurada: %q", got)
	}

	clientIPHeader = "do-connecting-ip"
	if got := req("10.0.0.5:4000", "1.2.3.4, 172.16.0.1", "190.25.10.7"); got != "190.25.10.7" {
		t.Errorf("debía usar la cabecera del borde de la plataforma: %q", got)
	}
	if got := req("10.0.0.5:4000", "190.25.10.9", ""); got != "190.25.10.9" {
		t.Errorf("sin la cabecera del borde debía usar X-Forwarded-For: %q", got)
	}
}

// La comprobación de vida responde sin llegar al servicio ni a la base de
// datos: una caída de la base no debe provocar reinicios en cadena.
func TestLivenessDoesNotReachTheService(t *testing.T) {
	reached := 0
	h := Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached++
		w.WriteHeader(http.StatusTeapot)
	}))

	for _, method := range []string{http.MethodGet, http.MethodHead} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(method, LivenessPath, nil))
		if rec.Code != http.StatusOK {
			t.Errorf("%s %s respondió %d", method, LivenessPath, rec.Code)
		}
	}
	if reached != 0 {
		t.Errorf("la comprobación de vida llegó al servicio %d veces", reached)
	}

	// Cualquier otra ruta, y cualquier otro método, sigue su camino normal.
	for _, req := range []*http.Request{
		httptest.NewRequest(http.MethodGet, "/healthz", nil),
		httptest.NewRequest(http.MethodPost, LivenessPath, nil),
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusTeapot {
			t.Errorf("%s %s no llegó al servicio: %d", req.Method, req.URL.Path, rec.Code)
		}
	}
	if reached != 2 {
		t.Errorf("se esperaban 2 peticiones en el servicio, llegaron %d", reached)
	}
}
