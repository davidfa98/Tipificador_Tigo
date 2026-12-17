package main

import (
	"context"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
)

// Pruebas por rol de "Roles y permisos": la matriz de roles contra módulos que
// configura el Administrador. Usan la misma base y la misma variable
// TEST_DATABASE_URL que las demás pruebas de integración del servicio.

// resetPermissions deja en la base la matriz inicial. El Administrador y el
// Back de Accesos no tienen filas: sus módulos son fijos y la base no las admite.
func resetPermissions(t *testing.T, a *app, ctx context.Context) {
	t.Helper()
	for role, modules := range auth.DefaultMatrix() {
		if role == auth.RoleAdministrador || role == auth.RoleBack {
			continue
		}
		for module, allowed := range modules {
			if _, err := a.pool.Exec(ctx, `
				INSERT INTO role_permissions (role, module, allowed) VALUES ($1, $2, $3::boolean)
				ON CONFLICT (role, module) DO UPDATE SET allowed = EXCLUDED.allowed, updated_by_user_id = NULL`,
				role, module, allowed); err != nil {
				t.Fatal(err)
			}
		}
	}
	a.perms.Invalidate()
}

// grant cambia una casilla directamente en la base y la restaura al terminar.
func grant(t *testing.T, a *app, ctx context.Context, role, module string, allowed bool) {
	t.Helper()
	if _, err := a.pool.Exec(ctx, `
		UPDATE role_permissions SET allowed = $3::boolean WHERE role = $1 AND module = $2`, role, module, allowed); err != nil {
		t.Fatal(err)
	}
	a.perms.Invalidate()
	t.Cleanup(func() { resetPermissions(t, a, ctx) })
}

// permissionsFixture prepara una prueba que cambia la matriz por la API: parte
// de la matriz inicial y, al terminar, la restaura y borra el historial que
// dejaron los usuarios de la prueba.
func permissionsFixture(t *testing.T) (*app, context.Context, *userFixture) {
	t.Helper()
	a, ctx := testApp(t)
	f := newUserFixture(t, a, ctx)
	resetPermissions(t, a, ctx)
	// Se registra después del fixture para ejecutarse antes: el historial
	// referencia a los usuarios que el fixture borra.
	t.Cleanup(func() {
		resetPermissions(t, a, ctx)
		if _, err := a.pool.Exec(ctx, `DELETE FROM permission_audit WHERE changed_by_user_id = ANY($1::bigint[])`, f.ids); err != nil {
			t.Error(err)
		}
	})
	return a, ctx, f
}

// tokens crea un usuario activo por rol y devuelve un token para cada uno. Los
// de Call Center quedan en Tigo y los de tienda en la tienda dada.
func (f *userFixture) tokens(tienda *int64) (map[string]string, map[string]int64) {
	f.t.Helper()
	tigo, _ := operations(f.t, f.a, f.ctx)
	toks, ids := map[string]string{}, map[string]int64{}
	for _, role := range auth.AllRoles {
		var store *int64
		if role == auth.RoleSupervisorTienda || role == auth.RoleAsesorTienda {
			store = tienda
		}
		id, _ := f.add("Usuario "+f.tag+" "+role, role, store, true, "x")
		if auth.RoleUsesEntidad(role) {
			// De Tigo (operación) y de ABAI (entidad de Call Center).
			abai, _, _ := callEntities(f.t, f.a, f.ctx)
			f.setEntidad(id, &tigo)
			f.setEntidadCall(id, &abai)
		}
		ids[role] = id
		toks[role] = f.token(id, role, store)
	}
	return toks, ids
}

