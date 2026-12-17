package main

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
)

// Pruebas del control de accesos centralizado: solo el Administrador, el Líder
// y el Back de Accesos crean y administran usuarios, de cualquier entidad y
// regional; los supervisores y los asesores, a nadie. Y de la entidad y la
// tienda que se le asignan a cada usuario: la entidad Mixto está desactivada
// salvo que se active por configuración.

// operations devuelve los ids de las operaciones Tigo y Coltel del catálogo.
func operations(t *testing.T, a *app, ctx context.Context) (tigo, coltel int64) {
	t.Helper()
	if err := a.pool.QueryRow(ctx, `
		SELECT (SELECT id FROM catalog_items WHERE catalog_type = 'OPERACION' AND code = 'TIGO' AND is_active),
		       (SELECT id FROM catalog_items WHERE catalog_type = 'OPERACION' AND code = 'COLTEL' AND is_active)`).
		Scan(&tigo, &coltel); err != nil {
		t.Fatalf("se necesitan las operaciones TIGO y COLTEL en el catálogo: %v", err)
	}
	return tigo, coltel
}

// callEntities devuelve las entidades de Call Center sembradas: los dos
// aliados (ABAI y Emtelco) y la general (Tigo).
func callEntities(t *testing.T, a *app, ctx context.Context) (abai, emtelco, general int64) {
	t.Helper()
	if err := a.pool.QueryRow(ctx, `
		SELECT (SELECT id FROM catalog_items WHERE catalog_type = 'ENTIDAD' AND code = 'ABAI' AND is_active),
		       (SELECT id FROM catalog_items WHERE catalog_type = 'ENTIDAD' AND code = 'EMTELCO' AND is_active),
		       (SELECT id FROM catalog_items WHERE catalog_type = 'ENTIDAD' AND code = 'TIGO' AND is_active)`).
		Scan(&abai, &emtelco, &general); err != nil {
		t.Fatalf("se necesitan las entidades ABAI, EMTELCO y TIGO en el catálogo: %v", err)
	}
	return abai, emtelco, general
}

// usersAPI llama a la API de usuarios en una prueba y lleva la cuenta de los
// usuarios creados, para borrarlos al terminar.
type usersAPI struct {
	t *testing.T
	f *userFixture
	h http.Handler
}

func newUsersAPI(t *testing.T, a *app, f *userFixture) *usersAPI {
	return &usersAPI{t: t, f: f, h: serve(a)}
}

func (u *usersAPI) cedula() string {
	c := fmt.Sprintf("%d%02d", u.f.base, u.f.next)
	u.f.next++
	return c
}

// create crea un usuario con una cédula válida y los campos de extra. Devuelve
// el código y, si se creó, el usuario; si no, la respuesta de error.
func (u *usersAPI) create(tok, role string, extra map[string]any) (int, map[string]any) {
	u.t.Helper()
	cedula := u.cedula()
	body := map[string]any{"username": cedula, "full_name": "Agente " + u.f.tag + " Alcance", "role": role,
		"email": "agente." + cedula + "@correo.com"}
	// Un usuario de Call Center lleva además su entidad de Call Center. Las
	// pruebas que no hablan de ella usan ABAI; las que sí, la indican en extra.
	if auth.RoleUsesEntidad(role) {
		abai, _, _ := callEntities(u.t, u.f.a, u.f.ctx)
		body["entidad_call_id"] = abai
	}
	for k, v := range extra {
		body[k] = v
	}
	code, out := request(u.t, u.h, tok, http.MethodPost, "/api/users", body)
	if user, ok := out["user"].(map[string]any); ok {
		u.f.ids = append(u.f.ids, int64(user["id"].(float64)))
		return code, user
	}
	return code, out
}

// mustCreate crea un usuario y falla la prueba si no se creó.
func (u *usersAPI) mustCreate(tok, role string, extra map[string]any) (int64, map[string]any) {
	u.t.Helper()
	code, user := u.create(tok, role, extra)
	if code != http.StatusCreated {
		u.t.Fatalf("crear %s con %v: %d %v", role, extra, code, user)
	}
	return int64(user["id"].(float64)), user
}

