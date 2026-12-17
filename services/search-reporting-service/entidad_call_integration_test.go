package main

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
)

// Pruebas del alcance por entidad de Call Center (ABAI, Emtelco y la general)
// y del motivo de escalamiento en Búsqueda e Informes. Usan la misma base y
// la misma variable TEST_DATABASE_URL que las demás pruebas del servicio.

// motivos devuelve dos motivos de escalamiento del catálogo y «Otro motivo».
func (f *fixture) motivos() (corte, noEscucha, otro int64) {
	f.t.Helper()
	if err := f.a.pool.QueryRow(f.ctx, `
		SELECT (SELECT id FROM catalog_items WHERE catalog_type = 'MOTIVO_ESCALAMIENTO' AND code = 'CORTE_ANTES_DE_OPCION'),
		       (SELECT id FROM catalog_items WHERE catalog_type = 'MOTIVO_ESCALAMIENTO' AND code = 'ASESOR_NO_ESCUCHA'),
		       (SELECT id FROM catalog_items WHERE catalog_type = 'MOTIVO_ESCALAMIENTO' AND code = 'OTRO_MOTIVO')`).
		Scan(&corte, &noEscucha, &otro); err != nil {
		f.t.Fatalf("faltan los motivos de escalamiento en el catálogo: %v", err)
	}
	return corte, noEscucha, otro
}

