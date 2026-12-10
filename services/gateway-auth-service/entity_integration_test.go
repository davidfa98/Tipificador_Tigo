package main

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
)

// Pruebas del alcance al crear y administrar usuarios: cada supervisor solo
// alcanza a los de su entidad (Call Center) o de su regional (tienda), y la
// entidad Mixto está desactivada salvo que se active por configuración.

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
	body := map[string]any{"username": u.cedula(), "full_name": "Agente " + u.f.tag + " Alcance", "role": role}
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

// Un Supervisor Call crea únicamente Asesores Call Center y solo de su misma
// entidad, que se asigna sola. Solo ve, edita, activa, desactiva o restablece
// a los de su entidad. Todo intento fuera de ella responde 403, aunque la
// petición venga manipulada. Se prueba igual para Tigo que para Coltel.
func TestSupervisorCallSoloAdministraSuEntidad(t *testing.T) {
	a, ctx, f := permissionsFixture(t)
	api := newUsersAPI(t, a, f)
	tigo, coltel := operations(t, a, ctx)
	tienda := anyStore(t, a, ctx)
	_, coordinador := f.addCall("Coordinador "+f.tag, auth.RoleCoordinador, nil)

	entidades := map[string]int64{"Tigo": tigo, "Coltel": coltel}
	supervisores := map[string]string{}
	asesores := map[string]int64{}
	for name, id := range entidades {
		_, supervisores[name] = f.addCall("Supervisor "+f.tag+" "+name, auth.RoleSupervisorCall, &id)
		asesores[name], _ = f.addCall("Asesor "+f.tag+" Previo "+name, auth.RoleAsesorCall, &id)
	}
	sinEntidad, _ := f.addCall("Asesor "+f.tag+" Sin Entidad", auth.RoleAsesorCall, nil)
	deTienda, _ := f.addStore("Asesor "+f.tag+" De Tienda", auth.RoleAsesorTienda, *tienda)

	for propia, otra := range map[string]string{"Tigo": "Coltel", "Coltel": "Tigo"} {
		t.Run("Supervisor Call "+propia, func(t *testing.T) {
			api := &usersAPI{t: t, f: f, h: api.h}
			sup, mia, ajena := supervisores[propia], entidades[propia], entidades[otra]

			// Crear: la entidad se asigna sola, se envíe o no.
			id, user := api.mustCreate(sup, auth.RoleAsesorCall, nil)
			if user["entidad_id"] != float64(mia) || user["entidad"] != propia {
				t.Fatalf("la entidad debía asignarse sola a %s: %v", propia, user)
			}
			if _, user := api.mustCreate(sup, auth.RoleAsesorCall, map[string]any{"entidad_id": mia}); user["entidad"] != propia {
				t.Fatalf("crear con su propia entidad: %v", user)
			}
			// Crear en otra entidad: 403, y no se crea nada.
			for name, body := range map[string]map[string]any{
				"otra entidad":                    {"entidad_id": ajena},
				"otra entidad y cédula inválida":  {"entidad_id": ajena, "username": "no-es-cedula"},
				"una entidad que no existe":       {"entidad_id": int64(1) << 60},
				"una tienda en vez de la entidad": {"entidad_id": *tienda},
			} {
				code, out := api.create(sup, auth.RoleAsesorCall, body)
				if code != http.StatusForbidden || errorCode(out) != "forbidden_scope" {
					t.Errorf("crear con %s debía responder 403 forbidden_scope: %d %v", name, code, out)
				}
			}
			// Crear otro rol: 403, con cualquier entidad.
			for _, role := range []string{auth.RoleAsesorTienda, auth.RoleSupervisorCall, auth.RoleSupervisorTienda,
				auth.RoleCoordinador, auth.RoleAdministrador} {
				code, out := api.create(sup, role, map[string]any{"entidad_id": mia, "tienda_id": *tienda})
				if code != http.StatusForbidden || errorCode(out) != "forbidden_role" {
					t.Errorf("crear un %s debía responder 403 forbidden_role: %d %v", role, code, out)
				}
			}

			// Ver: solo los asesores de Call Center de su entidad.
			visibles, _ := api.list(sup, nil)
			if len(visibles) != 3 {
				t.Errorf("debía ver 3 asesores de %s (el previo y los dos creados): %d", propia, len(visibles))
			}
			for _, u := range visibles {
				if u["role"] != auth.RoleAsesorCall || u["entidad_id"] != float64(mia) {
					t.Errorf("vio un usuario fuera de su alcance: %v", u)
				}
			}
			for _, params := range []url.Values{
				{"entidad": {fmt.Sprint(ajena)}}, {"entidad": {entidadMixto}}, {"role": {auth.RoleAsesorTienda}},
				{"role": {auth.RoleSupervisorCall}},
			} {
				if got, _ := api.list(sup, params); len(got) != 0 {
					t.Errorf("el filtro %v no debía sacar a nadie de fuera de su alcance: %v", params, got)
				}
			}

			// Editar, activar, desactivar y restablecer a los suyos: sí.
			if code, user := api.patch(sup, id, map[string]any{"full_name": "Agente " + f.tag + " Renombrado"}); code != http.StatusOK ||
				!strings.Contains(user["full_name"].(string), "Renombrado") || user["entidad_id"] != float64(mia) {
				t.Fatalf("editar a un asesor propio: %d %v", code, user)
			}
			if code, user := api.patch(sup, id, map[string]any{"is_active": false}); code != http.StatusOK || user["is_active"] != false {
				t.Fatalf("desactivar a un asesor propio: %d %v", code, user)
			}
			if code, user := api.patch(sup, id, map[string]any{"is_active": true, "entidad_id": mia}); code != http.StatusOK || user["is_active"] != true {
				t.Fatalf("activar a un asesor propio: %d %v", code, user)
			}
			if code, out := api.reset(sup, id); code != http.StatusOK || out["temporary_password"] == "" {
				t.Fatalf("restablecer la contraseña de un asesor propio: %d %v", code, out)
			}
			// Sacarlo de su entidad: 403, y sigue donde estaba.
			for name, body := range map[string]map[string]any{
				"pasarlo a otra entidad":                {"entidad_id": ajena},
				"dejarlo sin entidad":                   {"entidad_id": nil},
				"pasarlo a otra entidad y renombrarlo":  {"entidad_id": ajena, "full_name": "Agente " + f.tag + " Movido"},
				"pasarlo a otra con un nombre inválido": {"entidad_id": ajena, "full_name": "x"},
			} {
				code, out := api.patch(sup, id, body)
				if code != http.StatusForbidden || errorCode(out) != "forbidden_scope" {
					t.Errorf("%s debía responder 403 forbidden_scope: %d %v", name, code, out)
				}
			}
			if got := entidadOf(t, a, ctx, id); !isID(got, mia) {
				t.Fatalf("el asesor debía seguir en %s: %v", propia, got)
			}

			// A los de fuera no los ve, edita, activa, desactiva ni restablece.
			for name, target := range map[string]int64{
				"un asesor de " + otra: asesores[otra], "un asesor sin entidad": sinEntidad, "un asesor de tienda": deTienda,
			} {
				for accion, body := range map[string]map[string]any{
					"editar":     {"full_name": "Agente " + f.tag + " Ajeno"},
					"desactivar": {"is_active": false},
					"activar":    {"is_active": true},
					"traerlo":    {"entidad_id": mia},
				} {
					if code, out := api.patch(sup, target, body); code != http.StatusForbidden {
						t.Errorf("%s a %s debía responder 403: %d %v", accion, name, code, out)
					}
				}
				if code, out := api.reset(sup, target); code != http.StatusForbidden {
					t.Errorf("restablecer la contraseña de %s debía responder 403: %d %v", name, code, out)
				}
			}
			var cambiados int
			if err := a.pool.QueryRow(ctx, `
				SELECT count(*) FROM users
				 WHERE id = ANY($1::bigint[]) AND (NOT is_active OR full_name LIKE '%Ajeno%' OR must_change_password)`,
				[]int64{asesores[otra], sinEntidad, deTienda}).Scan(&cambiados); err != nil {
				t.Fatal(err)
			}
			if cambiados != 0 {
				t.Fatalf("los intentos rechazados no debían cambiar nada: %d usuarios cambiados", cambiados)
			}
			if got := entidadOf(t, a, ctx, asesores[otra]); !isID(got, ajena) {
				t.Fatalf("el asesor de %s debía seguir en su entidad: %v", otra, got)
			}
			if got := entidadOf(t, a, ctx, sinEntidad); got != nil {
				t.Fatalf("el asesor sin entidad no debía quedar asignado por un supervisor: %v", *got)
			}
		})
	}

	// El Coordinador sí pasa a un asesor de una entidad a otra, y el cambio
	// mueve de inmediato quién lo administra.
	if code, user := api.patch(coordinador, asesores["Tigo"], map[string]any{"entidad_id": coltel}); code != http.StatusOK || user["entidad"] != "Coltel" {
		t.Fatalf("el Coordinador debía poder pasar al asesor a Coltel: %d %v", code, user)
	}
	if code, _ := api.patch(supervisores["Tigo"], asesores["Tigo"], map[string]any{"is_active": false}); code != http.StatusForbidden {
		t.Fatalf("el Supervisor de Tigo ya no debía administrar al asesor que pasó a Coltel: %d", code)
	}
	if code, _ := api.patch(supervisores["Coltel"], asesores["Tigo"], map[string]any{"is_active": true}); code != http.StatusOK {
		t.Fatalf("el Supervisor de Coltel debía administrar al asesor que llegó a Coltel: %d", code)
	}
}