func (u *usersAPI) patch(tok string, id int64, body map[string]any) (int, map[string]any) {
	u.t.Helper()
	code, out := request(u.t, u.h, tok, http.MethodPatch, fmt.Sprintf("/api/users/%d", id), body)
	if user, ok := out["user"].(map[string]any); ok {
		return code, user
	}
	return code, out
}

func (u *usersAPI) reset(tok string, id int64) (int, map[string]any) {
	u.t.Helper()
	return request(u.t, u.h, tok, http.MethodPost, fmt.Sprintf("/api/users/%d/reset-password", id), nil)
}

// list devuelve, por id, los usuarios de la prueba que ve ese token.
func (u *usersAPI) list(tok string, params url.Values) (map[int64]map[string]any, map[string]any) {
	u.t.Helper()
	if params == nil {
		params = url.Values{}
	}
	params.Set("q", u.f.tag)
	params.Set("page_size", "100")
	code, out := request(u.t, u.h, tok, http.MethodGet, "/api/users?"+params.Encode(), nil)
	if code != http.StatusOK {
		u.t.Fatalf("listar usuarios: %d %v", code, out)
	}
	got := map[int64]map[string]any{}
	for _, raw := range out["users"].([]any) {
		user := raw.(map[string]any)
		got[int64(user["id"].(float64))] = user
	}
	return got, out
}

// fieldError devuelve el error de un campo en una respuesta 422.
func fieldError(out map[string]any, field string) string {
	e, _ := out["error"].(map[string]any)
	fields, _ := e["fields"].(map[string]any)
	msg, _ := fields[field].(string)
	return msg
}

// entidadOf lee de la base la entidad guardada de un usuario.
func entidadOf(t *testing.T, a *app, ctx context.Context, id int64) *int64 {
	t.Helper()
	var entidad *int64
	if err := a.pool.QueryRow(ctx, `SELECT entidad_id FROM users WHERE id = $1::bigint`, id).Scan(&entidad); err != nil {
		t.Fatal(err)
	}
	return entidad
}

// tiendaOf lee de la base la tienda guardada de un usuario.
func tiendaOf(t *testing.T, a *app, ctx context.Context, id int64) *int64 {
	t.Helper()
	var tienda *int64
	if err := a.pool.QueryRow(ctx, `SELECT tienda_id FROM users WHERE id = $1::bigint`, id).Scan(&tienda); err != nil {
		t.Fatal(err)
	}
	return tienda
}

func isID(v *int64, want int64) bool { return v != nil && *v == want }

// operativos son los roles que administran el Líder y el Back de Accesos.
var operativos = []string{auth.RoleSupervisorCall, auth.RoleSupervisorTienda, auth.RoleAsesorCall, auth.RoleAsesorTienda}

