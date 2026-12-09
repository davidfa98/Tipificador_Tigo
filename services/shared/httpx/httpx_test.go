package httpx

import (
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