// Un Supervisor Tienda crea únicamente Asesores Tienda y solo de su misma
// regional, que se asigna sola. Solo ve y administra a los de su regional.
// Todo intento fuera de ella responde 403.
func TestSupervisorTiendaSoloAdministraSuRegional(t *testing.T) {
	a, ctx, f := permissionsFixture(t)
	api := newUsersAPI(t, a, f)
	tigo, _ := operations(t, a, ctx)
	// Dos regionales de prueba: Norte con dos tiendas y Sur con una.
	norte, tiendasNorte := f.regional("Norte", 2)
	sur, tiendasSur := f.regional("Sur", 1)
	_, supNorte := f.addStore("Supervisor "+f.tag+" Norte", auth.RoleSupervisorTienda, tiendasNorte[0])
	_, supSur := f.addStore("Supervisor "+f.tag+" Sur", auth.RoleSupervisorTienda, tiendasSur[0])
	asesorNorte, _ := f.addStore("Asesor "+f.tag+" Previo Norte", auth.RoleAsesorTienda, tiendasNorte[1])
	asesorSur, _ := f.addStore("Asesor "+f.tag+" Previo Sur", auth.RoleAsesorTienda, tiendasSur[0])
	deCall, _ := f.addCall("Asesor "+f.tag+" De Call", auth.RoleAsesorCall, &tigo)
	_, coordinador := f.addCall("Coordinador "+f.tag, auth.RoleCoordinador, nil)

	// Crear en su regional: en su tienda o en otra tienda de la misma regional.
	id, user := api.mustCreate(supNorte, auth.RoleAsesorTienda, map[string]any{"tienda_id": tiendasNorte[0]})
	if user["regional_id"] != float64(norte) || user["tienda_id"] != float64(tiendasNorte[0]) || user["entidad_id"] != nil {
		t.Fatalf("crear en su tienda: %v", user)
	}
	if _, user := api.mustCreate(supNorte, auth.RoleAsesorTienda, map[string]any{"tienda_id": tiendasNorte[1], "regional_id": norte}); user["regional_id"] != float64(norte) {
		t.Fatalf("crear en otra tienda de su regional: %v", user)
	}
	// Su regional tiene dos tiendas: hay que elegir una (422, no 403).
	if code, out := api.create(supNorte, auth.RoleAsesorTienda, nil); code != http.StatusUnprocessableEntity || fieldError(out, "tienda_id") == "" {
		t.Fatalf("sin tienda en una regional con dos debía pedirla: %d %v", code, out)
	}
	// La regional del Sur tiene una sola tienda: se asigna sola, con su regional.
	if _, user := api.mustCreate(supSur, auth.RoleAsesorTienda, nil); user["tienda_id"] != float64(tiendasSur[0]) || user["regional_id"] != float64(sur) {
		t.Fatalf("la tienda y la regional debían asignarse solas: %v", user)
	}

	// Crear en otra regional: 403, y no se crea nada.
	for name, body := range map[string]map[string]any{
		"una tienda de otra regional":                    {"tienda_id": tiendasSur[0]},
		"otra regional":                                  {"regional_id": sur},
		"otra regional con su tienda":                    {"regional_id": sur, "tienda_id": tiendasSur[0]},
		"otra regional con una tienda propia":            {"regional_id": sur, "tienda_id": tiendasNorte[0]},
		"su regional con una tienda de otra":             {"regional_id": norte, "tienda_id": tiendasSur[0]},
		"una tienda de otra regional y cédula inválida":  {"tienda_id": tiendasSur[0], "username": "no-es-cedula"},
		"una tienda del catálogo general de otra región": {"tienda_id": *anyStore(t, a, ctx)},
	} {
		code, out := api.create(supNorte, auth.RoleAsesorTienda, body)
		if code != http.StatusForbidden || errorCode(out) != "forbidden_scope" {
			t.Errorf("crear con %s debía responder 403 forbidden_scope: %d %v", name, code, out)
		}
	}
	// Crear otro rol: 403.
	for _, role := range []string{auth.RoleAsesorCall, auth.RoleSupervisorTienda, auth.RoleSupervisorCall,
		auth.RoleCoordinador, auth.RoleAdministrador} {
		code, out := api.create(supNorte, role, map[string]any{"tienda_id": tiendasNorte[0], "entidad_id": tigo})
		if code != http.StatusForbidden || errorCode(out) != "forbidden_role" {
			t.Errorf("crear un %s debía responder 403 forbidden_role: %d %v", role, code, out)
		}
	}
	// Una tienda que no existe no es de su regional: tampoco pasa.
	if code, out := api.create(supNorte, auth.RoleAsesorTienda, map[string]any{"tienda_id": int64(1) << 60}); code == http.StatusCreated {
		t.Fatalf("una tienda que no existe no debía aceptarse: %d %v", code, out)
	}

	// Ver: solo los asesores de tienda de su regional.
	visibles, _ := api.list(supNorte, nil)
	if len(visibles) != 3 {
		t.Errorf("debía ver 3 asesores de su regional (el previo y los dos creados): %d", len(visibles))
	}
	for _, u := range visibles {
		if u["role"] != auth.RoleAsesorTienda || u["regional_id"] != float64(norte) {
			t.Errorf("vio un usuario fuera de su alcance: %v", u)
		}
	}
	if got, _ := api.list(supSur, nil); len(got) != 2 {
		t.Errorf("el Supervisor del Sur debía ver 2 asesores de su regional: %d", len(got))
	}

	// Administrar a los de su regional: sí, y moverlos entre sus tiendas.
	if code, user := api.patch(supNorte, id, map[string]any{"tienda_id": tiendasNorte[1]}); code != http.StatusOK || user["tienda_id"] != float64(tiendasNorte[1]) {
		t.Fatalf("mover a un asesor a otra tienda de su regional: %d %v", code, user)
	}
	if code, user := api.patch(supNorte, asesorNorte, map[string]any{"is_active": false}); code != http.StatusOK || user["is_active"] != false {
		t.Fatalf("desactivar a un asesor de su regional: %d %v", code, user)
	}
	if code, user := api.patch(supNorte, asesorNorte, map[string]any{"is_active": true}); code != http.StatusOK || user["is_active"] != true {
		t.Fatalf("activar a un asesor de su regional: %d %v", code, user)
	}
	if code, out := api.reset(supNorte, asesorNorte); code != http.StatusOK {
		t.Fatalf("restablecer la contraseña de un asesor de su regional: %d %v", code, out)
	}
	// Sacarlo de su regional: 403, y sigue donde estaba.
	for name, body := range map[string]map[string]any{
		"pasarlo a una tienda de otra regional": {"tienda_id": tiendasSur[0]},
		"pasarlo a otra regional":               {"regional_id": sur},
		"pasarlo a otra regional con su tienda": {"regional_id": sur, "tienda_id": tiendasSur[0]},
	} {
		code, out := api.patch(supNorte, id, body)
		if code != http.StatusForbidden || errorCode(out) != "forbidden_scope" {
			t.Errorf("%s debía responder 403 forbidden_scope: %d %v", name, code, out)
		}
	}
	if got := tiendaOf(t, a, ctx, id); !isID(got, tiendasNorte[1]) {
		t.Fatalf("el asesor debía seguir en su tienda: %v", got)
	}
	// La entidad no aplica a un asesor de tienda.
	if code, out := api.patch(supNorte, id, map[string]any{"entidad_id": tigo}); code != http.StatusUnprocessableEntity || fieldError(out, "entidad_id") == "" {
		t.Fatalf("la entidad no aplica a un asesor de tienda: %d %v", code, out)
	}

	// A los de otra regional (y a los de Call Center) no los administra.
	for name, target := range map[string]int64{"un asesor de otra regional": asesorSur, "un asesor de Call Center": deCall} {
		for accion, body := range map[string]map[string]any{
			"editar":     {"full_name": "Agente " + f.tag + " Ajeno"},
			"desactivar": {"is_active": false},
			"traerlo":    {"tienda_id": tiendasNorte[0]},
		} {
			if code, out := api.patch(supNorte, target, body); code != http.StatusForbidden {
				t.Errorf("%s a %s debía responder 403: %d %v", accion, name, code, out)
			}
		}
		if code, out := api.reset(supNorte, target); code != http.StatusForbidden {
			t.Errorf("restablecer la contraseña de %s debía responder 403: %d %v", name, code, out)
		}
	}
	if got := tiendaOf(t, a, ctx, asesorSur); !isID(got, tiendasSur[0]) {
		t.Fatalf("el asesor de la otra regional debía seguir en su tienda: %v", got)
	}

	// El Coordinador sí lo pasa de regional, y cambia quién lo administra.
	if code, user := api.patch(coordinador, asesorSur, map[string]any{"tienda_id": tiendasNorte[0], "regional_id": norte}); code != http.StatusOK || user["regional_id"] != float64(norte) {
		t.Fatalf("el Coordinador debía poder pasar al asesor de regional: %d %v", code, user)
	}
	if code, _ := api.patch(supSur, asesorSur, map[string]any{"is_active": false}); code != http.StatusForbidden {
		t.Fatalf("el Supervisor del Sur ya no debía administrar al asesor que pasó al Norte: %d", code)
	}
	if code, _ := api.patch(supNorte, asesorSur, map[string]any{"is_active": true}); code != http.StatusOK {
		t.Fatalf("el Supervisor del Norte debía administrar al asesor que llegó a su regional: %d", code)
	}
}

