package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/dbschema"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
)

// Pruebas de integración de los catálogos nuevos: entidades de Call Center y
// motivos de escalamiento. Requieren una base con el esquema y los catálogos:
//
//	TEST_DATABASE_URL=postgres://... go test ./catalog-form-service/
//
// Sin la variable se omiten. Crean sus propios valores y los borran al terminar.
type catalogFixture struct {
	t      *testing.T
	a      *app
	ctx    context.Context
	h      http.Handler
	secret []byte
	actor  int64
	tag    int64
}

func newCatalogFixture(t *testing.T) *catalogFixture {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL no definida")
	}
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 4
	cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeExec
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if pending := dbschema.Apply(ctx, pool, append(dbschema.Common(), dbschema.Entities()...), time.Hour); len(pending) > 0 {
		t.Fatalf("la base de pruebas no quedó con el esquema actual: falta %q", pending[0].Name)
	}
	guard, err := auth.NewGuard(testSecret)
	if err != nil {
		t.Fatal(err)
	}
	a := &app{pool: pool, cache: httpx.NewTTLCache[httpx.Encoded](time.Minute)}
	f := &catalogFixture{t: t, a: a, ctx: ctx, h: a.routes(guard), secret: guard.Secret(), tag: time.Now().UnixNano() % 100_000_000}
	// Quien crea un valor queda como su autor: debe existir.
	if err := pool.QueryRow(ctx, `
		INSERT INTO users (username, password_hash, full_name, role) VALUES ($1, 'x', 'Catalogos De Prueba', 'ADMINISTRADOR')
		RETURNING id`, fmt.Sprintf("66%08d", f.tag)).Scan(&f.actor); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE entidad_call_id IN (SELECT id FROM catalog_items WHERE created_by_user_id = $1::bigint)`, f.actor)
		_, _ = pool.Exec(ctx, `DELETE FROM catalog_items WHERE created_by_user_id = $1::bigint`, f.actor)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id = $1::bigint`, f.actor)
	})
	return f
}

func (f *catalogFixture) token(role string) string {
	f.t.Helper()
	tok, _, err := auth.Sign(f.secret, auth.Claims{UserID: f.actor, Username: "1", Role: role, SessionID: "s"}, time.Minute)
	if err != nil {
		f.t.Fatal(err)
	}
	return tok
}

func (f *catalogFixture) call(role, method, path string, body any) (int, map[string]any) {
	f.t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			f.t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Authorization", "Bearer "+f.token(role))
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)
	out := map[string]any{}
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			f.t.Fatalf("%s %s: respuesta sin JSON: %s", method, path, rec.Body.String())
		}
	}
	return rec.Code, out
}

func itemOf(out map[string]any) map[string]any {
	it, _ := out["item"].(map[string]any)
	return it
}

func fieldError(out map[string]any, field string) string {
	e, _ := out["error"].(map[string]any)
	fields, _ := e["fields"].(map[string]any)
	msg, _ := fields[field].(string)
	return msg
}

