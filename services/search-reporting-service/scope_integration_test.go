package main

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
)

// Pruebas del alcance por entidad y por regional en Búsqueda e Informes: cada
// rol solo ve, busca y cuenta lo que está dentro de su alcance. Usan entidades,
// regionales y tiendas propias, para que los conteos sean exactos sin importar
// qué más haya en la base ni qué otras pruebas corran a la vez.

// testRegional crea una regional con n tiendas solo para la prueba. Quedan
// inactivas, para no aparecer en los formularios ni en otras pruebas, y se
// borran al terminar.
func (f *fixture) testRegional(name string, n int) (regional int64, tiendas []int64) {
	f.t.Helper()
	item := func(catalogType, label string, parent *int64) int64 {
		f.seq++
		var id int64
		if err := f.a.pool.QueryRow(f.ctx, `
			INSERT INTO catalog_items (catalog_type, code, label, parent_id, is_active, sort_order)
			VALUES ($1, $2, $3, $4::bigint, FALSE, 9000) RETURNING id`,
			catalogType, fmt.Sprintf("IT_%s_%d_%d", catalogType[:3], time.Now().UnixNano()%1_000_000_000, f.seq%1000),
			label, parent).Scan(&id); err != nil {
			f.t.Fatal(err)
		}
		f.catalog = append(f.catalog, id)
		return id
	}
	regional = item("REGIONAL", "Regional "+name, nil)
	for i := range n {
		tiendas = append(tiendas, item("TIENDA", fmt.Sprintf("Tienda %s %d", name, i+1), &regional))
	}
	return regional, tiendas
}

// letters convierte un número en letras, para armar nombres de cliente únicos
// (el nombre solo lleva letras).
func letters(n int64) string {
	var sb strings.Builder
	for _, d := range fmt.Sprint(n) {
		sb.WriteRune('A' + (d - '0'))
	}
	return sb.String()
}

// wantNotFound exige la respuesta de una solicitud que no existe, que es la
// misma para una fuera del alcance.
func wantNotFound(t *testing.T, what string, code int, out map[string]any) {
	t.Helper()
	e, _ := out["error"].(map[string]any)
	if code != http.StatusNotFound || e["code"] != "not_found" || e["message"] != "La solicitud no existe." || len(out) != 1 {
		t.Errorf("%s debía responder como una solicitud que no existe: %d %v", what, code, out)
	}
}

func errCode(out map[string]any) string {
	e, _ := out["error"].(map[string]any)
	code, _ := e["code"].(string)
	return code
}

