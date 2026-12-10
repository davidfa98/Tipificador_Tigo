package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"
)

func TestCreationMatrix(t *testing.T) {
	allowed := map[string][]string{
		RoleAdministrador:    AllRoles,
		RoleLider:            {RoleSupervisorCall, RoleSupervisorTienda, RoleAsesorCall, RoleAsesorTienda},
		RoleSupervisorCall:   {RoleAsesorCall},
		RoleSupervisorTienda: {RoleAsesorTienda},
		RoleAsesorCall:       {},
		RoleAsesorTienda:     {},
	}
	for _, actor := range AllRoles {
		for _, target := range AllRoles {
			want := slices.Contains(allowed[actor], target)
			if got := CanManageRole(actor, target); got != want {
				t.Errorf("CanManageRole(%s, %s) = %v, want %v", actor, target, got, want)
			}
		}
	}
	// Nadie, salvo el Administrador, crea a alguien de su mismo nivel o superior.
	for _, actor := range []string{RoleLider, RoleSupervisorCall, RoleSupervisorTienda} {
		for _, target := range []string{RoleAdministrador, RoleLider} {
			if CanManageRole(actor, target) {
				t.Errorf("%s no puede crear %s", actor, target)
			}
		}
	}
}

// La matriz inicial, rol por rol. Administran usuarios el Administrador, el
// Líder y los dos supervisores (cada supervisor, solo a los asesores de
// su alcance: ver el paquete scope).
func TestDefaultMatrixByRole(t *testing.T) {
	want := map[string][]string{
		RoleAdministrador:    AllModules,
		RoleLider:            {ModuleBusqueda, ModuleInformes, ModuleUsuarios, ModuleCatalogos},
		RoleSupervisorCall:   {ModuleBusqueda, ModuleInformes, ModuleUsuarios},
		RoleSupervisorTienda: {ModuleBusqueda, ModuleInformes, ModuleUsuarios},
		RoleAsesorCall:       {ModuleGestion, ModuleBusqueda},
		RoleAsesorTienda:     {ModuleFormulario, ModuleBusqueda},
	}
	m := DefaultMatrix()
	for _, role := range AllRoles {
		if got := m.Modules(role); !slices.Equal(got, want[role]) {
			t.Errorf("módulos iniciales de %s = %v, se esperaba %v", role, got, want[role])
		}
	}
	var conUsuarios []string
	for _, role := range AllRoles {
		if m.Allowed(role, ModuleUsuarios) {
			conUsuarios = append(conUsuarios, role)
		}
	}
	if !slices.Equal(conUsuarios, []string{RoleAdministrador, RoleLider, RoleSupervisorCall, RoleSupervisorTienda}) {
		t.Errorf("solo Administrador, Líder y los supervisores administran usuarios: %v", conUsuarios)
	}
}

// todoActivado es la matriz más permisiva que alguien podría guardar: todas
// las casillas marcadas.
func todoActivado(valor bool) Matrix {
	m := Matrix{}
	for _, role := range AllRoles {
		m[role] = map[string]bool{}
		for _, module := range AllModules {
			m[role][module] = valor
		}
	}
	return m
}

// El Administrador conserva acceso total aunque la matriz diga lo contrario:
// nunca puede quedar bloqueado fuera de la plataforma.
func TestAdministradorNeverLosesAccess(t *testing.T) {
	m := todoActivado(false)
	for _, module := range AllModules {
		if !m.Allowed(RoleAdministrador, module) {
			t.Errorf("el Administrador debe conservar %s", module)
		}
		if locked, allowed := Locked(RoleAdministrador, module); !locked || !allowed {
			t.Errorf("la celda del Administrador en %s debe ser fija y permitida", module)
		}
	}
	for _, role := range AllRoles[1:] {
		if got := m.Modules(role); len(got) != 0 {
			t.Errorf("con todo desactivado %s no debía tener módulos: %v", role, got)
		}
	}
}