// El Supervisor Tienda y los asesores no ven, crean, editan, activan,
// desactivan ni restablecen a nadie, ni siquiera a los de su propia entidad o
// regional. Todo responde 403 aunque llamen a la API directamente, aunque la
// matriz guardada todavía les marque el módulo Usuarios (una base que viene de
// la versión anterior) y aunque Mixto esté activado. (El Supervisor Call sí
// administra a los asesores de su entidad: ver
// TestSupervisorCallSoloAdministraLosAsesoresDeSuEntidad.)
func TestSupervisorTiendaYAsesoresNoAdministranUsuarios(t *testing.T) {
	a, ctx, f := permissionsFixture(t)
	api := newUsersAPI(t, a, f)
	tigo, coltel := operations(t, a, ctx)
	_, tiendas := f.regional("Centralizado", 2)
	for _, role := range operativos {
		grant(t, a, ctx, role, auth.ModuleUsuarios, true)
	}

	actores := map[string]string{}
	_, actores[auth.RoleSupervisorTienda] = f.addStore("Supervisor "+f.tag+" Tienda Uno", auth.RoleSupervisorTienda, tiendas[0])
	_, actores[auth.RoleAsesorCall] = f.addCall("Asesor "+f.tag+" Call Tigo", auth.RoleAsesorCall, &tigo)
	_, actores[auth.RoleAsesorTienda] = f.addStore("Asesor "+f.tag+" Tienda Uno", auth.RoleAsesorTienda, tiendas[0])
	// A quién intentan administrar: los de su misma entidad y su misma tienda
	// (los que antes sí administraba un supervisor) y los de otras.
	victimas := map[string]int64{}
	victimas["un asesor de su entidad"], _ = f.addCall("Agente "+f.tag+" Tigo", auth.RoleAsesorCall, &tigo)
	victimas["un asesor de otra entidad"], _ = f.addCall("Agente "+f.tag+" Coltel", auth.RoleAsesorCall, &coltel)
	victimas["un asesor de su tienda"], _ = f.addStore("Agente "+f.tag+" Tienda Uno", auth.RoleAsesorTienda, tiendas[0])
	victimas["un asesor de otra tienda de su regional"], _ = f.addStore("Agente "+f.tag+" Tienda Dos", auth.RoleAsesorTienda, tiendas[1])
	victimas["un supervisor"], _ = f.addCall("Agente "+f.tag+" Supervisor", auth.RoleSupervisorCall, &coltel)

	// estado retrata a todos los usuarios de la prueba: cuántos son y cada dato
	// que un intento exitoso cambiaría, incluida la contraseña.
	estado := func() string {
		t.Helper()
		var retrato string
		if err := a.pool.QueryRow(ctx, `
			SELECT COALESCE(string_agg(concat_ws('|', id, full_name, role, is_active, must_change_password,
			                                     entidad_id, tienda_id, password_hash), ';' ORDER BY id), '')
			  FROM users WHERE full_name LIKE '%' || $1 || '%'`, f.tag).Scan(&retrato); err != nil {
			t.Fatal(err)
		}
		return retrato
	}
	antes := estado()

	intentar := func(t *testing.T, cuando string) {
		for role, tok := range actores {
			if code, out := request(t, api.h, tok, http.MethodGet, "/api/users?q="+f.tag, nil); code != http.StatusForbidden || errorCode(out) != "forbidden" {
				t.Errorf("%s, %s: listar usuarios debía responder 403: %d %v", cuando, role, code, out)
			}
			for _, target := range auth.AllRoles {
				for nombre, extra := range map[string]map[string]any{
					"con entidad": {"entidad_id": tigo}, "con tienda": {"tienda_id": tiendas[0]}, "sin más datos": nil,
				} {
					if code, out := api.create(tok, target, extra); code != http.StatusForbidden || errorCode(out) != "forbidden" {
						t.Errorf("%s, %s: crear un %s %s debía responder 403: %d %v", cuando, role, target, nombre, code, out)
					}
				}
			}
			for nombre, id := range victimas {
				for accion, body := range map[string]map[string]any{
					"editar":             {"full_name": "Agente " + f.tag + " Cambiado"},
					"desactivar":         {"is_active": false},
					"activar":            {"is_active": true},
					"cambiar de entidad": {"entidad_id": coltel},
					"cambiar de tienda":  {"tienda_id": tiendas[1]},
				} {
					if code, out := api.patch(tok, id, body); code != http.StatusForbidden {
						t.Errorf("%s, %s: %s a %s debía responder 403: %d %v", cuando, role, accion, nombre, code, out)
					}
				}
				if code, out := api.reset(tok, id); code != http.StatusForbidden {
					t.Errorf("%s, %s: restablecer la contraseña de %s debía responder 403: %d %v", cuando, role, nombre, code, out)
				}
			}
			// El perfil tampoco le ofrece el módulo ni roles para crear.
			code, me := request(t, api.h, tok, http.MethodGet, "/api/auth/me", nil)
			if code != http.StatusOK || len(me["creatable_roles"].([]any)) != 0 || slices.Contains(me["modules"].([]any), any(auth.ModuleUsuarios)) {
				t.Errorf("%s, %s: el perfil no debía ofrecer Usuarios: %d %v", cuando, role, code, me)
			}
		}
	}
	intentar(t, "con Usuarios marcado en la matriz guardada")
	a.mixto = true
	intentar(t, "con Mixto activado")
	a.mixto = false

	if despues := estado(); despues != antes {
		t.Fatalf("los intentos rechazados no debían crear ni cambiar a nadie:\nantes:   %s\ndespués: %s", antes, despues)
	}
}

