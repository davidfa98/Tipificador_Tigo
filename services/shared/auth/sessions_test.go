package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type fakeSessions struct {
	alive bool
	err   error
	calls int
}

func (f *fakeSessions) Alive(context.Context, *Claims) (bool, error) {
	f.calls++
	return f.alive, f.err
}

// Un token bien firmado y vigente no basta: su sesión debe seguir viva. Así,
// cerrar sesión, desactivar al usuario o restablecer su contraseña dejan el
// token sin efecto aunque todavía no haya vencido.
func TestElTokenSoloValeConLaSesionViva(t *testing.T) {
	g, err := NewGuard("0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	tok, _, err := Sign(g.Secret(), Claims{UserID: 7, Role: RoleAsesorCall, SessionID: "s"}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	reached := 0
	h := g.RequireAuth(func(w http.ResponseWriter, r *http.Request) {
		reached++
		w.WriteHeader(http.StatusNoContent)
	})
	call := func() int {
		req := httptest.NewRequest(http.MethodGet, "/api/x", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}

	// Sin comprobación de sesión (pruebas, o un servicio sin base) rige el token.
	if code := call(); code != http.StatusNoContent {
		t.Fatalf("sin fuente de sesiones: %d", code)
	}
	src := &fakeSessions{alive: true}
	g.WithSessions(src)
	if code := call(); code != http.StatusNoContent || src.calls != 1 {
		t.Fatalf("con la sesión viva: %d (consultas: %d)", code, src.calls)
	}
	src.alive = false
	if code := call(); code != http.StatusUnauthorized {
		t.Fatalf("con la sesión revocada debía responder 401: %d", code)
	}
	// Si no se puede comprobar, no se deja pasar.
	src.alive, src.err = true, errors.New("base caída")
	if code := call(); code != http.StatusServiceUnavailable {
		t.Fatalf("sin poder comprobar la sesión debía responder 503: %d", code)
	}
	if reached != 2 {
		t.Fatalf("el servicio atendió %d peticiones; debían ser 2", reached)
	}
}

func TestIsUUID(t *testing.T) {
	for v, want := range map[string]bool{
		"3f2b8c1e-9a4d-4e6f-8b7a-0c1d2e3f4a5b": true,
		"3F2B8C1E-9A4D-4E6F-8B7A-0C1D2E3F4A5B": true,
		"":                                     false,
		"s":                                    false,
		"3f2b8c1e-9a4d-4e6f-8b7a-0c1d2e3f4a5":  false,
		"3f2b8c1e-9a4d-4e6f-8b7a-0c1d2e3f4a5g": false,
		"3f2b8c1e09a4d-4e6f-8b7a-0c1d2e3f4a5b": false,
		"'; DROP TABLE user_sessions; --     ": false,
	} {
		if got := isUUID(v); got != want {
			t.Errorf("isUUID(%q) = %v", v, got)
		}
	}
}