// Bloqueo duro de gestión: ni marcando la casilla pueden gestionar el Asesor
// Tienda y el Supervisor Tienda. Y los asesores nunca administran usuarios.
func TestLockedCellsWinOverTheMatrix(t *testing.T) {
	m := todoActivado(true)
	fijas := map[string][]string{
		RoleAsesorTienda:     {ModuleGestion, ModuleUsuarios},
		RoleSupervisorTienda: {ModuleGestion},
		RoleAsesorCall:       {ModuleUsuarios},
	}
	for _, role := range AllRoles {
		for _, module := range AllModules {
			want := !slices.Contains(fijas[role], module)
			if got := m.Allowed(role, module); got != want {
				t.Errorf("con todo activado, Allowed(%s, %s) = %v, se esperaba %v", role, module, got, want)
			}
			locked, _ := Locked(role, module)
			if wantLocked := role == RoleAdministrador || slices.Contains(fijas[role], module); locked != wantLocked {
				t.Errorf("Locked(%s, %s) = %v, se esperaba %v", role, module, locked, wantLocked)
			}
		}
	}
}

// Una celda que falta en la matriz toma su valor inicial, y un rol o módulo
// que no existe nunca tiene permiso.
func TestMatrixFallsBackToDefaults(t *testing.T) {
	m := Matrix{RoleSupervisorTienda: {ModuleUsuarios: true}}
	if !m.Allowed(RoleSupervisorTienda, ModuleUsuarios) {
		t.Error("debía respetar la celda configurada")
	}
	if !m.Allowed(RoleSupervisorTienda, ModuleInformes) || m.Allowed(RoleSupervisorTienda, ModuleCatalogos) {
		t.Error("las celdas sin configurar toman el valor inicial")
	}
	if !m.Allowed(RoleAsesorCall, ModuleGestion) {
		t.Error("un rol sin filas toma la matriz inicial")
	}
	if m.Allowed("ROOT", ModuleBusqueda) || m.Allowed(RoleAdministrador, "NOMINA") {
		t.Error("un rol o un módulo inexistente nunca tiene permiso")
	}
	full := m.Complete()
	if len(full) != len(AllRoles) || len(full[RoleAsesorTienda]) != len(AllModules) || !full[RoleSupervisorTienda][ModuleUsuarios] {
		t.Errorf("Complete debía devolver todas las celdas: %v", full)
	}
}

type failingSource struct{}

func (failingSource) Matrix(context.Context) (Matrix, error) { return nil, errors.New("sin base") }

func callGuard(t *testing.T, h http.Handler, token string) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code
}