func anyStore(t *testing.T, a *app, ctx context.Context) *int64 {
	t.Helper()
	var id int64
	if err := a.pool.QueryRow(ctx, `
		SELECT id FROM catalog_items WHERE catalog_type = 'TIENDA' AND is_active ORDER BY id LIMIT 1`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return &id
}

// matrixOf lee la matriz de una respuesta de la API.
func matrixOf(t *testing.T, out map[string]any) map[string]map[string]bool {
	t.Helper()
	raw, ok := out["matrix"].(map[string]any)
	if !ok {
		t.Fatalf("la respuesta no trae la matriz: %v", out)
	}
	m := map[string]map[string]bool{}
	for role, cells := range raw {
		m[role] = map[string]bool{}
		for module, v := range cells.(map[string]any) {
			m[role][module] = v.(bool)
		}
	}
	return m
}

// Solo el Administrador ve y cambia la matriz y su historial. Los demás roles
// reciben 403 aunque llamen a la API directamente.
func TestRolesYPermisosSoloAdministrador(t *testing.T) {
	a, ctx, f := permissionsFixture(t)
	h := serve(a)
	toks, _ := f.tokens(anyStore(t, a, ctx))

	change := map[string]any{"matrix": map[string]any{auth.RoleLider: map[string]bool{auth.ModuleFormulario: true}}}
	for _, role := range auth.AllRoles {
		want := http.StatusForbidden
		if role == auth.RoleAdministrador {
			want = http.StatusOK
		}
		for _, rt := range []struct {
			method, path string
			body         any
		}{
			{http.MethodGet, "/api/permissions", nil},
			{http.MethodGet, "/api/permissions/audit", nil},
			{http.MethodPut, "/api/permissions", change},
		} {
			if code, out := request(t, h, toks[role], rt.method, rt.path, rt.body); code != want {
				t.Errorf("%s %s como %s: respondió %d, se esperaba %d (%v)", rt.method, rt.path, role, code, want, out)
			}
		}
	}
	// Sin sesión no se entra.
	if code, _ := request(t, h, "", http.MethodGet, "/api/permissions", nil); code != http.StatusUnauthorized {
		t.Errorf("sin sesión respondió %d, se esperaba 401", code)
	}
}

// La matriz inicial: cada rol con sus módulos, el Administrador con todos y
// las casillas fijas marcadas como tales.
func TestMatrizInicialYCasillasFijas(t *testing.T) {
	a, ctx, f := permissionsFixture(t)
	h := serve(a)
	toks, _ := f.tokens(anyStore(t, a, ctx))

	code, out := request(t, h, toks[auth.RoleAdministrador], http.MethodGet, "/api/permissions", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /api/permissions: %d %v", code, out)
	}
	got, want := matrixOf(t, out), auth.DefaultMatrix()
	for _, role := range auth.AllRoles {
		for _, module := range auth.AllModules {
			if got[role][module] != want[role][module] {
				t.Errorf("matriz inicial %s/%s = %v, se esperaba %v", role, module, got[role][module], want[role][module])
			}
		}
	}
	// Control de accesos centralizado: administran usuarios el Administrador,
	// el Líder y el Back de Accesos, y el Supervisor Call a los asesores de su
	// entidad. El Supervisor Tienda y los asesores no.
	for role, allowed := range map[string]bool{
		auth.RoleAdministrador: true, auth.RoleLider: true, auth.RoleBack: true, auth.RoleSupervisorCall: true,
		auth.RoleSupervisorTienda: false, auth.RoleAsesorCall: false, auth.RoleAsesorTienda: false,
	} {
		if got[role][auth.ModuleUsuarios] != allowed {
			t.Errorf("Usuarios para %s = %v, se esperaba %v", role, got[role][auth.ModuleUsuarios], allowed)
		}
	}
	var roles []string
	for _, r := range out["roles"].([]any) {
		roles = append(roles, r.(string))
	}
	if !slices.Equal(roles, auth.AllRoles) || !slices.Contains(roles, auth.RoleBack) {
		t.Errorf("la matriz debía traer todos los roles, con el Back de Accesos: %v", roles)
	}
	locked, _ := out["locked"].(map[string]any)
	cell := func(role, module string) (map[string]any, bool) {
		cells, _ := locked[role].(map[string]any)
		c, ok := cells[module].(map[string]any)
		return c, ok
	}
	for _, module := range auth.AllModules {
		if c, ok := cell(auth.RoleAdministrador, module); !ok || c["allowed"] != true || c["reason"] == "" {
			t.Errorf("el Administrador debía tener %s fijo y activo: %v", module, c)
		}
	}
	for _, role := range []string{auth.RoleAsesorTienda, auth.RoleSupervisorTienda} {
		if c, ok := cell(role, auth.ModuleGestion); !ok || c["allowed"] != false || c["reason"] == "" {
			t.Errorf("Gestión debía estar fija y apagada para %s: %v", role, c)
		}
	}
	// Usuarios: fija y apagada para el Supervisor Tienda y los asesores, con
	// su explicación. La del Supervisor Call se puede dar o quitar.
	if _, ok := cell(auth.RoleSupervisorCall, auth.ModuleUsuarios); ok {
		t.Error("Usuarios no debía estar fija para el Supervisor Call")
	}
	for _, role := range sinUsuarios {
		if c, ok := cell(role, auth.ModuleUsuarios); !ok || c["allowed"] != false || c["reason"] == "" {
			t.Errorf("Usuarios debía estar fija y apagada para %s: %v", role, c)
		}
	}
	// El Back de Accesos: todas sus casillas fijas y solo Usuarios activa.
	for _, module := range auth.AllModules {
		if c, ok := cell(auth.RoleBack, module); !ok || c["allowed"] != (module == auth.ModuleUsuarios) || c["reason"] == "" {
			t.Errorf("%s del Back de Accesos debía ser fija (activa solo Usuarios): %v", module, c)
		}
	}
	for _, module := range []string{auth.ModuleInformes, auth.ModuleUsuarios} {
		if _, ok := cell(auth.RoleLider, module); ok {
			t.Errorf("%s del Líder debía ser configurable", module)
		}
	}
}

// Cambiar una casilla aplica de inmediato en el backend (no solo en el menú),
// queda guardado en la base y deja el rastro en el historial: quién, cuándo y
// qué cambió.
func TestCambiarPermisosAplicaYQuedaEnElHistorial(t *testing.T) {
	a, ctx, f := permissionsFixture(t)
	h := serve(a)
	tienda := anyStore(t, a, ctx)
	toks, ids := f.tokens(tienda)
	admin, lider := toks[auth.RoleAdministrador], toks[auth.RoleLider]
	// La prueba parte de un Líder sin el módulo Usuarios (el Administrador se
	// lo puede quitar) y se lo activa por la API.
	grant(t, a, ctx, auth.RoleLider, auth.ModuleUsuarios, false)

	newUser := func(role string) map[string]any {
		return map[string]any{"username": "no-es-cedula", "full_name": "Prueba De Permisos", "role": role, "tienda_id": *tienda}
	}
	// Antes: el Líder no lista ni crea usuarios.
	if code, out := request(t, h, lider, http.MethodGet, "/api/users", nil); code != http.StatusForbidden || errorCode(out) != "forbidden" {
		t.Fatalf("antes del cambio debía rechazarse: %d %v", code, out)
	}
	if code, _ := request(t, h, lider, http.MethodPost, "/api/users", newUser(auth.RoleAsesorTienda)); code != http.StatusForbidden {
		t.Fatalf("antes del cambio no debía poder crear usuarios: %d", code)
	}

	before := time.Now().Add(-time.Second)
	code, out := request(t, h, admin, http.MethodPut, "/api/permissions", map[string]any{
		"matrix": map[string]any{auth.RoleLider: map[string]bool{auth.ModuleUsuarios: true}}})
	if code != http.StatusOK || out["changes"] != float64(1) || !matrixOf(t, out)[auth.RoleLider][auth.ModuleUsuarios] {
		t.Fatalf("activar Usuarios al Líder: %d %v", code, out)
	}
	// Quedó en la base, con quién lo cambió.
	var allowed bool
	var by *int64
	if err := a.pool.QueryRow(ctx, `
		SELECT allowed, updated_by_user_id FROM role_permissions WHERE role = $1 AND module = $2`,
		auth.RoleLider, auth.ModuleUsuarios).Scan(&allowed, &by); err != nil {
		t.Fatal(err)
	}
	if !allowed || by == nil || *by != ids[auth.RoleAdministrador] {
		t.Fatalf("el permiso no quedó guardado con su autor: allowed=%v by=%v", allowed, by)
	}
	// Después: el backend ya lo deja pasar. La cédula es inválida a propósito:
	// quien pasa el permiso recibe el error del formulario (422) y no se crea
	// nada.
	if code, _ := request(t, h, lider, http.MethodGet, "/api/users", nil); code != http.StatusOK {
		t.Fatalf("después del cambio debía listar usuarios: %d", code)
	}
	if code, out := request(t, h, lider, http.MethodPost, "/api/users", newUser(auth.RoleAsesorTienda)); code != http.StatusUnprocessableEntity {
		t.Fatalf("después del cambio debía pasar el permiso: %d %v", code, out)
	}
	// El permiso del módulo no cambia la jerarquía: sigue sin crear a nadie de
	// su nivel o superior.
	for _, role := range []string{auth.RoleLider, auth.RoleBack, auth.RoleAdministrador} {
		if code, out := request(t, h, lider, http.MethodPost, "/api/users", newUser(role)); code != http.StatusForbidden || errorCode(out) != "forbidden_role" {
			t.Fatalf("el Líder no debía poder crear un %s: %d %v", role, code, out)
		}
	}

	// Historial: quién, cuándo y qué cambió.
	code, out = request(t, h, admin, http.MethodGet, "/api/permissions/audit", nil)
	items, _ := out["items"].([]any)
	if code != http.StatusOK || len(items) == 0 {
		t.Fatalf("historial: %d %v", code, out)
	}
	last := items[0].(map[string]any)
	when, err := time.Parse(time.RFC3339Nano, last["created_at"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if last["role"] != auth.RoleLider || last["module"] != auth.ModuleUsuarios ||
		last["allowed_before"] != false || last["allowed_after"] != true ||
		last["changed_by_user_id"] != float64(ids[auth.RoleAdministrador]) || last["changed_by"] == "" ||
		when.Before(before) || when.After(time.Now().Add(time.Minute)) {
		t.Fatalf("el historial no registra quién, cuándo y qué cambió: %v", last)
	}
	countAudit := func() int {
		t.Helper()
		var n int
		if err := a.pool.QueryRow(ctx, `SELECT count(*) FROM permission_audit WHERE changed_by_user_id = $1::bigint`,
			ids[auth.RoleAdministrador]).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := countAudit(); n != 1 {
		t.Fatalf("debía haber un registro en el historial: %d", n)
	}

	// Guardar lo mismo otra vez no cambia nada ni ensucia el historial.
	code, out = request(t, h, admin, http.MethodPut, "/api/permissions", map[string]any{
		"matrix": map[string]any{auth.RoleLider: map[string]bool{auth.ModuleUsuarios: true}}})
	if code != http.StatusOK || out["changes"] != float64(0) || countAudit() != 1 {
		t.Fatalf("guardar sin cambios: %d %v (historial=%d)", code, out, countAudit())
	}

	// Varios cambios a la vez: un registro por casilla que cambia (Informes del
	// Líder ya estaba activo y no cuenta). Al quitarle Usuarios, el Líder
	// pierde el acceso de inmediato.
	code, out = request(t, h, admin, http.MethodPut, "/api/permissions", map[string]any{"matrix": map[string]any{
		auth.RoleSupervisorTienda: map[string]bool{auth.ModuleCatalogos: true},
		auth.RoleLider:            map[string]bool{auth.ModuleUsuarios: false, auth.ModuleInformes: true},
	}})
	if code != http.StatusOK || out["changes"] != float64(2) || countAudit() != 3 {
		t.Fatalf("dos cambios a la vez: %d %v (historial=%d)", code, out, countAudit())
	}
	if code, _ := request(t, h, lider, http.MethodGet, "/api/users", nil); code != http.StatusForbidden {
		t.Fatalf("al quitar el permiso debía rechazarse de inmediato: %d", code)
	}
	// El Back de Accesos conserva el suyo y el Administrador nunca lo pierde.
	for _, role := range []string{auth.RoleBack, auth.RoleAdministrador} {
		if code, _ := request(t, h, toks[role], http.MethodGet, "/api/users", nil); code != http.StatusOK {
			t.Fatalf("%s debía seguir entrando a Usuarios: %d", role, code)
		}
	}
}

// Las casillas fijas no se pueden cambiar: el Administrador siempre conserva
// acceso total, los roles de tienda nunca gestionan, los supervisores y los
// asesores no administran usuarios y el Back de Accesos solo tiene Usuarios.
// Tampoco se aceptan roles o módulos inventados.
func TestCasillasFijasNoSeCambian(t *testing.T) {
	a, ctx, f := permissionsFixture(t)
	h := serve(a)
	toks, _ := f.tokens(anyStore(t, a, ctx))
	admin := toks[auth.RoleAdministrador]

	put := func(role, module string, allowed bool) (int, string) {
		t.Helper()
		code, out := request(t, h, admin, http.MethodPut, "/api/permissions",
			map[string]any{"matrix": map[string]any{role: map[string]bool{module: allowed}}})
		return code, errorCode(out)
	}
	for _, c := range []struct {
		role, module string
		allowed      bool
	}{
		{auth.RoleAsesorTienda, auth.ModuleGestion, true},
		{auth.RoleSupervisorTienda, auth.ModuleGestion, true},
		{auth.RoleAsesorCall, auth.ModuleUsuarios, true},
		{auth.RoleAsesorTienda, auth.ModuleUsuarios, true},
		{auth.RoleSupervisorTienda, auth.ModuleUsuarios, true},
		{auth.RoleBack, auth.ModuleUsuarios, false},
		{auth.RoleBack, auth.ModuleBusqueda, true},
		{auth.RoleBack, auth.ModuleGestion, true},
		{auth.RoleAdministrador, auth.ModuleUsuarios, false},
		{auth.RoleAdministrador, auth.ModuleGestion, false},
	} {
		if code, errCode := put(c.role, c.module, c.allowed); code != http.StatusUnprocessableEntity || errCode != "locked_permission" {
			t.Errorf("%s/%s=%v debía rechazarse como casilla fija: %d %s", c.role, c.module, c.allowed, code, errCode)
		}
	}
	if code, errCode := put("DUEÑO", auth.ModuleUsuarios, true); code != http.StatusBadRequest || errCode != "invalid_matrix" {
		t.Errorf("rol inventado: %d %s", code, errCode)
	}
	if code, errCode := put(auth.RoleLider, "NOMINA", true); code != http.StatusBadRequest || errCode != "invalid_matrix" {
		t.Errorf("módulo inventado: %d %s", code, errCode)
	}
	if code, out := request(t, h, admin, http.MethodPut, "/api/permissions", map[string]any{"matrix": map[string]any{}}); code != http.StatusBadRequest {
		t.Errorf("matriz vacía: %d %v", code, out)
	}
	// Enviar una casilla fija con su valor de siempre no es un error (la
	// pantalla manda la matriz completa) y no cambia nada.
	code, out := request(t, h, admin, http.MethodPut, "/api/permissions", map[string]any{"matrix": map[string]any{
		auth.RoleAdministrador:    map[string]bool{auth.ModuleUsuarios: true},
		auth.RoleAsesorTienda:     map[string]bool{auth.ModuleGestion: false},
		auth.RoleSupervisorTienda: map[string]bool{auth.ModuleUsuarios: false},
		auth.RoleBack:             map[string]bool{auth.ModuleUsuarios: true, auth.ModuleInformes: false},
	}})
	if code != http.StatusOK || out["changes"] != float64(0) {
		t.Errorf("casillas fijas con su valor: %d %v", code, out)
	}

	// La base tampoco admite restringir al Administrador ni darle módulos al
	// Back de Accesos.
	for _, fila := range []string{`('ADMINISTRADOR', 'USUARIOS', FALSE)`, `('BACK', 'BUSQUEDA', TRUE)`} {
		if _, err := a.pool.Exec(ctx, `INSERT INTO role_permissions (role, module, allowed) VALUES `+fila); err == nil {
			t.Errorf("la base aceptó la fila %s", fila)
		}
	}
	// Y si alguien fuerza en la base una casilla fija, el backend la ignora:
	// ni el bloqueo duro de gestión para los roles de tienda ni el control de
	// accesos centralizado dependen de la tabla.
	grant(t, a, ctx, auth.RoleAsesorTienda, auth.ModuleGestion, true)
	grant(t, a, ctx, auth.RoleSupervisorTienda, auth.ModuleGestion, true)
	for _, role := range operativos {
		grant(t, a, ctx, role, auth.ModuleUsuarios, true)
	}
	matrix, err := a.guard.Permissions().Matrix(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{auth.RoleAsesorTienda, auth.RoleSupervisorTienda} {
		if matrix.Allowed(role, auth.ModuleGestion) || slices.Contains(matrix.Modules(role), auth.ModuleGestion) {
			t.Errorf("%s no debe gestionar aunque la tabla diga lo contrario", role)
		}
	}
	for _, role := range sinUsuarios {
		if matrix.Allowed(role, auth.ModuleUsuarios) || slices.Contains(matrix.Modules(role), auth.ModuleUsuarios) {
			t.Errorf("%s no debe administrar usuarios aunque la tabla diga lo contrario", role)
		}
		if code, _ := request(t, h, toks[role], http.MethodGet, "/api/users", nil); code != http.StatusForbidden {
			t.Errorf("Usuarios como %s con la casilla forzada en la base: respondió %d, se esperaba 403", role, code)
		}
	}
	pass := a.guard.RequireModule(auth.ModuleGestion, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	for role, want := range map[string]int{
		auth.RoleAsesorTienda: http.StatusForbidden, auth.RoleSupervisorTienda: http.StatusForbidden,
		auth.RoleAsesorCall: http.StatusNoContent, auth.RoleAdministrador: http.StatusNoContent,
	} {
		if code, _ := request(t, pass, toks[role], http.MethodPost, "/api/queue/take-next", nil); code != want {
			t.Errorf("Gestión como %s: respondió %d, se esperaba %d", role, code, want)
		}
	}
}

// sinUsuarios son los roles que nunca administran usuarios, diga lo que diga
// la matriz guardada.
var sinUsuarios = []string{auth.RoleSupervisorTienda, auth.RoleAsesorCall, auth.RoleAsesorTienda}

// Quién crea usuarios y a quién: el Administrador a todos, el Líder y el Back
// de Accesos a los supervisores y a los asesores, y el Supervisor Call solo a
// Asesores Call. El Supervisor Tienda y los asesores no crean a nadie.
func TestCrearUsuariosPorRol(t *testing.T) {
	a, ctx, f := permissionsFixture(t)
	h := serve(a)
	tienda := anyStore(t, a, ctx)
	toks, _ := f.tokens(tienda)

	// La cédula es inválida a propósito: quien tiene permiso recibe el error
	// del formulario (422) y quien no, 403, sin crear nada.
	puede := map[string][]string{
		auth.RoleAdministrador:    auth.AllRoles,
		auth.RoleLider:            operativos,
		auth.RoleBack:             operativos,
		auth.RoleSupervisorCall:   {auth.RoleAsesorCall},
		auth.RoleSupervisorTienda: nil,
		auth.RoleAsesorCall:       nil,
		auth.RoleAsesorTienda:     nil,
	}
	for _, actor := range auth.AllRoles {
		for _, target := range auth.AllRoles {
			want := http.StatusForbidden
			if slices.Contains(puede[actor], target) {
				want = http.StatusUnprocessableEntity
			}
			code, out := request(t, h, toks[actor], http.MethodPost, "/api/users", map[string]any{
				"username": "no-es-cedula", "full_name": "Prueba De Permisos", "role": target, "tienda_id": *tienda})
			if code != want {
				t.Errorf("%s creando un %s: respondió %d, se esperaba %d (%v)", actor, target, code, want, out)
			}
			// Quien administra usuarios pero no ese rol recibe el rechazo por
			// rol; quien no tiene el módulo, el del módulo.
			if want == http.StatusForbidden {
				wantCode := "forbidden"
				if len(puede[actor]) > 0 {
					wantCode = "forbidden_role"
				}
				if got := errorCode(out); got != wantCode {
					t.Errorf("%s creando un %s: código %q, se esperaba %q", actor, target, got, wantCode)
				}
			}
		}
	}
}

// El perfil que recibe la interfaz trae los módulos de la matriz vigente: de
// ahí salen el menú y las rutas. Un rol sin Usuarios no ofrece crear a nadie.
func TestPerfilTraeLosModulosVigentes(t *testing.T) {
	a, ctx, f := permissionsFixture(t)
	h := serve(a)
	toks, _ := f.tokens(anyStore(t, a, ctx))

	modules := func(role string) ([]string, []string) {
		t.Helper()
		code, out := request(t, h, toks[role], http.MethodGet, "/api/auth/me", nil)
		if code != http.StatusOK {
			t.Fatalf("perfil de %s: %d %v", role, code, out)
		}
		list := func(key string) []string {
			var s []string
			for _, v := range out[key].([]any) {
				s = append(s, v.(string))
			}
			return s
		}
		return list("modules"), list("creatable_roles")
	}
	if mods, creatable := modules(auth.RoleAdministrador); !slices.Equal(mods, auth.AllModules) || !slices.Equal(creatable, auth.AllRoles) {
		t.Errorf("el Administrador debía tener todos los módulos y crear todos los roles: %v %v", mods, creatable)
	}
	// Quienes administran accesos: el Líder, con sus demás módulos, y el Back
	// de Accesos, solo con Usuarios.
	if mods, creatable := modules(auth.RoleLider); !slices.Equal(mods, []string{auth.ModuleBusqueda, auth.ModuleInformes, auth.ModuleUsuarios, auth.ModuleCatalogos}) ||
		!slices.Equal(creatable, operativos) {
		t.Errorf("Líder con la matriz inicial: módulos %v, puede crear %v", mods, creatable)
	}
	if mods, creatable := modules(auth.RoleBack); !slices.Equal(mods, []string{auth.ModuleUsuarios}) || !slices.Equal(creatable, operativos) {
		t.Errorf("Back de Accesos: módulos %v, puede crear %v", mods, creatable)
	}
	// El Supervisor Call tiene Usuarios, solo para crear Asesores Call.
	if mods, creatable := modules(auth.RoleSupervisorCall); !slices.Equal(mods, []string{auth.ModuleBusqueda, auth.ModuleInformes, auth.ModuleUsuarios}) ||
		!slices.Equal(creatable, []string{auth.RoleAsesorCall}) {
		t.Errorf("Supervisor Call con la matriz inicial: módulos %v, puede crear %v", mods, creatable)
	}
	// El Supervisor Tienda y los asesores no tienen Usuarios ni roles para crear.
	for role, want := range map[string][]string{
		auth.RoleSupervisorTienda: {auth.ModuleBusqueda, auth.ModuleInformes},
		auth.RoleAsesorCall:       {auth.ModuleGestion, auth.ModuleBusqueda},
		auth.RoleAsesorTienda:     {auth.ModuleFormulario, auth.ModuleBusqueda},
	} {
		if mods, creatable := modules(role); !slices.Equal(mods, want) || len(creatable) != 0 {
			t.Errorf("%s con la matriz inicial: módulos %v, puede crear %v", role, mods, creatable)
		}
	}
	// Cambia la matriz y cambia el perfil: sin Usuarios el Líder no ofrece
	// crear a nadie.
	grant(t, a, ctx, auth.RoleLider, auth.ModuleUsuarios, false)
	grant(t, a, ctx, auth.RoleSupervisorTienda, auth.ModuleInformes, false)
	if mods, creatable := modules(auth.RoleLider); !slices.Equal(mods, []string{auth.ModuleBusqueda, auth.ModuleInformes, auth.ModuleCatalogos}) || len(creatable) != 0 {
		t.Errorf("Líder tras el cambio: módulos %v, puede crear %v", mods, creatable)
	}
	if mods, _ := modules(auth.RoleSupervisorTienda); !slices.Equal(mods, []string{auth.ModuleBusqueda}) {
		t.Errorf("Supervisor Tienda tras el cambio: módulos %v", mods)
	}
	// Marcarle Usuarios en la base al Supervisor Tienda no cambia su perfil.
	grant(t, a, ctx, auth.RoleSupervisorTienda, auth.ModuleUsuarios, true)
	if mods, creatable := modules(auth.RoleSupervisorTienda); slices.Contains(mods, auth.ModuleUsuarios) || len(creatable) != 0 {
		t.Errorf("Supervisor Tienda con Usuarios forzado en la base: módulos %v, puede crear %v", mods, creatable)
	}
	// Y al Supervisor Call el Administrador se lo puede quitar.
	grant(t, a, ctx, auth.RoleSupervisorCall, auth.ModuleUsuarios, false)
	if mods, creatable := modules(auth.RoleSupervisorCall); slices.Contains(mods, auth.ModuleUsuarios) || len(creatable) != 0 {
		t.Errorf("Supervisor Call sin Usuarios en la matriz: módulos %v, puede crear %v", mods, creatable)
	}
}
