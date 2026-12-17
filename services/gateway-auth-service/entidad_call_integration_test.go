package main

import (
	"fmt"
	"net/http"
	"net/url"
	"testing"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
)

// Un Supervisor Call de ABAI ve, crea, edita y restablece solo a los Asesores
// Call de ABAI y de su misma operación. A los de Emtelco no los ve en la
// lista ni filtrando, y cualquier intento sobre ellos por la API responde
// como si no existieran, sin cambiar nada. Con Emtelco pasa lo mismo, al
// revés.
func TestSupervisorCallSoloVeYCreaLosAsesoresDeSuEntidad(t *testing.T) {
	a, ctx, f := permissionsFixture(t)
	api := newUsersAPI(t, a, f)
	tigo, coltel := operations(t, a, ctx)
	abai, emtelco, general := callEntities(t, a, ctx)
	_, tiendas := f.regional("Entidades", 1)

	// call crea un usuario de Call Center de esa operación y esa entidad.
	call := func(nombre, role string, operacion, entidad int64) (int64, string) {
		id, tok := f.addCall(nombre+" "+f.tag, role, &operacion)
		f.setEntidadCall(id, &entidad)
		return id, tok
	}
	_, supAbai := call("Supervisor Abai", auth.RoleSupervisorCall, tigo, abai)
	_, supEmtelco := call("Supervisor Emtelco", auth.RoleSupervisorCall, tigo, emtelco)
	asesorAbai, _ := call("Agente Abai", auth.RoleAsesorCall, tigo, abai)
	asesorEmtelco, _ := call("Agente Emtelco", auth.RoleAsesorCall, tigo, emtelco)
	asesorAbaiColtel, _ := call("Agente Abai Coltel", auth.RoleAsesorCall, coltel, abai)
	otroSupAbai, _ := call("Otro Supervisor Abai", auth.RoleSupervisorCall, tigo, abai)
	asesorTienda, _ := f.addStore("Agente Tienda "+f.tag, auth.RoleAsesorTienda, tiendas[0])

	// Cada supervisor ve solo a los asesores de su entidad y su operación.
	for _, c := range []struct {
		nombre string
		tok    string
		ve     int64
		noVe   []int64
	}{
		{"el Supervisor de ABAI", supAbai, asesorAbai, []int64{asesorEmtelco, asesorAbaiColtel, otroSupAbai, asesorTienda}},
		{"el Supervisor de Emtelco", supEmtelco, asesorEmtelco, []int64{asesorAbai, asesorAbaiColtel, otroSupAbai, asesorTienda}},
	} {
		got, out := api.list(c.tok, url.Values{"q": {f.tag}})
		if len(got) != 1 || got[c.ve] == nil {
			t.Errorf("%s debía ver solo a su asesor: %v", c.nombre, out)
		}
		// Ni pidiendo la otra entidad, la otra operación u otro rol en el filtro.
		for _, params := range []url.Values{
			{"q": {f.tag}, "entidad_call": {fmt.Sprint(abai)}}, {"q": {f.tag}, "entidad_call": {fmt.Sprint(emtelco)}},
			{"q": {f.tag}, "entidad": {fmt.Sprint(coltel)}}, {"q": {f.tag}, "role": {auth.RoleSupervisorCall}},
			{"q": {f.tag}, "role": {auth.RoleAsesorTienda}}, {"q": {f.tag}, "estado": {"inactivos"}},
		} {
			got, _ := api.list(c.tok, params)
			for _, id := range c.noVe {
				if got[id] != nil {
					t.Errorf("%s vio con %v a un usuario fuera de su alcance: %v", c.nombre, params, got[id])
				}
			}
		}
	}

	// estado retrata a los usuarios de la prueba, para comprobar que los
	// intentos rechazados no cambian nada.
	estado := func() string {
		t.Helper()
		var retrato string
		if err := a.pool.QueryRow(ctx, `
			SELECT COALESCE(string_agg(concat_ws('|', id, full_name, role, is_active, must_change_password,
			                                     entidad_id, entidad_call_id, tienda_id, password_hash), ';' ORDER BY id), '')
			  FROM users WHERE full_name LIKE '%' || $1 || '%'`, f.tag).Scan(&retrato); err != nil {
			t.Fatal(err)
		}
		return retrato
	}
	antes := estado()

	// Editar, desactivar, mover y restablecer sigue centralizado: el Supervisor
	// de ABAI no cambia a nadie llamando a la API directamente, ni siquiera a
	// su propio asesor. La respuesta es el mismo 403 para cualquiera, exista o
	// no, así que tampoco sirve para averiguar quién trabaja en otra entidad.
	respuestas := map[string]bool{}
	for nombre, id := range map[string]int64{
		"su propio asesor":              asesorAbai,
		"un asesor de Emtelco":          asesorEmtelco,
		"un asesor de ABAI en Coltel":   asesorAbaiColtel,
		"un usuario que no existe":      1 << 60,
		"otro supervisor de su entidad": otroSupAbai,
		"un asesor de tienda":           asesorTienda,
	} {
		for accion, body := range map[string]map[string]any{
			"editar":               {"full_name": "Agente " + f.tag + " Cambiado"},
			"desactivar":           {"is_active": false},
			"traer a su entidad":   {"entidad_call_id": abai},
			"pasar a Emtelco":      {"entidad_call_id": emtelco},
			"cambiar de operación": {"entidad_id": coltel},
		} {
			code, out := api.patch(supAbai, id, body)
			if code != http.StatusForbidden || errorCode(out) != "forbidden" {
				t.Errorf("%s a %s debía responder 403: %d %v", accion, nombre, code, out)
			}
			respuestas[fmt.Sprint(code, out)] = true
		}
		code, out := api.reset(supAbai, id)
		if code != http.StatusForbidden || out["temporary_password"] != nil {
			t.Errorf("restablecer a %s debía responder 403: %d %v", nombre, code, out)
		}
		respuestas[fmt.Sprint(code, out)] = true
	}
	if len(respuestas) != 1 {
		t.Errorf("la respuesta debía ser idéntica para cualquier usuario, exista o no: %v", respuestas)
	}
	// Tampoco crea asesores de otra entidad, de otra operación o de otro rol.
	for nombre, extra := range map[string]map[string]any{
		"de Emtelco":             {"entidad_id": tigo, "entidad_call_id": emtelco},
		"de la entidad general":  {"entidad_id": tigo, "entidad_call_id": general},
		"de ABAI pero de Coltel": {"entidad_id": coltel, "entidad_call_id": abai},
	} {
		if code, out := api.create(supAbai, auth.RoleAsesorCall, extra); code != http.StatusForbidden || errorCode(out) != "forbidden_scope" {
			t.Errorf("crear un asesor %s debía responder 403: %d %v", nombre, code, out)
		}
	}
	for _, role := range auth.AllRoles {
		if role == auth.RoleAsesorCall {
			continue
		}
		if code, out := api.create(supAbai, role, map[string]any{"entidad_id": tigo, "tienda_id": tiendas[0]}); code != http.StatusForbidden ||
			errorCode(out) != "forbidden_role" {
			t.Errorf("el supervisor no debía crear un %s: %d %v", role, code, out)
		}
	}
	if despues := estado(); despues != antes {
		t.Fatalf("los intentos rechazados no debían crear ni cambiar a nadie:\nantes:   %s\ndespués: %s", antes, despues)
	}

	// Lo que sí puede: crear asesores de su entidad (sin decirla se asume la
	// suya) y verlos en su lista.
	nuevo, user := api.mustCreate(supAbai, auth.RoleAsesorCall, map[string]any{"entidad_id": nil, "entidad_call_id": nil})
	if user["entidad_call"] != "ABAI" || user["entidad"] != "Tigo" {
		t.Errorf("el asesor creado por el supervisor debía quedar en su entidad y su operación: %v", user)
	}
	if _, user := api.mustCreate(supAbai, auth.RoleAsesorCall, map[string]any{"entidad_id": tigo, "entidad_call_id": abai}); user["entidad_call"] != "ABAI" {
		t.Errorf("asesor creado indicando la entidad del supervisor: %v", user)
	}
	if got, out := api.list(supAbai, url.Values{}); got[nuevo] == nil {
		t.Errorf("el supervisor debía ver en su lista al asesor que creó: %v", out)
	}
	// El de Emtelco no lo ve ni lo toca.
	if got, _ := api.list(supEmtelco, url.Values{}); got[nuevo] != nil {
		t.Errorf("el Supervisor de Emtelco no debía ver a un asesor de ABAI: %v", got[nuevo])
	}
	if code, _ := api.patch(supEmtelco, nuevo, map[string]any{"is_active": false}); code != http.StatusForbidden {
		t.Errorf("el Supervisor de Emtelco no debía tocar a un asesor de ABAI: %d", code)
	}

	// Si al supervisor lo pasan a Emtelco, su alcance cambia de inmediato, con
	// el mismo token: ya no ve a los de ABAI y sí a los de Emtelco.
	supMovil, tokMovil := call("Supervisor Movil", auth.RoleSupervisorCall, tigo, abai)
	if got, out := api.list(tokMovil, url.Values{"q": {f.tag}}); got[asesorAbai] == nil || got[nuevo] == nil || got[asesorEmtelco] != nil {
		t.Fatalf("antes de moverlo debía ver solo a los asesores de ABAI: %v", out)
	}
	f.setEntidadCall(supMovil, &emtelco)
	if got, out := api.list(tokMovil, url.Values{"q": {f.tag}}); len(got) != 1 || got[asesorEmtelco] == nil {
		t.Errorf("movido a Emtelco debía ver solo al asesor de Emtelco: %v", out)
	}
	if code, out := api.create(tokMovil, auth.RoleAsesorCall, map[string]any{"entidad_id": tigo, "entidad_call_id": abai}); code != http.StatusForbidden ||
		errorCode(out) != "forbidden_scope" {
		t.Errorf("movido a Emtelco no debía crear asesores de ABAI: %d %v", code, out)
	}
	// Y sin entidad de Call Center no alcanza a nadie.
	f.setEntidadCall(supMovil, nil)
	if got, out := api.list(tokMovil, url.Values{"q": {f.tag}}); len(got) != 0 {
		t.Errorf("un supervisor sin entidad no debía ver a nadie: %v", out)
	}
	if code, out := api.create(tokMovil, auth.RoleAsesorCall, map[string]any{"entidad_id": tigo}); code != http.StatusForbidden {
		t.Errorf("un supervisor sin entidad no debía crear a nadie: %d %v", code, out)
	}
}