// El validador aplica la matriz en cada petición, rol por rol y módulo por
// módulo, y toma un cambio de la matriz sin que el usuario vuelva a ingresar.
func TestGuardEnforcesTheMatrixOnEveryRequest(t *testing.T) {
	g, err := NewGuard("0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	matrix := DefaultMatrix()
	g.WithPermissions(StaticPermissions(matrix))
	ok := func(w http.ResponseWriter, r *http.Request) {
		if From(r.Context()) == nil {
			t.Error("el handler debía recibir la identidad")
		}
		w.WriteHeader(http.StatusNoContent)
	}
	token := func(c Claims) string {
		tok, _, err := Sign(g.Secret(), c, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}

	for _, role := range AllRoles {
		tok := token(Claims{UserID: 1, Role: role})
		for _, module := range AllModules {
			want := http.StatusForbidden
			if DefaultAllowed(role, module) {
				want = http.StatusNoContent
			}
			if got := callGuard(t, g.RequireModule(module, ok), tok); got != want {
				t.Errorf("%s en %s: respondió %d, se esperaba %d", role, module, got, want)
			}
		}
	}

	// El Administrador le quita Informes al Supervisor Tienda y le da Usuarios:
	// el mismo token, sin volver a ingresar, ya responde distinto.
	sup := token(Claims{UserID: 2, Role: RoleSupervisorTienda})
	matrix[RoleSupervisorTienda][ModuleInformes] = false
	matrix[RoleSupervisorTienda][ModuleUsuarios] = true
	if got := callGuard(t, g.RequireModule(ModuleInformes, ok), sup); got != http.StatusForbidden {
		t.Errorf("sin Informes debía responder 403, respondió %d", got)
	}
	if got := callGuard(t, g.RequireModule(ModuleUsuarios, ok), sup); got != http.StatusNoContent {
		t.Errorf("con Usuarios debía pasar, respondió %d", got)
	}
	// Con varios módulos basta uno.
	if got := callGuard(t, g.RequireAnyModule([]string{ModuleGestion, ModuleUsuarios}, ok), sup); got != http.StatusNoContent {
		t.Errorf("con uno de los módulos debía pasar, respondió %d", got)
	}
	if got := callGuard(t, g.RequireAnyModule([]string{ModuleGestion, ModuleInformes}, ok), sup); got != http.StatusForbidden {
		t.Errorf("sin ninguno de los módulos debía responder 403, respondió %d", got)
	}

	// Sin sesión, 401. Con cambio de contraseña pendiente, 403 en todo módulo.
	if got := callGuard(t, g.RequireModule(ModuleBusqueda, ok), ""); got != http.StatusUnauthorized {
		t.Errorf("sin token debía responder 401, respondió %d", got)
	}
	pendiente := token(Claims{UserID: 3, Role: RoleAdministrador, MustChangePassword: true})
	if got := callGuard(t, g.RequireModule(ModuleBusqueda, ok), pendiente); got != http.StatusForbidden {
		t.Errorf("con cambio de contraseña pendiente debía responder 403, respondió %d", got)
	}
	if got := callGuard(t, g.RequireAuthAllowPending(ok), pendiente); got != http.StatusNoContent {
		t.Errorf("el perfil y el cambio de contraseña sí debían pasar, respondió %d", got)
	}
	if got := callGuard(t, g.RequireAuth(ok), pendiente); got != http.StatusForbidden {
		t.Errorf("con cambio de contraseña pendiente RequireAuth debía responder 403, respondió %d", got)
	}

	// Lo que no es configurable se decide por rol.
	soloAdmin := g.RequireRole([]string{RoleAdministrador}, ok)
	for _, role := range AllRoles {
		want := http.StatusForbidden
		if role == RoleAdministrador {
			want = http.StatusNoContent
		}
		if got := callGuard(t, soloAdmin, token(Claims{UserID: 4, Role: role})); got != want {
			t.Errorf("solo Administrador, como %s: respondió %d, se esperaba %d", role, got, want)
		}
	}

	// Si no se pueden leer los permisos no pasa nadie, ni siquiera a lo que
	// su rol tenía permitido.
	g.WithPermissions(failingSource{})
	if got := callGuard(t, g.RequireModule(ModuleBusqueda, ok), token(Claims{UserID: 5, Role: RoleAsesorCall})); got != http.StatusServiceUnavailable {
		t.Errorf("sin permisos legibles debía responder 503, respondió %d", got)
	}
}

func TestTokenRoundTrip(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	tok, _, err := Sign(secret, Claims{UserID: 7, Username: "a", Role: RoleAsesorCall, SessionID: "s"}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	c, err := Parse(secret, tok)
	if err != nil || c.UserID != 7 || c.Role != RoleAsesorCall {
		t.Fatalf("token inválido: %v %+v", err, c)
	}
	if _, err := Parse([]byte("otra-llave-de-32-caracteres-xxxxxxx"), tok); err == nil {
		t.Error("debe rechazar una firma con otra llave")
	}
	expired, _, _ := Sign(secret, Claims{UserID: 7, Role: RoleAsesorCall}, -time.Minute)
	if _, err := Parse(secret, expired); err == nil {
		t.Error("debe rechazar un token vencido")
	}
	bad, _, _ := Sign(secret, Claims{UserID: 7, Role: "ROOT"}, time.Minute)
	if _, err := Parse(secret, bad); err == nil {
		t.Error("debe rechazar un rol inexistente")
	}
}

// Un token emitido por la versión anterior con el rol COORDINADOR se acepta
// como Líder: así nadie pierde la sesión durante el despliegue del cambio de
// nombre. El nombre anterior no se acepta como rol en ningún otro lado.
func TestTokenConRolAnteriorEsLider(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	tok, _, err := Sign(secret, Claims{UserID: 9, Role: LegacyRoleCoordinador}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	c, err := Parse(secret, tok)
	if err != nil || c.Role != RoleLider {
		t.Fatalf("el token con COORDINADOR debía leerse como Líder: %v %+v", err, c)
	}
	if ValidRole(LegacyRoleCoordinador) || slices.Contains(AllRoles, LegacyRoleCoordinador) {
		t.Error("COORDINADOR ya no es un rol válido")
	}
	if CanonicalRole(RoleAsesorCall) != RoleAsesorCall || CanonicalRole(LegacyRoleCoordinador) != RoleLider {
		t.Error("CanonicalRole solo cambia el nombre anterior del Líder")
	}
}
