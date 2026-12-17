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

// El control de accesos está centralizado: solo crean y administran usuarios
// el Administrador, el Líder y el Back de Accesos. Los supervisores y los
// asesores no crean a nadie.
func TestCreationMatrix(t *testing.T) {
	operativos := []string{RoleSupervisorCall, RoleSupervisorTienda, RoleAsesorCall, RoleAsesorTienda}
	allowed := map[string][]string{
		RoleAdministrador: AllRoles,
		RoleLider:         operativos,
		RoleBack:          operativos,
		// El Supervisor Call solo crea Asesores Call (los de su entidad: ese
		// límite lo aplica gateway-auth-service).
		RoleSupervisorCall:   {RoleAsesorCall},
		RoleSupervisorTienda: {},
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
		if got := CreatableRoles(actor); !slices.Equal(got, allowed[actor]) {
			t.Errorf("CreatableRoles(%s) = %v, se esperaba %v", actor, got, allowed[actor])
		}
	}
	// Nadie, salvo el Administrador, crea a alguien de su mismo nivel o
	// superior: ni a otro que también administre usuarios.
	for _, actor := range AllRoles[1:] {
		for _, target := range []string{RoleAdministrador, RoleLider, RoleBack} {
			if CanManageRole(actor, target) {
				t.Errorf("%s no puede crear %s", actor, target)
			}
		}
	}
	// Un rol que no existe ni crea ni se deja crear.
	if CanManageRole("AUDITOR", RoleAsesorCall) || CanManageRole(RoleAdministrador, "AUDITOR") {
		t.Error("un rol desconocido no debía entrar en la jerarquía")
	}
	// Lo que devuelve CreatableRoles es una copia: cambiarla no altera las reglas.
	copia := CreatableRoles(RoleBack)
	copia[0] = RoleAdministrador
	if CanManageRole(RoleBack, RoleAdministrador) || !CanManageRole(RoleLider, RoleSupervisorCall) {
		t.Error("cambiar la lista devuelta no debía cambiar la jerarquía de roles")
	}
}

