package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
)

// accountFixture crea usuarios de cualquier rol con una contraseña conocida,
// para las pruebas que ingresan de verdad por /api/auth/login.
type accountFixture struct {
	t        *testing.T
	a        *app
	ctx      context.Context
	f        *userFixture
	h        http.Handler
	password string
	hash     string
}

func newAccountFixture(t *testing.T) *accountFixture {
	t.Helper()
	a, ctx := testApp(t)
	f := newUserFixture(t, a, ctx)
	const password = "Clave2026segura"
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	return &accountFixture{t: t, a: a, ctx: ctx, f: f, h: serve(a), password: password, hash: string(hash)}
}

// user crea un usuario activo con contraseña conocida y devuelve su id, su
// cédula y un token de acceso.
func (m *accountFixture) user(role string) (int64, string, string) {
	m.t.Helper()
	var store *int64
	if auth.RoleNeedsTienda(role) {
		store = anyStore(m.t, m.a, m.ctx)
	}
	id, cedula := m.f.add("Usuario "+m.f.tag+" "+role, role, store, true, m.hash)
	if auth.RoleUsesEntidad(role) {
		tigo, _ := operations(m.t, m.a, m.ctx)
		m.f.setEntidad(id, &tigo)
	}
	return id, cedula, m.f.token(id, role, store)
}

func (m *accountFixture) login(cedula string) (int, map[string]any) {
	m.t.Helper()
	return request(m.t, m.h, "", http.MethodPost, "/api/auth/login",
		map[string]string{"username": cedula, "password": m.password})
}

// noRoute comprueba que una ruta retirada ya no la atiende nadie, ni con el
// token de quien antes podía usarla. Sin ruta, la respuesta es la del servidor
// y no trae JSON (en producción lo pone la ruta comodín de main).
func noRoute(t *testing.T, h http.Handler, tok, path string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader("{}"))
	req.Header.Set(clientHeader, "web")
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("%s debía responder 404: %d %s", path, rec.Code, rec.Body.String())
	}
}