// El Líder y el Back de Accesos administran a los supervisores y a los
// asesores de todas las entidades y regionales: los ven, los editan, los
// pasan de una entidad o de una regional a otra, los activan, los desactivan
// y les restablecen la contraseña. No ven ni tocan a un Administrador, a un
// Líder ni a un Back de Accesos, ni a sí mismos.
func TestLiderYBackAdministranTodasLasEntidadesYRegionales(t *testing.T) {
	for _, actor := range []string{auth.RoleLider, auth.RoleBack} {
		t.Run(actor, func(t *testing.T) {
			a, ctx, f := permissionsFixture(t)
			api := newUsersAPI(t, a, f)
			tigo, coltel := operations(t, a, ctx)
			norte, tiendasNorte := f.regional("Norte", 1)
			sur, tiendasSur := f.regional("Sur", 1)
			yo, tok := f.addCall("Accesos "+f.tag+" Actor", actor, nil)

			suyos := map[string]int64{}
			suyos["un asesor de Tigo"], _ = f.addCall("Agente "+f.tag+" Tigo", auth.RoleAsesorCall, &tigo)
			suyos["un asesor de Coltel"], _ = f.addCall("Agente "+f.tag+" Coltel", auth.RoleAsesorCall, &coltel)
			suyos["un asesor sin entidad"], _ = f.addCall("Agente "+f.tag+" Sin Entidad", auth.RoleAsesorCall, nil)
			suyos["un supervisor de Coltel"], _ = f.addCall("Agente "+f.tag+" Supervisor Coltel", auth.RoleSupervisorCall, &coltel)
			suyos["un asesor del Norte"], _ = f.addStore("Agente "+f.tag+" Norte", auth.RoleAsesorTienda, tiendasNorte[0])
			suyos["un supervisor del Sur"], _ = f.addStore("Agente "+f.tag+" Supervisor Sur", auth.RoleSupervisorTienda, tiendasSur[0])
			ajenos := map[string]int64{"él mismo": yo}
			ajenos["un Administrador"], _ = f.addCall("Agente "+f.tag+" Administrador", auth.RoleAdministrador, nil)
			ajenos["un Líder"], _ = f.addCall("Agente "+f.tag+" Lider", auth.RoleLider, nil)
			ajenos["un Back de Accesos"], _ = f.addCall("Agente "+f.tag+" Back", auth.RoleBack, nil)

			// Ver: a todos los supervisores y asesores, de cualquier entidad y
			// regional, sin aviso. A nadie más, con ningún filtro.
			visibles, out := api.list(tok, nil)
			if len(visibles) != len(suyos) || out["aviso"] != nil {
				t.Fatalf("debía ver a los %d supervisores y asesores de la prueba: %d %v", len(suyos), len(visibles), out)
			}
			for nombre, id := range suyos {
				if visibles[id] == nil {
					t.Errorf("no vio a %s", nombre)
				}
			}
			for _, role := range []string{auth.RoleAdministrador, auth.RoleLider, auth.RoleBack, "DUEÑO"} {
				if got, _ := api.list(tok, url.Values{"role": {role}}); len(got) != 0 {
					t.Errorf("el filtro por rol %s no debía mostrar a nadie: %v", role, got)
				}
			}
			if got, _ := api.list(tok, url.Values{"entidad": {fmt.Sprint(coltel)}}); len(got) != 2 {
				t.Errorf("el filtro por entidad debía traer a los 2 de Coltel: %d", len(got))
			}

			// Administrar a cualquiera de ellos.
			for nombre, id := range suyos {
				if code, user := api.patch(tok, id, map[string]any{"full_name": "Agente " + f.tag + " Renombrado"}); code != http.StatusOK ||
					!strings.Contains(user["full_name"].(string), "Renombrado") {
					t.Errorf("editar a %s: %d %v", nombre, code, user)
				}
				if code, user := api.patch(tok, id, map[string]any{"is_active": false}); code != http.StatusOK || user["is_active"] != false {
					t.Errorf("desactivar a %s: %d %v", nombre, code, user)
				}
				if code, user := api.patch(tok, id, map[string]any{"is_active": true}); code != http.StatusOK || user["is_active"] != true {
					t.Errorf("activar a %s: %d %v", nombre, code, user)
				}
				if code, out := api.reset(tok, id); code != http.StatusOK || out["temporary_password"] == "" {
					t.Errorf("restablecer la contraseña de %s: %d %v", nombre, code, out)
				}
			}
			// Pasarlos de una entidad a otra y de una regional a otra.
			if code, user := api.patch(tok, suyos["un asesor de Tigo"], map[string]any{"entidad_id": coltel}); code != http.StatusOK || user["entidad"] != "Coltel" {
				t.Errorf("pasar al asesor de Tigo a Coltel: %d %v", code, user)
			}
			if code, user := api.patch(tok, suyos["un asesor sin entidad"], map[string]any{"entidad_id": tigo}); code != http.StatusOK || user["entidad"] != "Tigo" {
				t.Errorf("asignarle Tigo al asesor sin entidad: %d %v", code, user)
			}
			if code, user := api.patch(tok, suyos["un asesor del Norte"], map[string]any{"regional_id": sur, "tienda_id": tiendasSur[0]}); code != http.StatusOK ||
				user["regional_id"] != float64(sur) {
				t.Errorf("pasar al asesor del Norte al Sur: %d %v", code, user)
			}
			if code, user := api.patch(tok, suyos["un supervisor del Sur"], map[string]any{"tienda_id": tiendasNorte[0]}); code != http.StatusOK ||
				user["regional_id"] != float64(norte) {
				t.Errorf("pasar al supervisor del Sur al Norte: %d %v", code, user)
			}

			// A un Administrador, a un Líder, a otro Back de Accesos y a sí mismo: 403.
			for nombre, id := range ajenos {
				for accion, body := range map[string]map[string]any{
					"editar": {"full_name": "Agente " + f.tag + " Cambiado"}, "desactivar": {"is_active": false},
				} {
					if code, out := api.patch(tok, id, body); code != http.StatusForbidden || errorCode(out) != "forbidden" {
						t.Errorf("%s a %s debía responder 403: %d %v", accion, nombre, code, out)
					}
				}
				if code, out := api.reset(tok, id); code != http.StatusForbidden {
					t.Errorf("restablecer la contraseña de %s debía responder 403: %d %v", nombre, code, out)
				}
			}
			var cambiados int
			ids := make([]int64, 0, len(ajenos))
			for _, id := range ajenos {
				ids = append(ids, id)
			}
			if err := a.pool.QueryRow(ctx, `
				SELECT count(*) FROM users
				 WHERE id = ANY($1::bigint[]) AND (NOT is_active OR full_name LIKE '%Cambiado%' OR must_change_password)`,
				ids).Scan(&cambiados); err != nil {
				t.Fatal(err)
			}
			if cambiados != 0 {
				t.Fatalf("los intentos rechazados no debían cambiar nada: %d usuarios cambiados", cambiados)
			}
			// Un usuario que no existe: 404.
			if code, _ := api.patch(tok, 1<<60, map[string]any{"is_active": false}); code != http.StatusNotFound {
				t.Errorf("editar un usuario que no existe debía responder 404: %d", code)
			}
		})
	}
}