// Un Supervisor o Asesor Call de ABAI no encuentra en Búsqueda, ni abre por su
// número, una solicitud que tiene o cerró Emtelco, y al revés. Las que nadie
// ha tomado las ven los dos. La entidad general, el Administrador y el Líder
// ven todas y pueden filtrar por entidad.
func TestBusquedaPorEntidadDeCallCenter(t *testing.T) {
	f := newFixture(t, nil)
	op, _, _, _ := f.testEntities()
	abai, emtelco, general := f.callEntities()
	corte, _, otro := f.motivos()
	creator := f.user(auth.RoleAsesorTienda, nil)
	asesorAbai := f.callUser(auth.RoleAsesorCall, op, &abai)
	asesorEmtelco := f.callUser(auth.RoleAsesorCall, op, &emtelco)

	nombre := "YOLANDA ENTIDAD " + letters(f.seq)
	leads := map[string]client{
		"pendiente":         f.lead(client{nombre: nombre, operacion: op, cifrada: true, motivoEscalamiento: corte}, creator),
		"en ABAI":           f.lead(client{nombre: nombre, operacion: op, cifrada: true, estado: "RETOMAR", asignadaA: &asesorAbai, motivoEscalamiento: otro, motivoEscalamientoOtro: "El menú se repite"}, creator),
		"cerrada ABAI":      f.lead(client{nombre: nombre, operacion: op, cifrada: true, estado: "GESTIONADO", asignadaA: &asesorAbai}, creator),
		"en Emtelco":        f.lead(client{nombre: nombre, operacion: op, cifrada: true, estado: "EN_GESTION", asignadaA: &asesorEmtelco}, creator),
		"cerrada Emtelco":   f.lead(client{nombre: nombre, operacion: op, cifrada: true, estado: "GESTIONADO", asignadaA: &asesorEmtelco}, creator),
		"en Emtelco, vieja": f.lead(client{nombre: nombre, operacion: op, cifrada: false, estado: "RETOMAR", asignadaA: &asesorEmtelco}, creator),
	}
	todas := []string{"cerrada ABAI", "cerrada Emtelco", "en ABAI", "en Emtelco", "en Emtelco, vieja", "pendiente"}
	deAbai := []string{"cerrada ABAI", "en ABAI", "pendiente"}
	deEmtelco := []string{"cerrada Emtelco", "en Emtelco", "en Emtelco, vieja", "pendiente"}

	search := func(tok string, extra url.Values) (int, map[string]any, string) {
		t.Helper()
		q := url.Values{"q": {nombre}, "by": {"nombre"}}
		for k, v := range extra {
			q[k] = v
		}
		return f.get(tok, "/api/search?"+q.Encode())
	}
	found := func(out map[string]any) []string {
		items := itemsOf(out)
		var got []string
		for name, c := range leads {
			if items[c.id] != nil {
				got = append(got, name)
			}
		}
		slices.Sort(got)
		return got
	}

	type viewer struct {
		name        string
		tok         string
		ve          []string
		entidadFija *int64
	}
	viewers := []viewer{
		{"Supervisor Call de ABAI", f.token(f.callUser(auth.RoleSupervisorCall, op, &abai), auth.RoleSupervisorCall), deAbai, &abai},
		{"Asesor Call de ABAI", f.token(asesorAbai, auth.RoleAsesorCall), deAbai, &abai},
		{"Supervisor Call de Emtelco", f.token(f.callUser(auth.RoleSupervisorCall, op, &emtelco), auth.RoleSupervisorCall), deEmtelco, &emtelco},
		{"Asesor Call de Emtelco", f.token(asesorEmtelco, auth.RoleAsesorCall), deEmtelco, &emtelco},
		{"Supervisor Call de la entidad general", f.token(f.callUser(auth.RoleSupervisorCall, op, &general), auth.RoleSupervisorCall), todas, nil},
		{"Administrador", f.token(f.user(auth.RoleAdministrador, nil), auth.RoleAdministrador), todas, nil},
		{"Líder", f.token(f.user(auth.RoleLider, nil), auth.RoleLider), todas, nil},
		{"Asesor Tienda", f.token(creator, auth.RoleAsesorTienda), todas, nil},
	}
	for _, v := range viewers {
		t.Run(v.name, func(t *testing.T) {
			code, out, raw := search(v.tok, nil)
			if code != http.StatusOK {
				t.Fatalf("buscar: %d %v", code, out)
			}
			if got := found(out); !slices.Equal(got, v.ve) {
				t.Fatalf("debía encontrar %v, encontró %v", v.ve, got)
			}
			for name, c := range leads {
				visible := slices.Contains(v.ve, name)
				// Ni el número de una solicitud de la otra entidad viaja.
				if !visible && strings.Contains(raw, fmt.Sprintf(`"id":%d,`, c.id)) {
					t.Errorf("la búsqueda dejó ver la solicitud %q de la otra entidad", name)
				}
				// El detalle por número: el mismo 404 que una que no existe.
				code, out, rawDetail := f.get(v.tok, fmt.Sprintf("/api/search/solicitudes/%d", c.id))
				if visible && code != http.StatusOK {
					t.Errorf("el detalle de %q debía abrirse: %d %v", name, code, out)
				}
				if !visible {
					wantNotFound(t, "el detalle de "+name, code, out)
					if strings.Contains(rawDetail, c.documento) || strings.Contains(rawDetail, "Nota") {
						t.Errorf("el rechazo del detalle de %q dejó viajar datos", name)
					}
				}
			}
			// Filtro por entidad: quien está limitado solo puede pedir la suya.
			for _, e := range []int64{abai, emtelco} {
				code, out, raw := search(v.tok, url.Values{"entidad_call": {fmt.Sprint(e)}})
				if v.entidadFija != nil && *v.entidadFija != e {
					if code != http.StatusForbidden || errCode(out) != "forbidden_scope" {
						t.Errorf("pedir la otra entidad debía responder 403 forbidden_scope: %d %v", code, out)
					}
					for _, c := range leads {
						if strings.Contains(raw, fmt.Sprintf(`"id":%d,`, c.id)) {
							t.Errorf("el rechazo dejó ver la solicitud %d", c.id)
						}
					}
					continue
				}
				// Con el filtro salen las que tiene o cerró esa entidad.
				want := []string{"cerrada ABAI", "en ABAI"}
				if e == emtelco {
					want = []string{"cerrada Emtelco", "en Emtelco", "en Emtelco, vieja"}
				}
				if got := found(out); code != http.StatusOK || !slices.Equal(got, want) {
					t.Errorf("filtro por entidad %d: debía traer %v, trajo %v (%d)", e, want, got, code)
				}
			}
		})
	}

	// El motivo de escalamiento viaja en la búsqueda y en el detalle.
	_, out, _ := search(viewers[0].tok, nil)
	items := itemsOf(out)
	if got := items[leads["pendiente"].id]; got["motivo_escalamiento"] != "La llamada se corta antes de elegir una opción" ||
		got["motivo_escalamiento_id"] != float64(corte) || got["entidad_call"] != nil {
		t.Errorf("la pendiente debía traer su motivo y ninguna entidad: %v", got)
	}
	if got := items[leads["en ABAI"].id]; got["motivo_escalamiento"] != "Otro motivo" ||
		got["motivo_escalamiento_otro"] != "El menú se repite" || got["entidad_call"] != "ABAI" || got["entidad_call_id"] != float64(abai) {
		t.Errorf("la de ABAI debía traer el otro motivo y su entidad: %v", got)
	}
	code, out, _ := f.get(viewers[0].tok, fmt.Sprintf("/api/search/solicitudes/%d", leads["en ABAI"].id))
	if s, _ := out["solicitud"].(map[string]any); code != http.StatusOK || s["motivo_escalamiento_otro"] != "El menú se repite" {
		t.Errorf("el detalle debía traer el motivo de escalamiento: %d %v", code, out)
	}

	// Un usuario de Call Center sin entidad asignada no busca nada.
	sin := f.token(f.callUser(auth.RoleSupervisorCall, op, nil), auth.RoleSupervisorCall)
	if code, out, _ := search(sin, nil); code != http.StatusForbidden || errCode(out) != "scope_unassigned" {
		t.Errorf("sin entidad de Call Center debía responder 403 scope_unassigned: %d %v", code, out)
	}
	if code, out, _ := f.get(sin, fmt.Sprintf("/api/search/solicitudes/%d", leads["pendiente"].id)); code != http.StatusForbidden {
		t.Errorf("sin entidad de Call Center no debía abrir un detalle: %d %v", code, out)
	}
	// Un valor de filtro que no es una entidad se rechaza.
	if code, out, _ := search(viewers[5].tok, url.Values{"entidad_call": {fmt.Sprint(op)}}); code != http.StatusBadRequest {
		t.Errorf("filtrar por algo que no es una entidad de Call Center: %d %v", code, out)
	}
}