// La matriz inicial, rol por rol. Administran usuarios el Administrador, el
// Líder y el Back de Accesos, que no tiene ningún otro módulo.
func TestDefaultMatrixByRole(t *testing.T) {
	want := map[string][]string{
		RoleAdministrador:    AllModules,
		RoleLider:            {ModuleBusqueda, ModuleInformes, ModuleUsuarios, ModuleCatalogos},
		RoleBack:             {ModuleUsuarios},
		RoleSupervisorCall:   {ModuleBusqueda, ModuleInformes, ModuleUsuarios},
		RoleSupervisorTienda: {ModuleBusqueda, ModuleInformes},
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
	if !slices.Equal(conUsuarios, []string{RoleAdministrador, RoleLider, RoleBack, RoleSupervisorCall}) {
		t.Errorf("administran usuarios el Administrador, el Líder, el Back de Accesos y el Supervisor Call: %v", conUsuarios)
	}
	// Sin límite de entidad, solo los tres primeros.
	for _, role := range AllRoles {
		want := role == RoleAdministrador || role == RoleLider || role == RoleBack
		if got := ManagesAllUsers(role); got != want {
			t.Errorf("ManagesAllUsers(%s) = %v, se esperaba %v", role, got, want)
		}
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
	// Con todo desactivado nadie más conserva nada, salvo el Back de Accesos,
	// cuyo único módulo (Usuarios) tampoco se puede quitar.
	for _, role := range AllRoles[1:] {
		var want []string
		if role == RoleBack {
			want = []string{ModuleUsuarios}
		}
		if got := m.Modules(role); !slices.Equal(got, want) {
			t.Errorf("con todo desactivado %s debía quedar con %v: %v", role, want, got)
		}
	}
}

// Las casillas fijas mandan sobre la matriz, aunque alguien las marque todas:
//
//   - Bloqueo duro de gestión: el Asesor Tienda y el Supervisor Tienda nunca
//     gestionan.
//   - Control de accesos centralizado: ni los supervisores ni los asesores
//     administran usuarios.
//   - El Back de Accesos solo tiene Usuarios, y no se le puede quitar.
func TestLockedCellsWinOverTheMatrix(t *testing.T) {
	// Por rol, las casillas fijas y su valor. El Administrador se prueba aparte.
	fijas := map[string]map[string]bool{
		RoleBack: {ModuleFormulario: false, ModuleGestion: false, ModuleBusqueda: false, ModuleInformes: false,
			ModuleUsuarios: true, ModuleCatalogos: false},
		RoleSupervisorCall:   {},
		RoleSupervisorTienda: {ModuleGestion: false, ModuleUsuarios: false},
		RoleAsesorCall:       {ModuleUsuarios: false},
		RoleAsesorTienda:     {ModuleGestion: false, ModuleUsuarios: false},
	}
	for _, valor := range []bool{true, false} {
		m := todoActivado(valor)
		for _, role := range AllRoles[1:] {
			for _, module := range AllModules {
				fijo, esFija := fijas[role][module]
				want := valor
				if esFija {
					want = fijo
				}
				if got := m.Allowed(role, module); got != want {
					t.Errorf("con todo en %v, Allowed(%s, %s) = %v, se esperaba %v", valor, role, module, got, want)
				}
				locked, allowed := Locked(role, module)
				if locked != esFija || (esFija && allowed != fijo) {
					t.Errorf("Locked(%s, %s) = %v, %v; se esperaba %v, %v", role, module, locked, allowed, esFija, fijo)
				}
				if (LockReason(role, module) != "") != esFija {
					t.Errorf("LockReason(%s, %s) = %q con la casilla fija = %v", role, module, LockReason(role, module), esFija)
				}
			}
		}
	}
	// El Líder y el Supervisor Call son los únicos, fuera del Administrador, a
	// los que el módulo Usuarios se les puede dar o quitar desde la matriz.
	for _, role := range AllRoles[1:] {
		if locked, _ := Locked(role, ModuleUsuarios); locked == (role == RoleLider || role == RoleSupervisorCall) {
			t.Errorf("Usuarios para %s: casilla fija = %v", role, locked)
		}
	}
}

// Una celda que falta en la matriz toma su valor inicial, y un rol o módulo
// que no existe nunca tiene permiso.
func TestMatrixFallsBackToDefaults(t *testing.T) {
	m := Matrix{RoleSupervisorTienda: {ModuleCatalogos: true}}
	if !m.Allowed(RoleSupervisorTienda, ModuleCatalogos) {
		t.Error("debía respetar la celda configurada")
	}
	if !m.Allowed(RoleSupervisorTienda, ModuleInformes) || m.Allowed(RoleSupervisorTienda, ModuleFormulario) {
		t.Error("las celdas sin configurar toman el valor inicial")
	}
	if !m.Allowed(RoleAsesorCall, ModuleGestion) {
		t.Error("un rol sin filas toma la matriz inicial")
	}
	if m.Allowed("ROOT", ModuleBusqueda) || m.Allowed(RoleAdministrador, "NOMINA") {
		t.Error("un rol o un módulo inexistente nunca tiene permiso")
	}
	full := m.Complete()
	if len(full) != len(AllRoles) || len(full[RoleAsesorTienda]) != len(AllModules) || !full[RoleSupervisorTienda][ModuleCatalogos] {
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

	// El Administrador le quita Informes al Supervisor Tienda y le da
	// Catálogos: el mismo token, sin volver a ingresar, ya responde distinto.
	sup := token(Claims{UserID: 2, Role: RoleSupervisorTienda})
	matrix[RoleSupervisorTienda][ModuleInformes] = false
	matrix[RoleSupervisorTienda][ModuleCatalogos] = true
	if got := callGuard(t, g.RequireModule(ModuleInformes, ok), sup); got != http.StatusForbidden {
		t.Errorf("sin Informes debía responder 403, respondió %d", got)
	}
	if got := callGuard(t, g.RequireModule(ModuleCatalogos, ok), sup); got != http.StatusNoContent {
		t.Errorf("con Catálogos debía pasar, respondió %d", got)
	}
	// Con varios módulos basta uno.
	if got := callGuard(t, g.RequireAnyModule([]string{ModuleGestion, ModuleCatalogos}, ok), sup); got != http.StatusNoContent {
		t.Errorf("con uno de los módulos debía pasar, respondió %d", got)
	}
	// Control de accesos centralizado: aunque la matriz guardada le marque
	// Usuarios al Supervisor Tienda o a un asesor, el módulo sigue cerrado
	// para él. El Supervisor Call sí lo puede tener: administra a los
	// asesores de su entidad.
	for _, role := range []string{RoleSupervisorTienda, RoleAsesorCall, RoleAsesorTienda} {
		matrix[role][ModuleUsuarios] = true
		if got := callGuard(t, g.RequireModule(ModuleUsuarios, ok), token(Claims{UserID: 6, Role: role})); got != http.StatusForbidden {
			t.Errorf("%s con Usuarios marcado en la matriz debía responder 403, respondió %d", role, got)
		}
	}
	// Y al Back de Accesos no se le puede quitar, ni dar otro módulo.
	matrix[RoleBack][ModuleUsuarios], matrix[RoleBack][ModuleBusqueda] = false, true
	back := token(Claims{UserID: 7, Role: RoleBack})
	if got := callGuard(t, g.RequireModule(ModuleUsuarios, ok), back); got != http.StatusNoContent {
		t.Errorf("el Back de Accesos debía conservar Usuarios, respondió %d", got)
	}
	if got := callGuard(t, g.RequireModule(ModuleBusqueda, ok), back); got != http.StatusForbidden {
		t.Errorf("el Back de Accesos no debía entrar a Búsqueda, respondió %d", got)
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