// Búsqueda y detalle, rol por rol: un usuario de Call Center solo encuentra
// las solicitudes de su entidad y uno de tienda las de su regional, se busque
// por documento, teléfono, nombre o ID. Lo que está fuera del alcance se
// responde como no encontrado, con su historial. Coordinador y Administrador
// ven todo.
func TestBusquedaSoloEncuentraLoDelAlcance(t *testing.T) {
	f := newFixture(t, nil)
	tigo, coltel, labelTigo, labelColtel := f.testEntities()
	_, tiendasNorte := f.testRegional("Norte", 2)
	_, tiendasSur := f.testRegional("Sur", 1)
	creator := f.userAt(auth.RoleAsesorTienda, nil, &tiendasNorte[0])
	agent := f.user(auth.RoleAsesorCall, &tigo)

	// Una solicitud por cada combinación de entidad y regional, todas del
	// mismo cliente de nombre único. Una sigue sin cifrar, como las antiguas.
	nombre := "ZORAIDA ALCANCE " + letters(f.seq)
	leads := map[string]client{
		"Tigo/Norte":   f.lead(client{nombre: nombre, operacion: tigo, tienda: tiendasNorte[0], cifrada: true, estado: "RETOMAR", asignadaA: &agent}, creator),
		"Coltel/Norte": f.lead(client{nombre: nombre, operacion: coltel, tienda: tiendasNorte[1], cifrada: true}, creator),
		"Tigo/Sur":     f.lead(client{nombre: nombre, operacion: tigo, tienda: tiendasSur[0], cifrada: false}, creator),
		"Coltel/Sur":   f.lead(client{nombre: nombre, operacion: coltel, tienda: tiendasSur[0], cifrada: true, estado: "GESTIONADO"}, creator),
	}
	// Cada una con una línea de historial, para comprobar que tampoco viaja.
	for _, c := range leads {
		if _, err := f.a.pool.Exec(f.ctx, `
			INSERT INTO gestion_historial (solicitud_id, agent_id, accion, estado_anterior, estado_nuevo, observacion)
			VALUES ($1::bigint, $2::bigint, 'SEGUIMIENTO', 'EN_GESTION', 'EN_GESTION', 'Nota interna de la gestión')`, c.id, agent); err != nil {
			t.Fatal(err)
		}
	}
	todas := []string{"Coltel/Norte", "Coltel/Sur", "Tigo/Norte", "Tigo/Sur"}

	type viewer struct {
		name    string
		role    string
		entidad *int64
		tienda  *int64
		ve      []string
		// noDebeLeer: nombre de una entidad que no debe aparecer en nada de lo
		// que reciba.
		noDebeLeer string
	}
	viewers := []viewer{
		{"Administrador", auth.RoleAdministrador, nil, nil, todas, ""},
		{"Coordinador", auth.RoleCoordinador, nil, nil, todas, ""},
		{"Asesor Call Tigo", auth.RoleAsesorCall, &tigo, nil, []string{"Tigo/Norte", "Tigo/Sur"}, labelColtel},
		{"Asesor Call Coltel", auth.RoleAsesorCall, &coltel, nil, []string{"Coltel/Norte", "Coltel/Sur"}, labelTigo},
		{"Supervisor Call Tigo", auth.RoleSupervisorCall, &tigo, nil, []string{"Tigo/Norte", "Tigo/Sur"}, labelColtel},
		{"Supervisor Call Coltel", auth.RoleSupervisorCall, &coltel, nil, []string{"Coltel/Norte", "Coltel/Sur"}, labelTigo},
		{"Asesor Tienda del Norte", auth.RoleAsesorTienda, nil, &tiendasNorte[0], []string{"Coltel/Norte", "Tigo/Norte"}, "Regional Sur"},
		{"Asesor Tienda del Norte, otra tienda", auth.RoleAsesorTienda, nil, &tiendasNorte[1], []string{"Coltel/Norte", "Tigo/Norte"}, "Regional Sur"},
		{"Supervisor Tienda del Norte", auth.RoleSupervisorTienda, nil, &tiendasNorte[1], []string{"Coltel/Norte", "Tigo/Norte"}, "Regional Sur"},
		{"Asesor Tienda del Sur", auth.RoleAsesorTienda, nil, &tiendasSur[0], []string{"Coltel/Sur", "Tigo/Sur"}, "Regional Norte"},
		{"Supervisor Tienda del Sur", auth.RoleSupervisorTienda, nil, &tiendasSur[0], []string{"Coltel/Sur", "Tigo/Sur"}, "Regional Norte"},
		// La entidad no cuenta para un rol de tienda aunque la tenga guardada.
		{"Asesor Tienda del Sur con una entidad guardada", auth.RoleAsesorTienda, &tigo, &tiendasSur[0], []string{"Coltel/Sur", "Tigo/Sur"}, "Regional Norte"},
	}
	search := func(tok, by, q string) (map[int64]map[string]any, string) {
		t.Helper()
		code, out, raw := f.get(tok, "/api/search?"+url.Values{"q": {q}, "by": {by}}.Encode())
		if code != http.StatusOK {
			t.Fatalf("buscar %q (%s): %d %v", q, by, code, out)
		}
		return itemsOf(out), raw
	}
	// El detalle de una solicitud que no existe: la referencia para comparar.
	code, missing, missingRaw := f.get(f.token(creator, auth.RoleAsesorTienda), fmt.Sprintf("/api/search/solicitudes/%d", int64(1)<<60))
	wantNotFound(t, "el detalle de una solicitud inexistente", code, missing)

	for _, v := range viewers {
		t.Run(v.name, func(t *testing.T) {
			tok := f.token(f.userAt(v.role, v.entidad, v.tienda), v.role)
			var leido strings.Builder
			for key, c := range leads {
				visible := slices.Contains(v.ve, key)
				for _, s := range []struct{ nombre, by, q string }{
					{"documento", "documento", c.documento},
					{"teléfono de contacto", "telefono", c.telefono1},
					{"segundo teléfono", "telefono", c.telefono2},
					{"teléfono del QR", "telefono", c.qr},
					{"búsqueda libre por documento", "auto", c.documento},
					{"búsqueda libre por teléfono", "auto", c.telefono1},
					{"búsqueda libre por número de solicitud", "auto", fmt.Sprint(c.id)},
					{"número de solicitud", "id", fmt.Sprint(c.id)},
				} {
					items, raw := search(tok, s.by, s.q)
					leido.WriteString(raw)
					if _, found := items[c.id]; found != visible {
						t.Errorf("buscar la solicitud %s por %s: ¿encontrada? %v, se esperaba %v", key, s.nombre, found, visible)
					}
					// Buscando un dato exacto de una solicitud ajena no sale nada.
					if !visible && s.by != "auto" && len(items) != 0 {
						t.Errorf("buscar la solicitud %s por %s no debía traer resultados: %v", key, s.nombre, items)
					}
				}
				// Detalle e historial por ID.
				code, out, raw := f.get(tok, fmt.Sprintf("/api/search/solicitudes/%d", c.id))
				leido.WriteString(raw)
				if visible {
					hist, _ := out["historial"].([]any)
					if sol, _ := out["solicitud"].(map[string]any); code != http.StatusOK || sol["id"] != float64(c.id) || len(hist) != 1 {
						t.Errorf("detalle de la solicitud %s: %d %v", key, code, out)
					}
				} else {
					wantNotFound(t, "el detalle de la solicitud "+key, code, out)
					if raw != missingRaw {
						t.Errorf("el detalle de la solicitud %s no respondió igual que una inexistente: %s", key, raw)
					}
				}
			}
			// Por nombre salen todas las del cliente que estén a su alcance, y
			// solo esas. Con el nombre o con la búsqueda libre.
			for _, by := range []string{"nombre", "auto"} {
				items, raw := search(tok, by, strings.ToLower(nombre))
				leido.WriteString(raw)
				var got []string
				for key, c := range leads {
					if _, found := items[c.id]; found {
						got = append(got, key)
					}
				}
				slices.Sort(got)
				if !slices.Equal(got, v.ve) || len(items) != len(v.ve) {
					t.Errorf("buscar por nombre (%s) trajo %v (%d resultados), se esperaba %v", by, got, len(items), v.ve)
				}
			}
			// Nada de lo que recibió nombra lo que está fuera de su alcance.
			if v.noDebeLeer != "" && strings.Contains(leido.String(), v.noDebeLeer) {
				t.Errorf("viajó al navegador un dato de fuera de su alcance: %q", v.noDebeLeer)
			}
		})
	}

	// Un usuario de Call Center sin entidad (lo que era Mixto) no busca ni
	// consulta nada mientras Mixto esté desactivado.
	for _, role := range []string{auth.RoleAsesorCall, auth.RoleSupervisorCall} {
		tok := f.token(f.user(role, nil), role)
		c := leads["Tigo/Norte"]
		for _, target := range []string{
			"/api/search?" + url.Values{"q": {c.documento}, "by": {"documento"}}.Encode(),
			"/api/search?" + url.Values{"q": {nombre}}.Encode(),
			fmt.Sprintf("/api/search/solicitudes/%d", c.id),
		} {
			code, out, raw := f.get(tok, target)
			if e, _ := out["error"].(map[string]any); code != http.StatusForbidden || errCode(out) != "scope_unassigned" ||
				!strings.Contains(e["message"].(string), "entidad") || strings.Contains(raw, "items") {
				t.Errorf("%s sin entidad en %s debía responder 403 scope_unassigned: %d %v", role, target, code, out)
			}
		}
		// Con Mixto activado por configuración vuelve a ver todas las entidades.
		f.a.mixto = true
		items, _ := search(tok, "nombre", nombre)
		f.a.mixto = false
		if len(items) != len(leads) {
			t.Errorf("%s sin entidad y con Mixto activado debía encontrar las %d solicitudes: %d", role, len(leads), len(items))
		}
	}

	// El cambio de entidad aplica de inmediato, con la misma sesión.
	movil := f.user(auth.RoleAsesorCall, &tigo)
	tok := f.token(movil, auth.RoleAsesorCall)
	if items, _ := search(tok, "nombre", nombre); len(items) != 2 || items[leads["Tigo/Sur"].id] == nil {
		t.Fatalf("antes del cambio debía ver las dos de Tigo: %v", items)
	}
	if _, err := f.a.pool.Exec(f.ctx, `UPDATE users SET entidad_id = $2::bigint WHERE id = $1::bigint`, movil, coltel); err != nil {
		t.Fatal(err)
	}
	if items, _ := search(tok, "nombre", nombre); len(items) != 2 || items[leads["Coltel/Sur"].id] == nil || items[leads["Tigo/Sur"].id] != nil {
		t.Fatalf("tras pasar a Coltel debía ver solo las dos de Coltel: %v", items)
	}
	code, out, _ := f.get(tok, fmt.Sprintf("/api/search/solicitudes/%d", leads["Tigo/Sur"].id))
	wantNotFound(t, "el detalle de una solicitud de la entidad que ya no atiende", code, out)
}