// Un Supervisor Call de la entidad general (Tigo) ve y crea asesores de todos
// los aliados, dentro de su operación, y los filtra por entidad. El Líder ve a
// todos, sin límite de operación, y es quien los cambia de entidad.
func TestEntidadGeneralYLiderVenTodasLasEntidades(t *testing.T) {
	a, ctx, f := permissionsFixture(t)
	api := newUsersAPI(t, a, f)
	tigo, coltel := operations(t, a, ctx)
	abai, emtelco, general := callEntities(t, a, ctx)
	call := func(nombre, role string, operacion, entidad int64) (int64, string) {
		id, tok := f.addCall(nombre+" "+f.tag, role, &operacion)
		f.setEntidadCall(id, &entidad)
		return id, tok
	}
	_, supGeneral := call("Supervisor General", auth.RoleSupervisorCall, tigo, general)
	_, lider := f.addCall("Lider "+f.tag, auth.RoleLider, nil)
	deAbai, _ := call("Agente Abai", auth.RoleAsesorCall, tigo, abai)
	deEmtelco, _ := call("Agente Emtelco", auth.RoleAsesorCall, tigo, emtelco)
	deColtel, _ := call("Agente Coltel", auth.RoleAsesorCall, coltel, emtelco)

	got, out := api.list(supGeneral, url.Values{"q": {f.tag}})
	if len(got) != 2 || got[deAbai] == nil || got[deEmtelco] == nil {
		t.Errorf("el supervisor de la entidad general debía ver a los asesores de ABAI y Emtelco de su operación: %v", out)
	}
	if got, _ := api.list(supGeneral, url.Values{"q": {f.tag}, "entidad_call": {fmt.Sprint(emtelco)}}); len(got) != 1 || got[deEmtelco] == nil {
		t.Errorf("filtro por Emtelco del supervisor general: %v", got)
	}
	// La entidad general no quita el límite de operación.
	if got, _ := api.list(supGeneral, url.Values{"q": {f.tag}, "entidad": {fmt.Sprint(coltel)}}); got[deColtel] != nil {
		t.Errorf("el supervisor general de Tigo no debía ver al asesor de Coltel: %v", got)
	}
	if code, out := api.create(supGeneral, auth.RoleAsesorCall, map[string]any{"entidad_id": coltel, "entidad_call_id": abai}); code != http.StatusForbidden ||
		errorCode(out) != "forbidden_scope" {
		t.Errorf("el supervisor general de Tigo no debía crear asesores de Coltel: %d %v", code, out)
	}
	// Crea asesores de cualquier aliado, pero pasarlos de uno a otro es del
	// Líder, el Back de Accesos o el Administrador.
	if _, user := api.mustCreate(supGeneral, auth.RoleAsesorCall, map[string]any{"entidad_id": tigo, "entidad_call_id": abai}); user["entidad_call"] != "ABAI" {
		t.Errorf("asesor de ABAI creado por el supervisor general: %v", user)
	}
	if code, out := api.patch(supGeneral, deAbai, map[string]any{"entidad_call_id": emtelco}); code != http.StatusForbidden {
		t.Errorf("el supervisor general no debía cambiar de entidad a un asesor: %d %v", code, out)
	}
	if code, user := api.patch(lider, deAbai, map[string]any{"entidad_call_id": emtelco}); code != http.StatusOK || user["entidad_call"] != "Emtelco" {
		t.Errorf("el Líder debía pasar un asesor de ABAI a Emtelco: %d %v", code, user)
	}

	// El Líder ve a todos y filtra por entidad.
	if got, _ := api.list(lider, url.Values{"q": {f.tag}, "role": {auth.RoleAsesorCall}, "entidad_call": {fmt.Sprint(emtelco)}}); len(got) != 3 ||
		got[deAbai] == nil || got[deEmtelco] == nil || got[deColtel] == nil {
		t.Errorf("filtro por Emtelco del Líder (los tres asesores están ahora en Emtelco): %v", got)
	}
	if got, _ := api.list(lider, url.Values{"q": {f.tag}, "role": {auth.RoleAsesorCall}, "entidad_call": {fmt.Sprint(abai)}}); len(got) != 1 {
		t.Errorf("filtro por ABAI del Líder: %v", got)
	}

	// Reglas de la entidad al crear o editar: obligatoria para Call Center, del
	// catálogo activo, nunca la general para un asesor y nunca para otros roles.
	for nombre, c := range map[string]struct {
		role  string
		extra map[string]any
	}{
		"un asesor sin entidad de Call Center":     {auth.RoleAsesorCall, map[string]any{"entidad_id": tigo, "entidad_call_id": nil}},
		"un supervisor sin entidad de Call Center": {auth.RoleSupervisorCall, map[string]any{"entidad_id": tigo, "entidad_call_id": nil}},
		"un asesor en la entidad general":          {auth.RoleAsesorCall, map[string]any{"entidad_id": tigo, "entidad_call_id": general}},
		"una operación como entidad":               {auth.RoleAsesorCall, map[string]any{"entidad_id": tigo, "entidad_call_id": tigo}},
		"una entidad que no existe":                {auth.RoleAsesorCall, map[string]any{"entidad_id": tigo, "entidad_call_id": 1 << 60}},
		"un Líder con entidad de Call Center":      {auth.RoleSupervisorTienda, map[string]any{"entidad_call_id": abai}},
	} {
		if code, out := api.create(lider, c.role, c.extra); code != http.StatusUnprocessableEntity || fieldError(out, "entidad_call_id") == "" {
			t.Errorf("crear %s debía rechazarse en el campo de la entidad: %d %v", nombre, code, out)
		}
	}
	if code, out := api.patch(lider, deEmtelco, map[string]any{"entidad_call_id": general}); code != http.StatusUnprocessableEntity ||
		fieldError(out, "entidad_call_id") == "" {
		t.Errorf("pasar un asesor a la entidad general debía rechazarse: %d %v", code, out)
	}
	if code, out := api.patch(lider, deEmtelco, map[string]any{"entidad_call_id": nil}); code != http.StatusUnprocessableEntity {
		t.Errorf("dejar a un asesor sin entidad de Call Center debía rechazarse: %d %v", code, out)
	}
	// Un Supervisor Call sí puede ser de la entidad general.
	if _, user := api.mustCreate(lider, auth.RoleSupervisorCall, map[string]any{"entidad_id": tigo, "entidad_call_id": general}); user["entidad_call"] != "Tigo" {
		t.Errorf("Supervisor Call de la entidad general: %v", user)
	}
}