// Solo el Administrador crea y administra a quienes administran usuarios: a
// otro Administrador, a un Líder y a un Back de Accesos, que no llevan
// entidad ni tienda.
func TestSoloElAdministradorCreaAQuienesAdministranUsuarios(t *testing.T) {
	a, ctx, f := permissionsFixture(t)
	api := newUsersAPI(t, a, f)
	tigo, _ := operations(t, a, ctx)
	_, admin := f.addCall("Administrador "+f.tag, auth.RoleAdministrador, nil)
	_, lider := f.addCall("Lider "+f.tag, auth.RoleLider, nil)
	_, back := f.addCall("Back "+f.tag, auth.RoleBack, nil)

	for _, role := range []string{auth.RoleAdministrador, auth.RoleLider, auth.RoleBack} {
		for nombre, tok := range map[string]string{"el Líder": lider, "el Back de Accesos": back} {
			if code, out := api.create(tok, role, nil); code != http.StatusForbidden || errorCode(out) != "forbidden_role" {
				t.Errorf("%s no debía crear un %s: %d %v", nombre, role, code, out)
			}
		}
		id, user := api.mustCreate(admin, role, nil)
		if user["role"] != role || user["entidad_id"] != nil || user["tienda_id"] != nil || user["must_change_password"] != true {
			t.Errorf("%s creado por el Administrador: %v", role, user)
		}
		// No llevan entidad ni tienda.
		if code, out := api.create(admin, role, map[string]any{"entidad_id": tigo}); code != http.StatusUnprocessableEntity || fieldError(out, "entidad_id") == "" {
			t.Errorf("un %s no lleva entidad: %d %v", role, code, out)
		}
		if code, user := api.patch(admin, id, map[string]any{"is_active": false}); code != http.StatusOK || user["is_active"] != false {
			t.Errorf("el Administrador debía poder desactivar a un %s: %d %v", role, code, user)
		}
		if code, out := api.reset(admin, id); code != http.StatusOK {
			t.Errorf("el Administrador debía poder restablecer a un %s: %d %v", role, code, out)
		}
	}
	// Un rol que no existe no se crea, lo pida quien lo pida.
	for nombre, tok := range map[string]string{"el Administrador": admin, "el Líder": lider, "el Back de Accesos": back} {
		if code, out := api.create(tok, "DUEÑO", nil); code != http.StatusForbidden || errorCode(out) != "forbidden_role" {
			t.Errorf("%s no debía crear un rol inventado: %d %v", nombre, code, out)
		}
	}
}