// Informes del Supervisor Call: limitados a su entidad. No puede cambiar el
// filtro a otra (403) y solo ve la cola, los asesores y los conteos de la
// suya. Se prueba igual para las dos entidades.
func TestInformesDelSupervisorCallSoloSuEntidad(t *testing.T) {
	f := newFixture(t, nil)
	tigo, coltel, labelTigo, labelColtel := f.testEntities()
	creator := f.user(auth.RoleAsesorTienda, nil)
	deTigo, deColtel, sinEntidad := f.user(auth.RoleAsesorCall, &tigo), f.user(auth.RoleAsesorCall, &coltel), f.user(auth.RoleAsesorCall, nil)
	// Tigo: 3 pendientes y 1 cerrada. Coltel: 1 pendiente, 1 por retomar de su
	// asesor y 1 en gestión a nombre del asesor de Tigo (de antes de un cambio
	// de entidad).
	for range 3 {
		f.lead(client{operacion: tigo, cifrada: true}, creator)
	}
	f.lead(client{operacion: tigo, cifrada: true, estado: "GESTIONADO", asignadaA: &deTigo}, creator)
	f.lead(client{operacion: coltel, cifrada: true}, creator)
	f.lead(client{operacion: coltel, cifrada: true, estado: "RETOMAR", asignadaA: &deColtel}, creator)
	f.lead(client{operacion: coltel, cifrada: true, estado: "EN_GESTION", asignadaA: &deTigo}, creator)

	type general struct{ pendientes, enGestion, porRetomar, creadas, gestionadas float64 }
	read := func(tok, query string) map[string]any {
		t.Helper()
		code, out, _ := f.get(tok, "/api/reports/dashboard?"+query)
		if code != http.StatusOK {
			t.Fatalf("GET /api/reports/dashboard?%s: %d %v", query, code, out)
		}
		return out
	}
	generalOf := func(out map[string]any) general {
		g := out["general"].(map[string]any)
		return general{g["pendientes"].(float64), g["en_gestion"].(float64), g["por_retomar"].(float64),
			g["creadas_en_rango"].(float64), g["gestionadas_en_rango"].(float64)}
	}
	ids := func(out map[string]any, list, key string) map[int64]map[string]any {
		got := map[int64]map[string]any{}
		for _, raw := range out[list].([]any) {
			m := raw.(map[string]any)
			got[int64(m[key].(float64))] = m
		}
		return got
	}

	for _, c := range []struct {
		name               string
		propia, ajena      int64
		label, labelAjena  string
		want               general
		asesores, ausentes []int64
		// nombraLaOtra: el informe trae a un asesor de la otra entidad, con el
		// nombre de su entidad, porque tiene una gestión de esta a su nombre.
		nombraLaOtra bool
	}{
		// En Tigo no aparece el asesor de Coltel. En Coltel sí el de Tigo,
		// porque tiene una gestión de Coltel a su nombre.
		{"Tigo", tigo, coltel, labelTigo, labelColtel, general{3, 0, 0, 4, 1}, []int64{deTigo}, []int64{deColtel, sinEntidad}, false},
		{"Coltel", coltel, tigo, labelColtel, labelTigo, general{1, 1, 1, 3, 0}, []int64{deColtel, deTigo}, []int64{sinEntidad}, true},
	} {
		t.Run("Supervisor Call "+c.name, func(t *testing.T) {
			sup := f.token(f.user(auth.RoleSupervisorCall, &c.propia), auth.RoleSupervisorCall)
			for _, query := range []string{"range=today", "range=30d", "range=today&entidad=" + fmt.Sprint(c.propia)} {
				out := read(sup, query)
				if got := generalOf(out); got != c.want {
					t.Errorf("%s: general = %+v, se esperaba %+v", query, got, c.want)
				}
				if out["entidad_id"] != float64(c.propia) || out["entidad"] != c.label || out["entidad_fija"] != true ||
					out["regional_scope_id"] != nil || out["tienda_scope_id"] != nil {
					t.Errorf("%s: el informe debía quedar fijo en su entidad: %v %v %v", query, out["entidad_id"], out["entidad"], out["entidad_fija"])
				}
				// La cola por entidad: solo la suya.
				colas := ids(out, "cola_por_entidad", "entidad_id")
				if len(colas) != 1 || colas[c.propia] == nil || colas[c.propia]["pendientes"] != c.want.pendientes ||
					colas[c.propia]["asesores"] != float64(1) {
					t.Errorf("%s: la cola por entidad debía traer solo la suya: %v", query, colas)
				}
				// Los asesores: los de su entidad y quien tenga gestiones en ella.
				agentes := ids(out, "agentes", "agent_id")
				if len(agentes) != len(c.asesores) {
					t.Errorf("%s: debía ver %d asesores: %v", query, len(c.asesores), agentes)
				}
				for _, id := range c.asesores {
					if agentes[id] == nil {
						t.Errorf("%s: falta el asesor %d", query, id)
					}
				}
				for _, id := range c.ausentes {
					if agentes[id] != nil {
						t.Errorf("%s: no debía ver al asesor %d, que no atiende su entidad: %v", query, id, agentes[id])
					}
				}
				// Lo registrado por tienda y por asesor de tienda: solo lo de su entidad.
				if got := ids(out, "asesores_tienda", "user_id")[creator]; got == nil || got["creadas"] != c.want.creadas {
					t.Errorf("%s: solicitudes de su entidad registradas por el asesor de tienda: %v, se esperaban %v", query, got, c.want.creadas)
				}
				// Los asesores sin entidad no cuentan para una entidad fija.
				if out["asesores_mixto"] != float64(0) {
					t.Errorf("%s: los asesores sin entidad no atienden su cola: %v", query, out["asesores_mixto"])
				}
			}
			// La gestión de otra entidad no se le cuenta a su asesor.
			if got := ids(read(sup, "range=today"), "agentes", "agent_id")[deTigo]; c.propia == tigo && (got["en_gestion"] != float64(0) || got["cerradas"] != float64(0)) {
				t.Errorf("al asesor de Tigo no se le debía contar aquí su gestión de Coltel: %v", got)
			}
			// Pedir otra entidad: 403, aunque se manipule la petición.
			code, out, raw := f.get(sup, "/api/reports/dashboard?entidad="+fmt.Sprint(c.ajena))
			if code != http.StatusForbidden || errCode(out) != "forbidden_scope" || strings.Contains(raw, c.labelAjena) {
				t.Errorf("pedir el informe de otra entidad debía responder 403 forbidden_scope: %d %v", code, out)
			}
			if code, _, _ := f.get(sup, "/api/reports/dashboard?entidad=abc"); code != http.StatusBadRequest {
				t.Errorf("una entidad inválida debía rechazarse: %d", code)
			}
			// Nada del informe nombra a la otra entidad, salvo como la entidad
			// del asesor que tiene una gestión de esta a su nombre.
			if _, _, raw := f.get(sup, "/api/reports/dashboard?range=30d"); !c.nombraLaOtra && strings.Contains(raw, c.labelAjena) {
				t.Errorf("el informe dejó ver la otra entidad (%s)", c.labelAjena)
			} else if c.nombraLaOtra && strings.Count(raw, c.labelAjena) != 1 {
				t.Errorf("la otra entidad (%s) solo debía salir como la del asesor que tiene una gestión de esta", c.labelAjena)
			}
		})
	}

	// Sin entidad y con Mixto desactivado: no hay informe.
	sinAlcance := f.token(f.user(auth.RoleSupervisorCall, nil), auth.RoleSupervisorCall)
	if code, out, _ := f.get(sinAlcance, "/api/reports/dashboard"); code != http.StatusForbidden || errCode(out) != "scope_unassigned" {
		t.Fatalf("un Supervisor Call sin entidad no debía ver informes: %d %v", code, out)
	}
	// Con Mixto activado ve todas las entidades y puede filtrar, y al
	// supervisor de Tigo le cuentan los asesores Mixto que apoyan su cola.
	f.a.mixto = true
	defer func() { f.a.mixto = false }()
	out := read(sinAlcance, "range=today")
	if out["entidad_fija"] != false || out["entidad_id"] != nil || generalOf(out).pendientes < 4 {
		t.Fatalf("con Mixto activado el supervisor sin entidad ve todas: %v", out["general"])
	}
	if got := generalOf(read(sinAlcance, "entidad="+fmt.Sprint(coltel))); got != (general{1, 1, 1, 3, 0}) {
		t.Fatalf("con Mixto activado puede filtrar por entidad: %+v", got)
	}
	supTigo := f.token(f.user(auth.RoleSupervisorCall, &tigo), auth.RoleSupervisorCall)
	out = read(supTigo, "range=today")
	if out["asesores_mixto"].(float64) < 1 || ids(out, "agentes", "agent_id")[sinEntidad] == nil || generalOf(out) != (general{3, 0, 0, 4, 1}) {
		t.Fatalf("con Mixto activado el Supervisor de Tigo sigue en su entidad y ve a los Mixto: %v", out["asesores_mixto"])
	}
}

