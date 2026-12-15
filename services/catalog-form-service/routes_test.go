package main

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
)

const testSecret = "0123456789abcdef0123456789abcdef"

// newTestApp arma el servicio sin base de datos. Las pruebas solo envían
// solicitudes que el servicio responde antes de consultar la base.
func newTestApp(t *testing.T) (http.Handler, func(role string) string) {
	t.Helper()
	guard, err := auth.NewGuard(testSecret)
	if err != nil {
		t.Fatal(err)
	}
	a := &app{cache: httpx.NewTTLCache[httpx.Encoded](time.Minute)}
	active, err := encodeCatalogs([]item{{ID: 1, CatalogType: "REGIONAL", Code: "SUR", Label: "Sur", IsActive: true}})
	if err != nil {
		t.Fatal(err)
	}
	a.cache.Set("active", active)
	token := func(role string) string {
		tok, _, err := auth.Sign(guard.Secret(), auth.Claims{UserID: 1, Username: "1000000001", Role: role, SessionID: "s"}, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	return a.routes(guard), token
}

func call(h http.Handler, method, path, body, token string) int {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code
}

// Solo el Líder y el Administrador administran catálogos. Cualquier
// otro rol recibe 403 aunque llame a la API directamente.
func TestAdministrarCatalogosSoloLiderYAdministrador(t *testing.T) {
	h, token := newTestApp(t)
	permitidos := []string{auth.RoleLider, auth.RoleAdministrador}

	// Cada solicitud es inválida a propósito: quien pasa el control de rol
	// recibe 400 y quien no lo pasa recibe 403, sin tocar la base de datos.
	rutas := []struct{ nombre, method, path, body string }{
		{"listar valores", http.MethodGet, "/api/catalogs/items?type=NO_EXISTE", ""},
		{"crear valor", http.MethodPost, "/api/catalogs/items", `{"catalog_type":"NO_EXISTE","label":"Prueba"}`},
		{"editar valor", http.MethodPatch, "/api/catalogs/items/0", `{"is_active":false}`},
	}
	for _, role := range auth.AllRoles {
		want := http.StatusForbidden
		if slices.Contains(permitidos, role) {
			want = http.StatusBadRequest
		}
		for _, rt := range rutas {
			if got := call(h, rt.method, rt.path, rt.body, token(role)); got != want {
				t.Errorf("%s como %s: respondió %d, se esperaba %d", rt.nombre, role, got, want)
			}
		}
	}
}

// Restringir la administración no afecta la lectura: el formulario, la
// gestión y los filtros siguen cargando los catálogos activos con cualquier rol.
func TestLeerCatalogosActivosSigueAbiertoATodos(t *testing.T) {
	h, token := newTestApp(t)
	for _, role := range auth.AllRoles {
		if got := call(h, http.MethodGet, "/api/catalogs", "", token(role)); got != http.StatusOK {
			t.Errorf("leer catálogos como %s: respondió %d, se esperaba 200", role, got)
		}
	}
}

func TestAdministrarCatalogosExigeSesion(t *testing.T) {
	h, _ := newTestApp(t)
	if got := call(h, http.MethodPost, "/api/catalogs/items", `{}`, "token-invalido"); got != http.StatusUnauthorized {
		t.Errorf("sin sesión válida respondió %d, se esperaba 401", got)
	}
}