// La bandeja de la mesa de ayuda trae casos de cualquier entidad: el
// Supervisor Call, que ahora tiene el módulo Usuarios, no entra a ella.
func TestSupervisorCallNoEntraALaBandejaDeLaMesaDeAyuda(t *testing.T) {
	a, ctx, f := permissionsFixture(t)
	h := serve(a)
	tigo, _ := operations(t, a, ctx)
	_, sup := f.addCall("Supervisor "+f.tag, auth.RoleSupervisorCall, &tigo)
	_, back := f.addCall("Back "+f.tag, auth.RoleBack, nil)
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/api/mesa-ayuda/bandeja"},
		{http.MethodPost, "/api/mesa-ayuda/bandeja/1/atender"},
		{http.MethodPost, "/api/mesa-ayuda/bandeja/1/restablecer-contrasena"},
		{http.MethodPost, "/api/mesa-ayuda/bandeja/1/reiniciar-verificacion"},
		{http.MethodPost, "/api/mesa-ayuda/bandeja/1/cerrar"},
	} {
		if code, out := request(t, h, sup, c.method, c.path, map[string]any{}); code != http.StatusForbidden {
			t.Errorf("%s %s como Supervisor Call debía responder 403: %d %v", c.method, c.path, code, out)
		}
	}
	if code, out := request(t, h, back, http.MethodGet, "/api/mesa-ayuda/bandeja", nil); code != http.StatusOK {
		t.Errorf("el Back de Accesos debía seguir entrando a la bandeja: %d %v", code, out)
	}
}