// Informes del Supervisor Tienda: limitados a su regional (o solo a su tienda,
// con REPORT_SCOPE_SUPERVISOR_TIENDA=TIENDA). El Coordinador ve todas.
func TestInformesDelSupervisorTiendaSoloSuRegional(t *testing.T) {
	f := newFixture(t, nil)
	tigo, coltel, _, _ := f.testEntities()
	norte, tiendasNorte := f.testRegional("Norte", 2)
	sur, tiendasSur := f.testRegional("Sur", 1)
	asesorNorte1 := f.userAt(auth.RoleAsesorTienda, nil, &tiendasNorte[0])
	asesorNorte2 := f.userAt(auth.RoleAsesorTienda, nil, &tiendasNorte[1])
	asesorSur := f.userAt(auth.RoleAsesorTienda, nil, &tiendasSur[0])
	agent := f.user(auth.RoleAsesorCall, &tigo)
	// Norte: 2 pendientes de Tigo en la tienda 1 y 1 por retomar de Coltel en
	// la tienda 2. Sur: 3 pendientes, 1 en gestión y 1 cerrada que registró el
	// asesor del Norte cuando trabajaba en esa tienda.
	for range 2 {
		f.lead(client{operacion: tigo, tienda: tiendasNorte[0], cifrada: true}, asesorNorte1)
	}
	f.lead(client{operacion: coltel, tienda: tiendasNorte[1], cifrada: true, estado: "RETOMAR", asignadaA: &agent}, asesorNorte2)
	for range 3 {
		f.lead(client{operacion: coltel, tienda: tiendasSur[0], cifrada: true}, asesorSur)
	}
	f.lead(client{operacion: tigo, tienda: tiendasSur[0], cifrada: true, estado: "EN_GESTION", asignadaA: &agent}, asesorSur)
	f.lead(client{operacion: tigo, tienda: tiendasSur[0], cifrada: true, estado: "GESTIONADO"}, asesorNorte1)

	type general struct{ pendientes, enGestion, porRetomar, creadas float64 }
	read := func(tok, query string) (map[string]any, general) {
		t.Helper()
		code, out, _ := f.get(tok, "/api/reports/dashboard?"+query)
		if code != http.StatusOK {
			t.Fatalf("GET /api/reports/dashboard?%s: %d %v", query, code, out)
		}
		g := out["general"].(map[string]any)
		return out, general{g["pendientes"].(float64), g["en_gestion"].(float64), g["por_retomar"].(float64), g["creadas_en_rango"].(float64)}
	}
	rows := func(out map[string]any, list, key string) map[int64]map[string]any {
		got := map[int64]map[string]any{}
		for _, raw := range out[list].([]any) {
			m := raw.(map[string]any)
			got[int64(m[key].(float64))] = m
		}
		return got
	}
	supNorte := f.token(f.userAt(auth.RoleSupervisorTienda, nil, &tiendasNorte[0]), auth.RoleSupervisorTienda)
	supSur := f.token(f.userAt(auth.RoleSupervisorTienda, nil, &tiendasSur[0]), auth.RoleSupervisorTienda)

	// Regional Norte: sus dos tiendas y nada del Sur.
	out, g := read(supNorte, "range=today")
	if g != (general{2, 0, 1, 3}) || out["regional_scope_id"] != float64(norte) || out["tienda_scope_id"] != nil || out["entidad_fija"] != false {
		t.Fatalf("informe del Supervisor Tienda del Norte: %+v (regional %v, tienda %v)", g, out["regional_scope_id"], out["tienda_scope_id"])
	}
	tiendas := rows(out, "tiendas", "tienda_id")
	if len(tiendas) != 2 || tiendas[tiendasNorte[0]]["creadas"] != float64(2) || tiendas[tiendasNorte[0]]["pendientes"] != float64(2) ||
		tiendas[tiendasNorte[1]]["creadas"] != float64(1) || tiendas[tiendasNorte[1]]["por_retomar"] != float64(1) {
		t.Fatalf("debía ver las dos tiendas de su regional y solo esas: %v", tiendas)
	}
	// Al asesor solo se le cuenta lo que registró en esta regional.
	asesores := rows(out, "asesores_tienda", "user_id")
	if len(asesores) != 2 || asesores[asesorNorte1]["creadas"] != float64(2) || asesores[asesorNorte1]["gestionadas"] != float64(0) || asesores[asesorNorte2]["creadas"] != float64(1) || asesores[asesorSur] != nil {
		t.Fatalf("debía ver a los asesores de tienda de su regional y solo a ellos: %v", asesores)
	}
	// Al asesor de Call Center solo se le cuenta lo de esta regional.
	if got := rows(out, "agentes", "agent_id")[agent]; got == nil || got["por_retomar"] != float64(1) || got["en_gestion"] != float64(0) {
		t.Fatalf("gestiones del asesor dentro de la regional: %v", got)
	}
	// La cola por entidad cuenta solo lo de su regional.
	colas := rows(out, "cola_por_entidad", "entidad_id")
	if colas[tigo]["pendientes"] != float64(2) || colas[coltel]["pendientes"] != float64(0) || colas[coltel]["por_retomar"] != float64(1) {
		t.Fatalf("cola por entidad dentro de la regional: %v %v", colas[tigo], colas[coltel])
	}
	// Puede filtrar por entidad, siempre dentro de su regional.
	if _, g := read(supNorte, "entidad="+fmt.Sprint(coltel)); g != (general{0, 0, 1, 1}) {
		t.Fatalf("filtro por Coltel dentro de la regional: %+v", g)
	}
	// Nada del informe nombra la otra regional ni sus tiendas.
	if _, _, raw := f.get(supNorte, "/api/reports/dashboard?range=30d"); strings.Contains(raw, "Regional Sur") || strings.Contains(raw, "Tienda Sur") {
		t.Fatal("el informe del Norte dejó ver la regional del Sur")
	}

	// Regional Sur.
	out, g = read(supSur, "range=today")
	if g != (general{3, 1, 0, 5}) || out["regional_scope_id"] != float64(sur) || len(rows(out, "tiendas", "tienda_id")) != 1 {
		t.Fatalf("informe del Supervisor Tienda del Sur: %+v", g)
	}
	// El asesor que ya no es de esta regional no aparece, aunque registró una aquí.
	if asesores := rows(out, "asesores_tienda", "user_id"); len(asesores) != 1 || asesores[asesorSur]["creadas"] != float64(4) {
		t.Fatalf("asesores de tienda de la regional del Sur: %v", asesores)
	}
	if got := rows(out, "agentes", "agent_id")[agent]; got["por_retomar"] != float64(0) || got["en_gestion"] != float64(1) {
		t.Fatalf("gestiones del asesor dentro de la regional del Sur: %v", got)
	}

	// Con el alcance por tienda (configuración), solo su tienda.
	f.a.supervisorTiendaOwnStore = true
	out, g = read(supNorte, "range=today")
	f.a.supervisorTiendaOwnStore = false
	tiendas = rows(out, "tiendas", "tienda_id")
	if g != (general{2, 0, 0, 2}) || out["tienda_scope_id"] != float64(tiendasNorte[0]) || out["regional_scope_id"] != nil ||
		len(tiendas) != 1 || tiendas[tiendasNorte[0]] == nil || rows(out, "asesores_tienda", "user_id")[asesorNorte2] != nil ||
		rows(out, "asesores_tienda", "user_id")[asesorNorte1]["creadas"] != float64(2) {
		t.Fatalf("con el alcance por tienda debía ver solo su tienda: %+v %v", g, tiendas)
	}

	// El Coordinador ve todas las regionales.
	out, g = read(f.token(f.user(auth.RoleCoordinador, nil), auth.RoleCoordinador), "range=today")
	tiendas = rows(out, "tiendas", "tienda_id")
	if g.pendientes < 5 || g.creadas < 8 || rows(out, "asesores_tienda", "user_id")[asesorNorte1]["creadas"] != float64(3) || out["regional_scope_id"] != nil || tiendas[tiendasNorte[0]] == nil || tiendas[tiendasSur[0]] == nil {
		t.Fatalf("el Coordinador debía ver todas las regionales: %+v", g)
	}
}

