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

// Pruebas de la entidad por usuario: Tigo, Coltel o Mixto.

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

// Al crear o editar un usuario se le asigna la entidad. Los supervisores
// autorizados la cambian en cualquier momento, por ejemplo a Mixto.
func TestEntidadPorUsuario(t *testing.T) {
	a, ctx, f := permissionsFixture(t)
	h := serve(a)
	tienda := anyStore(t, a, ctx)
	toks, _ := f.tokens(tienda)
	supCall := toks[auth.RoleSupervisorCall]
	tigo, coltel := operations(t, a, ctx)

	cedula := func() string {
		c := fmt.Sprintf("%d%02d", f.base, f.next)
		f.next++
		return c
	}
	create := func(tok, role string, extra map[string]any) (int, map[string]any) {
		t.Helper()
		body := map[string]any{"username": cedula(), "full_name": "Agente " + f.tag + " Entidad", "role": role}
		for k, v := range extra {
			body[k] = v
		}
		code, out := request(t, h, tok, http.MethodPost, "/api/users", body)
		if u, ok := out["user"].(map[string]any); ok {
			f.ids = append(f.ids, int64(u["id"].(float64)))
			return code, u
		}
		return code, out
	}

	// El Supervisor Call crea un asesor de Tigo.
	code, u := create(supCall, auth.RoleAsesorCall, map[string]any{"entidad_id": tigo})
	if code != http.StatusCreated || u["entidad_id"] != float64(tigo) || u["entidad"] != "Tigo" {
		t.Fatalf("crear asesor de Tigo: %d %v", code, u)
	}
	asesorTigo := int64(u["id"].(float64))
	// Sin entidad queda en Mixto: atiende todas las operaciones.
	code, u = create(supCall, auth.RoleAsesorCall, nil)
	if code != http.StatusCreated || u["entidad_id"] != nil || u["entidad"] != nil {
		t.Fatalf("crear asesor sin entidad debía quedar en Mixto: %d %v", code, u)
	}
	asesorMixto := int64(u["id"].(float64))
	code, u = create(supCall, auth.RoleAsesorCall, map[string]any{"entidad_id": coltel})
	if code != http.StatusCreated || u["entidad"] != "Coltel" {
		t.Fatalf("crear asesor de Coltel: %d %v", code, u)
	}
	// La entidad debe ser una operación del catálogo activo.
	for _, bad := range []int64{*tienda, 1 << 60} {
		code, out := create(supCall, auth.RoleAsesorCall, map[string]any{"entidad_id": bad})
		e, _ := out["error"].(map[string]any)
		fields, _ := e["fields"].(map[string]any)
		if code != http.StatusUnprocessableEntity || fields["entidad_id"] == nil {
			t.Fatalf("entidad %d debía rechazarse: %d %v", bad, code, out)
		}
	}
	// El asesor de tienda también lleva entidad (la crea el Coordinador): no le
	// limita lo que registra, pero queda asignada.
	code, u = create(toks[auth.RoleCoordinador], auth.RoleAsesorTienda, map[string]any{"entidad_id": coltel, "tienda_id": *tienda})
	if code != http.StatusCreated || u["entidad"] != "Coltel" {
		t.Fatalf("crear asesor de tienda con entidad: %d %v", code, u)
	}

	patch := func(tok string, id int64, body map[string]any) (int, map[string]any) {
		t.Helper()
		code, out := request(t, h, tok, http.MethodPatch, fmt.Sprintf("/api/users/%d", id), body)
		if u, ok := out["user"].(map[string]any); ok {
			return code, u
		}
		return code, out
	}
	// Pasar a Mixto para apoyar una cola represada: entidad_id en null.
	code, u = patch(supCall, asesorTigo, map[string]any{"entidad_id": nil})
	if code != http.StatusOK || u["entidad_id"] != nil {
		t.Fatalf("pasar a Mixto: %d %v", code, u)
	}
	// Editar otro dato sin enviar la entidad no la toca.
	if code, u = patch(supCall, asesorTigo, map[string]any{"entidad_id": coltel}); code != http.StatusOK || u["entidad"] != "Coltel" {
		t.Fatalf("pasar a Coltel: %d %v", code, u)
	}
	code, u = patch(supCall, asesorTigo, map[string]any{"full_name": "Agente " + f.tag + " Entidad Dos"})
	if name, _ := u["full_name"].(string); code != http.StatusOK || u["entidad"] != "Coltel" ||
		!strings.EqualFold(name, "Agente "+f.tag+" Entidad Dos") {
		t.Fatalf("editar el nombre no debía cambiar la entidad: %d %v", code, u)
	}
	if code, out := patch(supCall, asesorTigo, map[string]any{"entidad_id": *tienda}); code != http.StatusUnprocessableEntity {
		t.Fatalf("una entidad que no es operación debía rechazarse: %d %v", code, out)
	}
	// Quien no administra usuarios no cambia entidades: ni el asesor la suya ni
	// el Supervisor Tienda, que ya no tiene el módulo.
	for _, role := range []string{auth.RoleAsesorCall, auth.RoleAsesorTienda, auth.RoleSupervisorTienda} {
		if code, _ := patch(toks[role], asesorMixto, map[string]any{"entidad_id": tigo}); code != http.StatusForbidden {
			t.Fatalf("%s no debía poder cambiar la entidad de un asesor: %d", role, code)
		}
	}

	// El listado muestra la entidad y filtra por ella.
	list := func(entidad string) map[int64]any {
		t.Helper()
		params := url.Values{"q": {f.tag + " entidad"}, "page_size": {"100"}}
		if entidad != "" {
			params.Set("entidad", entidad)
		}
		code, out := request(t, h, toks[auth.RoleAdministrador], http.MethodGet, "/api/users?"+params.Encode(), nil)
		if code != http.StatusOK {
			t.Fatalf("listar usuarios: %d %v", code, out)
		}
		got := map[int64]any{}
		for _, raw := range out["users"].([]any) {
			u := raw.(map[string]any)
			got[int64(u["id"].(float64))] = u["entidad"]
		}
		return got
	}
	if all := list(""); len(all) != 4 || all[asesorTigo] != "Coltel" || all[asesorMixto] != nil {
		t.Fatalf("listado con entidad: %v", all)
	}
	if got := list(fmt.Sprint(coltel)); len(got) != 3 {
		t.Fatalf("filtro por Coltel: %v", got)
	}
	if got := list(fmt.Sprint(tigo)); len(got) != 0 {
		t.Fatalf("filtro por Tigo: %v", got)
	}
	if got := list("mixto"); len(got) != 1 || got[asesorMixto] != nil {
		t.Fatalf("filtro por Mixto: %v", got)
	}
	if _, ok := list("mixto")[asesorMixto]; !ok {
		t.Fatal("el filtro por Mixto debía traer al asesor sin entidad")
	}

	// Los usuarios que ya existían quedan en Mixto: la columna no tiene valor
	// por defecto distinto de vacío.
	var def *string
	if err := a.pool.QueryRow(ctx, `
		SELECT column_default FROM information_schema.columns
		 WHERE table_name = 'users' AND column_name = 'entidad_id'`).Scan(&def); err != nil || def != nil {
		t.Fatalf("entidad_id debía quedar vacía (Mixto) por defecto: %v %v", def, err)
	}
}