// Quien administra accesos (el Líder o el Back de Accesos) crea supervisores
// eligiendo su entidad (Supervisor Call) o su regional y tienda (Supervisor
// Tienda). Mixto no aparece ni se puede asignar mientras esté desactivado.
func TestLiderYBackEligenEntidadYRegional(t *testing.T) {
	for _, actor := range []string{auth.RoleLider, auth.RoleBack} {
		t.Run(actor, func(t *testing.T) { eligeEntidadYRegional(t, actor) })
	}
}

func eligeEntidadYRegional(t *testing.T, actor string) {
	a, ctx, f := permissionsFixture(t)
	api := newUsersAPI(t, a, f)
	tigo, coltel := operations(t, a, ctx)
	norte, tiendasNorte := f.regional("Norte", 2)
	sur, tiendasSur := f.regional("Sur", 1)
	_, lider := f.addCall("Accesos "+f.tag, actor, nil)
	_, admin := f.addCall("Administrador "+f.tag, auth.RoleAdministrador, nil)

	// Supervisor Call: con la entidad que elija.
	supTigo, user := api.mustCreate(lider, auth.RoleSupervisorCall, map[string]any{"entidad_id": tigo})
	if user["entidad"] != "Tigo" || user["tienda_id"] != nil {
		t.Fatalf("Supervisor Call de Tigo: %v", user)
	}
	if _, user := api.mustCreate(lider, auth.RoleSupervisorCall, map[string]any{"entidad_id": coltel}); user["entidad"] != "Coltel" {
		t.Fatalf("Supervisor Call de Coltel: %v", user)
	}
	asesor, _ := api.mustCreate(lider, auth.RoleAsesorCall, map[string]any{"entidad_id": coltel})

	// Mixto desactivado: un usuario de Call Center no se crea sin entidad ni se
	// deja sin ella.
	for _, role := range []string{auth.RoleSupervisorCall, auth.RoleAsesorCall} {
		for _, tok := range []string{lider, admin} {
			if code, out := api.create(tok, role, nil); code != http.StatusUnprocessableEntity || fieldError(out, "entidad_id") == "" {
				t.Errorf("crear un %s sin entidad debía pedirla: %d %v", role, code, out)
			}
		}
	}
	if code, out := api.patch(lider, asesor, map[string]any{"entidad_id": nil}); code != http.StatusUnprocessableEntity || fieldError(out, "entidad_id") == "" {
		t.Fatalf("pasar a Mixto debía rechazarse con Mixto desactivado: %d %v", code, out)
	}
	if got := entidadOf(t, a, ctx, asesor); !isID(got, coltel) {
		t.Fatalf("el asesor debía seguir en Coltel: %v", got)
	}
	// La entidad debe ser una operación del catálogo activo.
	for _, bad := range []int64{tiendasNorte[0], 1 << 60} {
		if code, out := api.create(lider, auth.RoleAsesorCall, map[string]any{"entidad_id": bad}); code != http.StatusUnprocessableEntity || fieldError(out, "entidad_id") == "" {
			t.Errorf("la entidad %d debía rechazarse: %d %v", bad, code, out)
		}
		if code, out := api.patch(lider, asesor, map[string]any{"entidad_id": bad}); code != http.StatusUnprocessableEntity {
			t.Errorf("editar con la entidad %d debía rechazarse: %d %v", bad, code, out)
		}
	}
	// Cambiarla sí, y editar otro dato sin enviarla no la toca.
	if code, user := api.patch(lider, asesor, map[string]any{"entidad_id": tigo}); code != http.StatusOK || user["entidad"] != "Tigo" {
		t.Fatalf("pasar al asesor a Tigo: %d %v", code, user)
	}
	if code, user := api.patch(lider, asesor, map[string]any{"full_name": "Agente " + f.tag + " Dos"}); code != http.StatusOK || user["entidad"] != "Tigo" {
		t.Fatalf("editar el nombre no debía cambiar la entidad: %d %v", code, user)
	}
	if code, user := api.patch(lider, supTigo, map[string]any{"entidad_id": coltel}); code != http.StatusOK || user["entidad"] != "Coltel" {
		t.Fatalf("pasar al Supervisor Call a Coltel: %d %v", code, user)
	}

	// Supervisor Tienda: con la tienda que elija, que fija la regional.
	supNorte, user := api.mustCreate(lider, auth.RoleSupervisorTienda, map[string]any{"regional_id": norte, "tienda_id": tiendasNorte[1]})
	if user["regional_id"] != float64(norte) || user["tienda_id"] != float64(tiendasNorte[1]) || user["entidad_id"] != nil {
		t.Fatalf("Supervisor Tienda del Norte: %v", user)
	}
	// Con solo la regional, si tiene una única tienda, queda en esa.
	if _, user := api.mustCreate(lider, auth.RoleSupervisorTienda, map[string]any{"regional_id": sur}); user["tienda_id"] != float64(tiendasSur[0]) {
		t.Fatalf("Supervisor Tienda del Sur, solo con la regional: %v", user)
	}
	for name, body := range map[string]map[string]any{
		"sin tienda ni regional":              nil,
		"una regional con varias tiendas":     {"regional_id": norte},
		"una tienda que no es de la regional": {"regional_id": norte, "tienda_id": tiendasSur[0]},
		"una tienda que no existe":            {"tienda_id": int64(1) << 60},
		"una operación en vez de la tienda":   {"tienda_id": tigo},
	} {
		if code, out := api.create(lider, auth.RoleSupervisorTienda, body); code != http.StatusUnprocessableEntity || fieldError(out, "tienda_id") == "" {
			t.Errorf("Supervisor Tienda con %s debía rechazarse en el campo tienda: %d %v", name, code, out)
		}
	}
	if code, user := api.patch(lider, supNorte, map[string]any{"regional_id": sur, "tienda_id": tiendasSur[0]}); code != http.StatusOK || user["regional_id"] != float64(sur) {
		t.Fatalf("pasar al Supervisor Tienda a otra regional: %d %v", code, user)
	}
	// Moverlo a una tienda que no es de la regional pedida no pasa, y sigue donde estaba.
	if code, out := api.patch(lider, supNorte, map[string]any{"regional_id": norte, "tienda_id": tiendasSur[0]}); code != http.StatusUnprocessableEntity || fieldError(out, "tienda_id") == "" {
		t.Fatalf("una tienda que no es de la regional debía rechazarse al editar: %d %v", code, out)
	}
	if got := tiendaOf(t, a, ctx, supNorte); !isID(got, tiendasSur[0]) {
		t.Fatalf("el supervisor debía seguir en su tienda: %v", got)
	}
	// La entidad solo aplica a Call Center.
	for _, role := range []string{auth.RoleSupervisorTienda, auth.RoleAsesorTienda} {
		if code, out := api.create(lider, role, map[string]any{"tienda_id": tiendasNorte[0], "entidad_id": tigo}); code != http.StatusUnprocessableEntity || fieldError(out, "entidad_id") == "" {
			t.Errorf("un %s no lleva entidad: %d %v", role, code, out)
		}
	}
	if _, user := api.mustCreate(lider, auth.RoleAsesorTienda, map[string]any{"tienda_id": tiendasNorte[0]}); user["entidad_id"] != nil {
		t.Fatalf("un asesor de tienda no lleva entidad: %v", user)
	}
	// Quien administra accesos no crea a nadie de su nivel o superior.
	for _, role := range []string{auth.RoleLider, auth.RoleBack, auth.RoleAdministrador} {
		if code, out := api.create(lider, role, nil); code != http.StatusForbidden || errorCode(out) != "forbidden_role" {
			t.Errorf("un %s no debía crear un %s: %d %v", actor, role, code, out)
		}
	}

	// Con Mixto activado por configuración vuelve a poderse asignar.
	a.mixto = true
	mixto, user := api.mustCreate(lider, auth.RoleAsesorCall, nil)
	if user["entidad_id"] != nil || user["entidad"] != nil {
		t.Fatalf("con Mixto activado, sin entidad queda en Mixto: %v", user)
	}
	if code, user := api.patch(lider, asesor, map[string]any{"entidad_id": nil}); code != http.StatusOK || user["entidad_id"] != nil {
		t.Fatalf("con Mixto activado se puede pasar a Mixto: %d %v", code, user)
	}
	a.mixto = false
	// Al desactivarlo de nuevo los datos se conservan: quien administra accesos
	// los encuentra con el filtro de los que siguen sin entidad, para reasignarlos.
	pendientes, _ := api.list(lider, url.Values{"entidad": {entidadMixto}})
	if len(pendientes) != 2 || pendientes[mixto] == nil || pendientes[asesor] == nil {
		t.Fatalf("el filtro de los que siguen sin entidad debía traer a los dos asesores: %v", pendientes)
	}
	if code, user := api.patch(lider, mixto, map[string]any{"entidad_id": tigo}); code != http.StatusOK || user["entidad"] != "Tigo" {
		t.Fatalf("reasignar a Tigo a un asesor que seguía en Mixto: %d %v", code, user)
	}
	// Editar otro dato de quien sigue sin entidad no obliga a asignarla ya.
	if code, user := api.patch(lider, asesor, map[string]any{"full_name": "Agente " + f.tag + " Pendiente"}); code != http.StatusOK || user["entidad_id"] != nil {
		t.Fatalf("editar el nombre de un asesor sin entidad: %d %v", code, user)
	}

	// La columna no tiene valor por defecto: la actualización no le asigna
	// entidad a nadie por su cuenta.
	var def *string
	if err := a.pool.QueryRow(ctx, `
		SELECT column_default FROM information_schema.columns
		 WHERE table_schema = current_schema() AND table_name = 'users' AND column_name = 'entidad_id'`).Scan(&def); err != nil || def != nil {
		t.Fatalf("entidad_id no debía tener valor por defecto: %v %v", def, err)
	}
}