// Los informes de un Supervisor Call de un aliado quedan fijos en su entidad:
// cuenta lo que nadie ha tomado (la cola es compartida) y lo que tiene o cerró
// su entidad, y ve solo a sus asesores. Pedir otra entidad responde 403. La
// entidad general, el Administrador y el Líder ven todo y pueden filtrar. La
// distribución por motivo de escalamiento y su filtro respetan ese alcance.
func TestInformesPorEntidadDeCallCenterYMotivo(t *testing.T) {
	f := newFixture(t, nil)
	op, _, _, _ := f.testEntities()
	abai, emtelco, general := f.callEntities()
	corte, noEscucha, otro := f.motivos()
	creator := f.user(auth.RoleAsesorTienda, nil)
	asesorAbai := f.callUser(auth.RoleAsesorCall, op, &abai)
	asesorEmtelco := f.callUser(auth.RoleAsesorCall, op, &emtelco)

	// Sin tomar: 2 (corte, otro). ABAI: 1 en gestión (corte) y 1 cerrada (no
	// escucha). Emtelco: 1 por retomar (corte), 2 cerradas (otro, no escucha).
	f.lead(client{operacion: op, cifrada: true, motivoEscalamiento: corte}, creator)
	f.lead(client{operacion: op, cifrada: true, motivoEscalamiento: otro, motivoEscalamientoOtro: "El menú se repite"}, creator)
	f.lead(client{operacion: op, cifrada: true, estado: "EN_GESTION", asignadaA: &asesorAbai, motivoEscalamiento: corte}, creator)
	f.lead(client{operacion: op, cifrada: true, estado: "GESTIONADO", asignadaA: &asesorAbai, motivoEscalamiento: noEscucha}, creator)
	f.lead(client{operacion: op, cifrada: true, estado: "RETOMAR", asignadaA: &asesorEmtelco, motivoEscalamiento: corte}, creator)
	f.lead(client{operacion: op, cifrada: true, estado: "GESTIONADO", asignadaA: &asesorEmtelco, motivoEscalamiento: otro, motivoEscalamientoOtro: "Tono de ocupado"}, creator)
	f.lead(client{operacion: op, cifrada: true, estado: "GESTIONADO", asignadaA: &asesorEmtelco, motivoEscalamiento: noEscucha}, creator)

	type general5 struct{ pendientes, enGestion, porRetomar, creadas, gestionadas float64 }
	read := func(tok, query string) (int, map[string]any) {
		t.Helper()
		code, out, _ := f.get(tok, "/api/reports/dashboard?entidad="+fmt.Sprint(op)+"&"+query)
		return code, out
	}
	generalOf := func(out map[string]any) general5 {
		g := out["general"].(map[string]any)
		return general5{g["pendientes"].(float64), g["en_gestion"].(float64), g["por_retomar"].(float64),
			g["creadas_en_rango"].(float64), g["gestionadas_en_rango"].(float64)}
	}
	motivosOf := func(out map[string]any) map[int64]float64 {
		got := map[int64]float64{}
		for _, raw := range out["por_motivo_escalamiento"].([]any) {
			m := raw.(map[string]any)
			got[int64(m["id"].(float64))] = m["cantidad"].(float64)
			if m["motivo"] == "" || m["motivo"] == nil {
				t.Errorf("la distribución debe traer el nombre del motivo: %v", m)
			}
		}
		return got
	}
	agentesOf := func(out map[string]any) map[int64]map[string]any {
		got := map[int64]map[string]any{}
		for _, raw := range out["agentes"].([]any) {
			m := raw.(map[string]any)
			got[int64(m["agent_id"].(float64))] = m
		}
		return got
	}
	equalMotivos := func(got, want map[int64]float64) bool {
		if len(got) != len(want) {
			return false
		}
		for k, v := range want {
			if got[k] != v {
				return false
			}
		}
		return true
	}

	for _, c := range []struct {
		name           string
		propia, ajena  int64
		label          string
		want           general5
		motivos        map[int64]float64
		suyo, delOtro  int64
		conFiltroCorte general5
	}{
		{"ABAI", abai, emtelco, "ABAI", general5{2, 1, 0, 4, 1},
			map[int64]float64{corte: 2, otro: 1, noEscucha: 1}, asesorAbai, asesorEmtelco, general5{1, 1, 0, 2, 0}},
		{"Emtelco", emtelco, abai, "Emtelco", general5{2, 0, 1, 5, 2},
			map[int64]float64{corte: 2, otro: 2, noEscucha: 1}, asesorEmtelco, asesorAbai, general5{1, 0, 1, 2, 0}},
	} {
		t.Run("Supervisor Call de "+c.name, func(t *testing.T) {
			sup := f.token(f.callUser(auth.RoleSupervisorCall, op, &c.propia), auth.RoleSupervisorCall)
			for _, query := range []string{"range=today", "range=today&entidad_call=" + fmt.Sprint(c.propia)} {
				code, out := read(sup, query)
				if code != http.StatusOK {
					t.Fatalf("%s: %d %v", query, code, out)
				}
				if got := generalOf(out); got != c.want {
					t.Errorf("%s: general = %+v, se esperaba %+v", query, got, c.want)
				}
				if out["entidad_call_id"] != float64(c.propia) || out["entidad_call"] != c.label || out["entidad_call_fija"] != true {
					t.Errorf("%s: el informe debía quedar fijo en su entidad: %v %v %v", query,
						out["entidad_call_id"], out["entidad_call"], out["entidad_call_fija"])
				}
				if got := motivosOf(out); !equalMotivos(got, c.motivos) {
					t.Errorf("%s: distribución por motivo = %v, se esperaba %v", query, got, c.motivos)
				}
				agentes := agentesOf(out)
				if agentes[c.suyo] == nil || agentes[c.delOtro] != nil {
					t.Errorf("%s: debía ver a su asesor y no al de la otra entidad: %v", query, agentes)
				}
				if agentes[c.suyo] != nil && agentes[c.suyo]["entidad_call"] != c.label {
					t.Errorf("%s: el asesor debía salir con su entidad: %v", query, agentes[c.suyo])
				}
			}
			// Pedir la otra entidad: 403, sin datos.
			code, out := read(sup, "range=today&entidad_call="+fmt.Sprint(c.ajena))
			if code != http.StatusForbidden || errCode(out) != "forbidden_scope" || out["general"] != nil {
				t.Errorf("pedir los informes de la otra entidad debía responder 403 forbidden_scope: %d %v", code, out)
			}
			// El filtro por motivo se suma al alcance, no lo reemplaza.
			code, out = read(sup, "range=today&motivo_escalamiento="+fmt.Sprint(corte))
			if code != http.StatusOK {
				t.Fatalf("filtro por motivo: %d %v", code, out)
			}
			if got := generalOf(out); got != c.conFiltroCorte || out["motivo_escalamiento_id"] != float64(corte) ||
				out["motivo_escalamiento"] != "La llamada se corta antes de elegir una opción" {
				t.Errorf("con el filtro por motivo: general = %+v, se esperaba %+v (%v)", got, c.conFiltroCorte, out["motivo_escalamiento"])
			}
			// La distribución sigue completa con el filtro puesto, para poder
			// comparar los motivos entre sí.
			if got := motivosOf(out); !equalMotivos(got, c.motivos) {
				t.Errorf("la distribución no debe encogerse con el filtro por motivo: %v", got)
			}
		})
	}

	// Quien ve todo: sin filtro, las siete; con filtro, lo de esa entidad.
	for name, tok := range map[string]string{
		"Supervisor Call de la entidad general": f.token(f.callUser(auth.RoleSupervisorCall, op, &general), auth.RoleSupervisorCall),
		"Administrador":                         f.token(f.user(auth.RoleAdministrador, nil), auth.RoleAdministrador),
		"Líder":                                 f.token(f.user(auth.RoleLider, nil), auth.RoleLider),
	} {
		t.Run(name, func(t *testing.T) {
			code, out := read(tok, "range=today")
			if code != http.StatusOK {
				t.Fatalf("informe: %d %v", code, out)
			}
			if got, want := generalOf(out), (general5{2, 1, 1, 7, 3}); got != want {
				t.Errorf("general = %+v, se esperaba %+v", got, want)
			}
			if out["entidad_call_id"] != nil || out["entidad_call_fija"] != false {
				t.Errorf("no debía quedar fijo en una entidad: %v %v", out["entidad_call_id"], out["entidad_call_fija"])
			}
			if got, want := motivosOf(out), (map[int64]float64{corte: 3, otro: 2, noEscucha: 2}); !equalMotivos(got, want) {
				t.Errorf("distribución por motivo = %v, se esperaba %v", got, want)
			}
			agentes := agentesOf(out)
			if agentes[asesorAbai] == nil || agentes[asesorEmtelco] == nil {
				t.Errorf("debía ver a los asesores de las dos entidades: %v", agentes)
			}
			code, out = read(tok, "range=today&entidad_call="+fmt.Sprint(emtelco))
			if got, want := generalOf(out), (general5{2, 0, 1, 5, 2}); code != http.StatusOK || got != want ||
				out["entidad_call_id"] != float64(emtelco) || out["entidad_call_fija"] != false {
				t.Errorf("con filtro por Emtelco: %d general = %+v, se esperaba %+v", code, got, want)
			}
			if agentes := agentesOf(out); agentes[asesorEmtelco] == nil || agentes[asesorAbai] != nil {
				t.Errorf("con filtro por Emtelco debía ver solo a sus asesores: %v", agentes)
			}
			// Un filtro que no es de su catálogo se rechaza.
			if code, _ := read(tok, "range=today&motivo_escalamiento="+fmt.Sprint(abai)); code != http.StatusBadRequest {
				t.Errorf("un motivo que no es del catálogo debía rechazarse: %d", code)
			}
		})
	}

	// Sin entidad de Call Center asignada: no hay informe.
	sin := f.token(f.callUser(auth.RoleSupervisorCall, op, nil), auth.RoleSupervisorCall)
	if code, out := read(sin, "range=today"); code != http.StatusForbidden || errCode(out) != "scope_unassigned" {
		t.Errorf("sin entidad de Call Center debía responder 403 scope_unassigned: %d %v", code, out)
	}
}
