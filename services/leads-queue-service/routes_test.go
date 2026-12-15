package main

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/ratelimit"
)

// Pruebas por rol de las rutas del servicio. No usan base de datos: cada
// solicitud es inválida a propósito, así que quien pasa el control de permisos
// recibe un error de validación y quien no lo pasa recibe 403.

const routesSecret = "0123456789abcdef0123456789abcdef"

func routesApp(t *testing.T, matrix auth.Matrix) (http.Handler, func(role string) string) {
	t.Helper()
	guard, err := auth.NewGuard(routesSecret)
	if err != nil {
		t.Fatal(err)
	}
	if matrix != nil {
		guard.WithPermissions(auth.StaticPermissions(matrix))
	}
	a := &app{formLimiter: ratelimit.New(1000, time.Minute), lookupLimiter: ratelimit.New(1000, time.Minute)}
	token := func(role string) string {
		tok, _, err := auth.Sign(guard.Secret(), auth.Claims{UserID: 1, Username: "1000000001", Role: role, SessionID: "s"}, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	return a.routes(guard), token
}

func probe(h http.Handler, method, path, body, token string) int {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code
}

// Acciones de gestión: las que toman, actualizan, cierran, devuelven, retoman
// o reabren una solicitud.
var gestionRoutes = []struct{ nombre, method, path string }{
	{"toma manual", http.MethodPost, "/api/queue/x/take"},
	{"retomar", http.MethodPost, "/api/gestion/x/retomar"},
	{"mantener la gestión", http.MethodPost, "/api/gestion/x/heartbeat"},
	{"guardar avances", http.MethodPatch, "/api/gestion/x"},
	{"cerrar", http.MethodPost, "/api/gestion/x/close"},
	{"devolver", http.MethodPost, "/api/gestion/x/devolver"},
	{"reabrir", http.MethodPost, "/api/gestion/x/reopen"},
}

var formularioRoutes = []struct{ nombre, method, path, body string }{
	{"registrar", http.MethodPost, "/api/solicitudes", "{"},
	{"consultar duplicado", http.MethodGet, "/api/solicitudes/abierta", ""},
}

// Con la matriz inicial: gestiona el Asesor Call (y el Administrador) y
// registra el Asesor Tienda (y el Administrador).
func TestRutasPorRolConLaMatrizInicial(t *testing.T) {
	h, token := routesApp(t, nil)
	gestionan := []string{auth.RoleAsesorCall, auth.RoleAdministrador}
	registran := []string{auth.RoleAsesorTienda, auth.RoleAdministrador}
	for _, role := range auth.AllRoles {
		for _, rt := range gestionRoutes {
			want := http.StatusForbidden
			if slices.Contains(gestionan, role) {
				want = http.StatusBadRequest
			}
			if got := probe(h, rt.method, rt.path, "{}", token(role)); got != want {
				t.Errorf("%s como %s: respondió %d, se esperaba %d", rt.nombre, role, got, want)
			}
		}
		for _, rt := range formularioRoutes {
			got := probe(h, rt.method, rt.path, rt.body, token(role))
			if allowed := slices.Contains(registran, role); allowed == (got == http.StatusForbidden) {
				t.Errorf("%s como %s: respondió %d (¿permitido? %v)", rt.nombre, role, got, allowed)
			}
		}
	}
	if got := probe(h, http.MethodPost, "/api/queue/x/take", "{}", "token-invalido"); got != http.StatusUnauthorized {
		t.Errorf("sin sesión válida respondió %d, se esperaba 401", got)
	}
}

// BLOQUEO DURO: aunque la matriz les concediera todo, el Asesor Tienda y el
// Supervisor Tienda nunca ejecutan acciones de gestión, y el Back de Accesos
// (que solo administra usuarios) no entra ni a Gestión ni al Formulario. Los
// demás roles sí pueden recibir esos módulos desde "Roles y permisos".
func TestBloqueoDuroDeGestionParaRolesDeTienda(t *testing.T) {
	todo := auth.Matrix{}
	for _, role := range auth.AllRoles {
		todo[role] = map[string]bool{}
		for _, module := range auth.AllModules {
			todo[role][module] = true
		}
	}
	h, token := routesApp(t, todo)
	sinGestion := []string{auth.RoleAsesorTienda, auth.RoleSupervisorTienda, auth.RoleBack}
	for _, role := range auth.AllRoles {
		want := http.StatusBadRequest
		if slices.Contains(sinGestion, role) {
			want = http.StatusForbidden
		}
		for _, rt := range gestionRoutes {
			if got := probe(h, rt.method, rt.path, "{}", token(role)); got != want {
				t.Errorf("%s como %s con todos los permisos: respondió %d, se esperaba %d", rt.nombre, role, got, want)
			}
		}
		// El formulario, en cambio, sí queda abierto a quien lo tenga en la
		// matriz, menos al Back de Accesos.
		got := probe(h, http.MethodPost, "/api/solicitudes", "{", token(role))
		if cerrado := role == auth.RoleBack; cerrado != (got == http.StatusForbidden) {
			t.Errorf("registrar como %s con el módulo activo: respondió %d (¿cerrado? %v)", role, got, cerrado)
		}
	}
}

// Quitarle un módulo a un rol lo deja fuera de las rutas de ese módulo.
func TestQuitarUnModuloCierraSusRutas(t *testing.T) {
	sinGestion := auth.DefaultMatrix()
	sinGestion[auth.RoleAsesorCall][auth.ModuleGestion] = false
	sinGestion[auth.RoleAsesorTienda][auth.ModuleFormulario] = false
	h, token := routesApp(t, sinGestion)
	for _, rt := range gestionRoutes {
		if got := probe(h, rt.method, rt.path, "{}", token(auth.RoleAsesorCall)); got != http.StatusForbidden {
			t.Errorf("%s como Asesor Call sin el módulo: respondió %d, se esperaba 403", rt.nombre, got)
		}
		// El Administrador siempre conserva el acceso.
		if got := probe(h, rt.method, rt.path, "{}", token(auth.RoleAdministrador)); got != http.StatusBadRequest {
			t.Errorf("%s como Administrador: respondió %d, se esperaba 400", rt.nombre, got)
		}
	}
	if got := probe(h, http.MethodPost, "/api/solicitudes", "{", token(auth.RoleAsesorTienda)); got != http.StatusForbidden {
		t.Errorf("registrar como Asesor Tienda sin el módulo: respondió %d, se esperaba 403", got)
	}
}