// El perfil le dice a la interfaz el alcance del usuario: su entidad, su
// regional y si Mixto se puede ofrecer.
func TestPerfilTraeElAlcance(t *testing.T) {
	a, ctx, f := permissionsFixture(t)
	h := serve(a)
	tigo, _ := operations(t, a, ctx)
	regional, tiendas := f.regional("Perfil", 1)
	_, supCall := f.addCall("Supervisor "+f.tag+" Call", auth.RoleSupervisorCall, &tigo)
	_, supTienda := f.addStore("Supervisor "+f.tag+" Tienda", auth.RoleSupervisorTienda, tiendas[0])

	code, me := request(t, h, supCall, http.MethodGet, "/api/auth/me", nil)
	if code != http.StatusOK || me["entidad_id"] != float64(tigo) || me["entidad"] != "Tigo" || me["mixto_enabled"] != false ||
		me["regional_id"] != nil {
		t.Fatalf("perfil del Supervisor Call: %d %v", code, me)
	}
	code, me = request(t, h, supTienda, http.MethodGet, "/api/auth/me", nil)
	if code != http.StatusOK || me["regional_id"] != float64(regional) || me["tienda_id"] != float64(tiendas[0]) ||
		!strings.HasPrefix(me["regional"].(string), "Regional Perfil") || me["entidad_id"] != nil {
		t.Fatalf("perfil del Supervisor Tienda: %d %v", code, me)
	}
	a.mixto = true
	defer func() { a.mixto = false }()
	if _, me := request(t, h, supCall, http.MethodGet, "/api/auth/me", nil); me["mixto_enabled"] != true {
		t.Fatalf("el perfil debía decir que Mixto está activado: %v", me)
	}
}