// Las entidades de Call Center las crea y las edita solo el Administrador. El
// Líder, que administra los demás catálogos, recibe 403 aunque llame a la API
// directamente. Una entidad nueva queda disponible sin tocar código.
func TestEntidadesSoloLasAdministraElAdministrador(t *testing.T) {
	f := newCatalogFixture(t)
	nombre := fmt.Sprintf("  aliado   NUEVO %d ", f.tag)
	limpio := fmt.Sprintf("aliado NUEVO %d", f.tag)
	crear := map[string]any{"catalog_type": "ENTIDAD", "label": nombre}

	for _, role := range []string{auth.RoleLider, auth.RoleSupervisorCall, auth.RoleBack, auth.RoleAsesorCall} {
		if code, out := f.call(role, http.MethodPost, "/api/catalogs/items", crear); code != http.StatusForbidden {
			t.Errorf("crear una entidad como %s debía responder 403: %d %v", role, code, out)
		}
	}
	var n int
	if err := f.a.pool.QueryRow(f.ctx, `SELECT count(*) FROM catalog_items WHERE catalog_type = 'ENTIDAD' AND label = $1`, limpio).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("un rol sin permiso alcanzó a crear la entidad")
	}

	code, out := f.call(auth.RoleAdministrador, http.MethodPost, "/api/catalogs/items", crear)
	it := itemOf(out)
	if code != http.StatusCreated || it["label"] != limpio || it["catalog_type"] != "ENTIDAD" ||
		it["is_active"] != true || it["alcance_general"] != false {
		t.Fatalf("crear la entidad como Administrador: %d %v", code, out)
	}
	id := int64(it["id"].(float64))
	path := fmt.Sprintf("/api/catalogs/items/%d", id)
	// Repetida: se rechaza.
	if code, out := f.call(auth.RoleAdministrador, http.MethodPost, "/api/catalogs/items", crear); code != http.StatusUnprocessableEntity || fieldError(out, "label") == "" {
		t.Errorf("una entidad repetida debía rechazarse: %d %v", code, out)
	}
	// Queda en el catálogo activo que leen los formularios de usuarios.
	f.a.cache.Clear()
	code, out = f.call(auth.RoleSupervisorCall, http.MethodGet, "/api/catalogs", nil)
	found := false
	if cats, ok := out["catalogs"].(map[string]any); ok {
		for _, raw := range cats["ENTIDAD"].([]any) {
			if int64(raw.(map[string]any)["id"].(float64)) == id {
				found = true
			}
		}
	}
	if code != http.StatusOK || !found {
		t.Errorf("la entidad nueva debía salir en el catálogo activo: %d", code)
	}

	// Editarla: el Líder no puede ni renombrarla, ni desactivarla, ni darle
	// alcance general.
	for name, body := range map[string]map[string]any{
		"renombrar":       {"label": "Otro nombre"},
		"desactivar":      {"is_active": false},
		"alcance general": {"alcance_general": true},
	} {
		if code, out := f.call(auth.RoleLider, http.MethodPatch, path, body); code != http.StatusForbidden {
			t.Errorf("%s una entidad como Líder debía responder 403: %d %v", name, code, out)
		}
	}
	var label string
	var active, general bool
	if err := f.a.pool.QueryRow(f.ctx, `SELECT label, is_active, alcance_general FROM catalog_items WHERE id = $1::bigint`, id).
		Scan(&label, &active, &general); err != nil {
		t.Fatal(err)
	}
	if label != limpio || !active || general {
		t.Fatalf("los intentos del Líder no debían cambiar la entidad: %q %v %v", label, active, general)
	}
	if code, out := f.call(auth.RoleAdministrador, http.MethodPatch, path, map[string]any{"alcance_general": true}); code != http.StatusOK || itemOf(out)["alcance_general"] != true {
		t.Errorf("el Administrador debía poder darle alcance general: %d %v", code, out)
	}

	// Con usuarios activos no se desactiva; sin ellos, sí.
	var user int64
	if err := f.a.pool.QueryRow(f.ctx, `
		INSERT INTO users (username, password_hash, full_name, role, entidad_call_id)
		VALUES ($1, 'x', 'Asesor De La Entidad Nueva', 'ASESOR_CALL', $2::bigint) RETURNING id`,
		fmt.Sprintf("67%08d", f.tag), id).Scan(&user); err != nil {
		t.Fatal(err)
	}
	if code, out := f.call(auth.RoleAdministrador, http.MethodPatch, path, map[string]any{"is_active": false}); code != http.StatusUnprocessableEntity || fieldError(out, "is_active") == "" {
		t.Errorf("una entidad con usuarios activos no debía desactivarse: %d %v", code, out)
	}
	if _, err := f.a.pool.Exec(f.ctx, `UPDATE users SET is_active = FALSE WHERE id = $1::bigint`, user); err != nil {
		t.Fatal(err)
	}
	if code, out := f.call(auth.RoleAdministrador, http.MethodPatch, path, map[string]any{"is_active": false}); code != http.StatusOK || itemOf(out)["is_active"] != false {
		t.Errorf("sin usuarios activos la entidad debía poder desactivarse: %d %v", code, out)
	}

	// El alcance general es solo de las entidades: en otro catálogo se ignora.
	code, out = f.call(auth.RoleLider, http.MethodPost, "/api/catalogs/items",
		map[string]any{"catalog_type": "PRODUCTO", "label": fmt.Sprintf("producto %d", f.tag), "alcance_general": true})
	if code != http.StatusCreated || itemOf(out)["alcance_general"] != false {
		t.Errorf("el alcance general no aplica a otros catálogos: %d %v", code, out)
	}
}

// Los motivos de escalamiento los administra el Líder como cualquier otro
// catálogo. El nombre queda como frase: sin espacios dobles y con la primera
// letra en mayúscula.
func TestMotivosDeEscalamientoSeAdministranComoCatalogo(t *testing.T) {
	f := newCatalogFixture(t)
	code, out := f.call(auth.RoleLider, http.MethodPost, "/api/catalogs/items",
		map[string]any{"catalog_type": "MOTIVO_ESCALAMIENTO", "label": fmt.Sprintf("  el IVR  no contesta %d ", f.tag)})
	if want := fmt.Sprintf("El IVR no contesta %d", f.tag); code != http.StatusCreated || itemOf(out)["label"] != want {
		t.Fatalf("crear un motivo de escalamiento: %d %v", code, out)
	}
	if code, out := f.call(auth.RoleSupervisorTienda, http.MethodPost, "/api/catalogs/items",
		map[string]any{"catalog_type": "MOTIVO_ESCALAMIENTO", "label": "No debía crearse"}); code != http.StatusForbidden {
		t.Errorf("un Supervisor Tienda no administra catálogos: %d %v", code, out)
	}
	// El formulario recibe las reglas del campo «¿Cuál otro motivo?».
	code, out = f.call(auth.RoleAsesorTienda, http.MethodGet, "/api/form/rules", nil)
	if code != http.StatusOK {
		t.Fatalf("reglas del formulario: %d %v", code, out)
	}
	if out["escalation_other_max_length"] != float64(200) || out["escalation_other_code"] != "OTRO_MOTIVO" {
		t.Errorf("las reglas del formulario deben traer el tope y el código de otro motivo: %v", out)
	}
}