// El Coordinador crea supervisores eligiendo su entidad (Supervisor Call) o
// su regional y tienda (Supervisor Tienda). Mixto no aparece ni se puede
// asignar mientras esté desactivado.
func TestCoordinadorEligeEntidadYRegional(t *testing.T) {
	a, ctx, f := permissionsFixture(t)
	api := newUsersAPI(t, a, f)
	tigo, coltel := operations(t, a, ctx)
	norte, tiendasNorte := f.regional("Norte", 2)
	sur, tiendasSur := f.regional("Sur", 1)
	_, coordinador := f.addCall("Coordinador "+f.tag, auth.RoleCoordinador, nil)
	_, admin := f.addCall("Administrador "+f.tag, auth.RoleAdministrador, nil)

	// Supervisor Call: con la entidad que elija.
	supTigo, user := api.mustCreate(coordinador, auth.RoleSupervisorCall, map[string]any{"entidad_id": tigo})
	if user["entidad"] != "Tigo" || user["tienda_id"] != nil {
		t.Fatalf("Supervisor Call de Tigo: %v", user)
	}
	if _, user := api.mustCreate(coordinador, auth.RoleSupervisorCall, map[string]any{"entidad_id": coltel}); user["entidad"] != "Coltel" {
		t.Fatalf("Supervisor Call de Coltel: %v", user)
	}
	asesor, _ := api.mustCreate(coordinador, auth.RoleAsesorCall, map[string]any{"entidad_id": coltel})

	// Mixto desactivado: un usuario de Call Center no se crea sin entidad ni se
	// deja sin ella.
	for _, role := range []string{auth.RoleSupervisorCall, auth.RoleAsesorCall} {
		for _, tok := range []string{coordinador, admin} {
			if code, out := api.create(tok, role, nil); code != http.StatusUnprocessableEntity || fieldError(out, "entidad_id") == "" {
				t.Errorf("crear un %s sin entidad debía pedirla: %d %v", role, code, out)
			}
		}
	}
	if code, out := api.patch(coordinador, asesor, map[string]any{"entidad_id": nil}); code != http.StatusUnprocessableEntity || fieldError(out, "entidad_id") == "" {
		t.Fatalf("pasar a Mixto debía rechazarse con Mixto desactivado: %d %v", code, out)
	}
	if got := entidadOf(t, a, ctx, asesor); !isID(got, coltel) {
		t.Fatalf("el asesor debía seguir en Coltel: %v", got)
	}
	// La entidad debe ser una operación del catálogo activo.
	for _, bad := range []int64{tiendasNorte[0], 1 << 60} {
		if code, out := api.create(coordinador, auth.RoleAsesorCall, map[string]any{"entidad_id": bad}); code != http.StatusUnprocessableEntity || fieldError(out, "entidad_id") == "" {
			t.Errorf("la entidad %d debía rechazarse: %d %v", bad, code, out)
		}
		if code, out := api.patch(coordinador, asesor, map[string]any{"entidad_id": bad}); code != http.StatusUnprocessableEntity {
			t.Errorf("editar con la entidad %d debía rechazarse: %d %v", bad, code, out)
		}
	}
	// Cambiarla sí, y editar otro dato sin enviarla no la toca.
	if code, user := api.patch(coordinador, asesor, map[string]any{"entidad_id": tigo}); code != http.StatusOK || user["entidad"] != "Tigo" {
		t.Fatalf("pasar al asesor a Tigo: %d %v", code, user)
	}
	if code, user := api.patch(coordinador, asesor, map[string]any{"full_name": "Agente " + f.tag + " Dos"}); code != http.StatusOK || user["entidad"] != "Tigo" {
		t.Fatalf("editar el nombre no debía cambiar la entidad: %d %v", code, user)
	}
	if code, user := api.patch(coordinador, supTigo, map[string]any{"entidad_id": coltel}); code != http.StatusOK || user["entidad"] != "Coltel" {
		t.Fatalf("pasar al Supervisor Call a Coltel: %d %v", code, user)
	}

	// Supervisor Tienda: con la tienda que elija, que fija la regional.
	supNorte, user := api.mustCreate(coordinador, auth.RoleSupervisorTienda, map[string]any{"regional_id": norte, "tienda_id": tiendasNorte[1]})
	if user["regional_id"] != float64(norte) || user["tienda_id"] != float64(tiendasNorte[1]) || user["entidad_id"] != nil {
		t.Fatalf("Supervisor Tienda del Norte: %v", user)
	}
	// Con solo la regional, si tiene una única tienda, queda en esa.
	if _, user := api.mustCreate(coordinador, auth.RoleSupervisorTienda, map[string]any{"regional_id": sur}); user["tienda_id"] != float64(tiendasSur[0]) {
		t.Fatalf("Supervisor Tienda del Sur, solo con la regional: %v", user)
	}
	for name, body := range map[string]map[string]any{
		"sin tienda ni regional":              nil,
		"una regional con varias tiendas":     {"regional_id": norte},
		"una tienda que no es de la regional": {"regional_id": norte, "tienda_id": tiendasSur[0]},
		"una tienda que no existe":            {"tienda_id": int64(1) << 60},
		"una operación en vez de la tienda":   {"tienda_id": tigo},
	} {
		if code, out := api.create(coordinador, auth.RoleSupervisorTienda, body); code != http.StatusUnprocessableEntity || fieldError(out, "tienda_id") == "" {
			t.Errorf("Supervisor Tienda con %s debía rechazarse en el campo tienda: %d %v", name, code, out)
		}
	}
	if code, user := api.patch(coordinador, supNorte, map[string]any{"regional_id": sur, "tienda_id": tiendasSur[0]}); code != http.StatusOK || user["regional_id"] != float64(sur) {
		t.Fatalf("pasar al Supervisor Tienda a otra regional: %d %v", code, user)
	}
	// La entidad solo aplica a Call Center.
	for _, role := range []string{auth.RoleSupervisorTienda, auth.RoleAsesorTienda} {
		if code, out := api.create(coordinador, role, map[string]any{"tienda_id": tiendasNorte[0], "entidad_id": tigo}); code != http.StatusUnprocessableEntity || fieldError(out, "entidad_id") == "" {
			t.Errorf("un %s no lleva entidad: %d %v", role, code, out)
		}
	}
	if _, user := api.mustCreate(coordinador, auth.RoleAsesorTienda, map[string]any{"tienda_id": tiendasNorte[0]}); user["entidad_id"] != nil {
		t.Fatalf("un asesor de tienda no lleva entidad: %v", user)
	}
	// El Coordinador no crea a nadie de su nivel o superior.
	for _, role := range []string{auth.RoleCoordinador, auth.RoleAdministrador} {
		if code, out := api.create(coordinador, role, nil); code != http.StatusForbidden || errorCode(out) != "forbidden_role" {
			t.Errorf("el Coordinador no debía crear un %s: %d %v", role, code, out)
		}
	}

	// Con Mixto activado por configuración vuelve a poderse asignar.
	a.mixto = true
	mixto, user := api.mustCreate(coordinador, auth.RoleAsesorCall, nil)
	if user["entidad_id"] != nil || user["entidad"] != nil {
		t.Fatalf("con Mixto activado, sin entidad queda en Mixto: %v", user)
	}
	if code, user := api.patch(coordinador, asesor, map[string]any{"entidad_id": nil}); code != http.StatusOK || user["entidad_id"] != nil {
		t.Fatalf("con Mixto activado se puede pasar a Mixto: %d %v", code, user)
	}
	a.mixto = false
	// Al desactivarlo de nuevo los datos se conservan: el Coordinador los
	// encuentra con el filtro de los que siguen sin entidad, para reasignarlos.
	pendientes, _ := api.list(coordinador, url.Values{"entidad": {entidadMixto}})
	if len(pendientes) != 2 || pendientes[mixto] == nil || pendientes[asesor] == nil {
		t.Fatalf("el filtro de los que siguen sin entidad debía traer a los dos asesores: %v", pendientes)
	}
	if code, user := api.patch(coordinador, mixto, map[string]any{"entidad_id": tigo}); code != http.StatusOK || user["entidad"] != "Tigo" {
		t.Fatalf("reasignar a Tigo a un asesor que seguía en Mixto: %d %v", code, user)
	}
	// Editar otro dato de quien sigue sin entidad no obliga a asignarla ya.
	if code, user := api.patch(coordinador, asesor, map[string]any{"full_name": "Agente " + f.tag + " Pendiente"}); code != http.StatusOK || user["entidad_id"] != nil {
		t.Fatalf("editar el nombre de un asesor sin entidad: %d %v", code, user)
	}

	// Quien no administra usuarios no cambia entidades ni tiendas.
	for _, role := range []string{auth.RoleAsesorCall, auth.RoleAsesorTienda} {
		id, _ := f.add("Usuario "+f.tag+" "+role, role, &tiendasNorte[0], true, "x")
		tok := f.token(id, role, &tiendasNorte[0])
		if code, _ := api.patch(tok, asesor, map[string]any{"entidad_id": tigo}); code != http.StatusForbidden {
			t.Errorf("%s no debía poder cambiar la entidad de un asesor: %d", role, code)
		}
		if code, _ := api.create(tok, auth.RoleAsesorCall, map[string]any{"entidad_id": tigo}); code != http.StatusForbidden {
			t.Errorf("%s no debía poder crear usuarios: %d", role, code)
		}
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

// Un supervisor sin alcance (un Supervisor Call sin entidad, con Mixto
// desactivado) no administra a nadie: la lista sale vacía con un aviso y
// crear o editar responde 403. Con Mixto activado vuelve a administrar a los
// asesores de Call Center de cualquier entidad.
func TestSupervisorSinEntidadNoAdministra(t *testing.T) {
	a, ctx, f := permissionsFixture(t)
	api := newUsersAPI(t, a, f)
	tigo, coltel := operations(t, a, ctx)
	_, sup := f.addCall("Supervisor "+f.tag+" Sin Entidad", auth.RoleSupervisorCall, nil)
	asesorTigo, _ := f.addCall("Asesor "+f.tag+" Tigo", auth.RoleAsesorCall, &tigo)
	f.addCall("Asesor "+f.tag+" Coltel", auth.RoleAsesorCall, &coltel)
	f.addCall("Asesor "+f.tag+" Sin Entidad", auth.RoleAsesorCall, nil)

	visibles, out := api.list(sup, nil)
	if aviso, _ := out["aviso"].(string); len(visibles) != 0 || out["total"] != float64(0) || !strings.Contains(aviso, "entidad") {
		t.Fatalf("sin entidad no debía ver a nadie, con un aviso: %v", out)
	}
	for name, body := range map[string]map[string]any{"sin entidad": nil, "eligiendo Tigo": {"entidad_id": tigo}} {
		code, out := api.create(sup, auth.RoleAsesorCall, body)
		if code != http.StatusForbidden || errorCode(out) != "forbidden_scope" {
			t.Errorf("crear %s debía responder 403 forbidden_scope: %d %v", name, code, out)
		}
	}
	if code, _ := api.patch(sup, asesorTigo, map[string]any{"is_active": false}); code != http.StatusForbidden {
		t.Errorf("editar debía responder 403: %d", code)
	}
	if code, _ := api.reset(sup, asesorTigo); code != http.StatusForbidden {
		t.Errorf("restablecer debía responder 403: %d", code)
	}
	// Quien sí tiene alcance no recibe aviso.
	_, supTigo := f.addCall("Supervisor "+f.tag+" Tigo", auth.RoleSupervisorCall, &tigo)
	if got, out := api.list(supTigo, nil); len(got) != 1 || out["aviso"] != nil {
		t.Fatalf("el Supervisor de Tigo debía ver a su asesor, sin aviso: %v", out)
	}

	// Con Mixto activado, el supervisor sin entidad es Mixto: administra a los
	// asesores de Call Center de todas las entidades.
	a.mixto = true
	defer func() { a.mixto = false }()
	if got, out := api.list(sup, nil); len(got) != 3 || out["aviso"] != nil {
		t.Fatalf("con Mixto activado debía ver a los 3 asesores de Call Center: %v", out)
	}
	if _, user := api.mustCreate(sup, auth.RoleAsesorCall, map[string]any{"entidad_id": coltel}); user["entidad"] != "Coltel" {
		t.Fatalf("con Mixto activado crea en la entidad que elija: %v", user)
	}
	if code, out := api.create(sup, auth.RoleAsesorTienda, map[string]any{"tienda_id": *anyStore(t, a, ctx)}); code != http.StatusForbidden || errorCode(out) != "forbidden_role" {
		t.Fatalf("con Mixto activado sigue sin crear asesores de tienda: %d %v", code, out)
	}
	// El supervisor con entidad sigue limitado a la suya.
	if got, _ := api.list(supTigo, nil); len(got) != 1 {
		t.Fatalf("con Mixto activado el Supervisor de Tigo sigue viendo solo a los suyos: %d", len(got))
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