// La copia en caché del informe es por alcance: lo que se calculó para una
// entidad o una regional nunca se le sirve a otra.
func TestLaCacheDeInformesEsPorAlcance(t *testing.T) {
	f := newFixture(t, nil)
	f.a.cache = httpx.NewTTLCache[*dashboard](time.Minute)
	tigo, coltel, _, _ := f.testEntities()
	_, tiendasNorte := f.testRegional("Norte", 1)
	_, tiendasSur := f.testRegional("Sur", 1)
	creator := f.userAt(auth.RoleAsesorTienda, nil, &tiendasNorte[0])
	for range 2 {
		f.lead(client{operacion: tigo, tienda: tiendasNorte[0], cifrada: true}, creator)
	}
	f.lead(client{operacion: coltel, tienda: tiendasSur[0], cifrada: true}, creator)

	pendientes := func(role string, entidad, tienda *int64, query string) float64 {
		t.Helper()
		code, out, _ := f.get(f.token(f.userAt(role, entidad, tienda), role), "/api/reports/dashboard?"+query)
		if code != http.StatusOK {
			t.Fatalf("informe como %s: %d %v", role, code, out)
		}
		return out["general"].(map[string]any)["pendientes"].(float64)
	}
	// Dos pasadas: la segunda sale de la caché y debe decir lo mismo.
	for pass := range 2 {
		for name, c := range map[string]struct {
			role            string
			entidad, tienda *int64
			query           string
			want            float64
		}{
			"Supervisor Call Tigo":          {auth.RoleSupervisorCall, &tigo, nil, "", 2},
			"Supervisor Call Coltel":        {auth.RoleSupervisorCall, &coltel, nil, "", 1},
			"Supervisor Tienda del Norte":   {auth.RoleSupervisorTienda, nil, &tiendasNorte[0], "", 2},
			"Supervisor Tienda del Sur":     {auth.RoleSupervisorTienda, nil, &tiendasSur[0], "", 1},
			"Coordinador filtrando Tigo":    {auth.RoleCoordinador, nil, nil, "entidad=" + fmt.Sprint(tigo), 2},
			"Coordinador filtrando Coltel":  {auth.RoleCoordinador, nil, nil, "entidad=" + fmt.Sprint(coltel), 1},
			"Supervisor del Norte y Coltel": {auth.RoleSupervisorTienda, nil, &tiendasNorte[0], "entidad=" + fmt.Sprint(coltel), 0},
		} {
			if got := pendientes(c.role, c.entidad, c.tienda, c.query); got != c.want {
				t.Errorf("pasada %d, %s: %v pendientes, se esperaban %v", pass+1, name, got, c.want)
			}
		}
		if got := pendientes(auth.RoleCoordinador, nil, nil, ""); got < 3 {
			t.Errorf("pasada %d, Coordinador: %v pendientes, se esperaban al menos 3", pass+1, got)
		}
	}
}
