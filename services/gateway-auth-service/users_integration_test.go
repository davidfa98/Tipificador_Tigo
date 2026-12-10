package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/dbschema"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/ratelimit"
)

// Pruebas de integración del listado de usuarios y del ingreso. Requieren una
// base con el esquema y los catálogos cargados:
//
//	TEST_DATABASE_URL=postgres://... go test ./gateway-auth-service/
//
// Sin la variable se omiten. Crean sus propios usuarios y los borran al terminar.
func testApp(t *testing.T) (*app, context.Context) {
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
	guard, err := auth.NewGuard("secreto-de-prueba-con-mas-de-32-caracteres")
	if err != nil {
		t.Fatal(err)
	}
	// La base de pruebas puede venir de una versión anterior del esquema.
	if pending := dbschema.Apply(ctx, pool, dbschema.Common(), time.Hour); len(pending) > 0 {
		t.Fatalf("la base de pruebas no quedó con el esquema actual: falta %q", pending[0].Name)
	}
	// Sin copia en memoria: cada petición lee la matriz de permisos de la base.
	perms := auth.NewDBPermissions(pool, 0)
	guard.WithPermissions(perms)
	ts, err := newTurnstile("", "", "")
	if err != nil {
		t.Fatal(err)
	}
	return &app{
		pool: pool, guard: guard, perms: perms, turnstile: ts,
		limiter: ratelimit.New(1000, time.Minute), failures: ratelimit.New(1000, 15*time.Minute),
		passwords: newPasswordGate(4, time.Second),
		cfg: settings{
			accessTTL: 10 * time.Minute, idleTimeout: 30 * time.Minute, absoluteTimeout: 8 * time.Hour,
			maxAttempts: 5, lockDuration: 15 * time.Minute,
		},
	}, ctx
}

// serve arma las rutas del servicio, con el permiso real de cada una.
func serve(a *app) http.Handler {
	mux := http.NewServeMux()
	a.routes(mux)
	return mux
}

// request llama a la API como lo haría el navegador y devuelve el código y el
// cuerpo de la respuesta.
func request(t *testing.T, h http.Handler, tok, method, target string, body any) (int, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, target, &buf)
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	out := map[string]any{}
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s %s: respuesta sin JSON: %s", method, target, rec.Body.String())
		}
	}
	return rec.Code, out
}

// errorCode devuelve el código de error de una respuesta de la API.
func errorCode(out map[string]any) string {
	e, _ := out["error"].(map[string]any)
	code, _ := e["code"].(string)
	return code
}

// userFixture crea usuarios de prueba cuyo nombre lleva una marca única, para
// poder buscarlos sin que influyan los demás usuarios de la base.
type userFixture struct {
	t    *testing.T
	a    *app
	ctx  context.Context
	tag  string // marca dentro del nombre
	base int64  // los ocho primeros dígitos de las cédulas de prueba
	next int
	ids  []int64
}

func newUserFixture(t *testing.T, a *app, ctx context.Context) *userFixture {
	n := time.Now().UnixNano() % 10_000_000
	f := &userFixture{t: t, a: a, ctx: ctx, tag: fmt.Sprintf("zq%d", n), base: 80_000_000 + n}
	t.Cleanup(func() {
		_, _ = a.pool.Exec(ctx, `DELETE FROM users WHERE id = ANY($1::bigint[])`, f.ids)
	})
	return f
}

// add crea un usuario y devuelve su id y su cédula.
func (f *userFixture) add(fullName, role string, tienda *int64, active bool, passwordHash string) (int64, string) {
	f.t.Helper()
	cedula := fmt.Sprintf("%d%02d", f.base, f.next)
	f.next++
	var id int64
	if err := f.a.pool.QueryRow(f.ctx, `
		INSERT INTO users (username, password_hash, full_name, role, tienda_id, is_active, must_change_password)
		VALUES ($1, $2, $3, $4, $5::bigint, $6::boolean, FALSE) RETURNING id`,
		cedula, passwordHash, fullName, role, tienda, active).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	f.ids = append(f.ids, id)
	return id, cedula
}

func (f *userFixture) token(id int64, role string, tienda *int64) string {
	f.t.Helper()
	tok, _, err := auth.Sign(f.a.guard.Secret(), auth.Claims{UserID: id, Username: "1", Role: role, TiendaID: tienda}, time.Minute)
	if err != nil {
		f.t.Fatal(err)
	}
	return tok
}

type usersPage struct {
	Users    []userView `json:"users"`
	Total    int64      `json:"total"`
	Page     int        `json:"page"`
	PageSize int        `json:"page_size"`
}

// El listado busca por nombre o cédula, filtra por rol y estado, pagina en la
// base y nunca muestra usuarios fuera del alcance de quien consulta.
func TestListUsersSearchFiltersAndPages(t *testing.T) {
	a, ctx := testApp(t)
	f := newUserFixture(t, a, ctx)

	var tiendas []int64
	if err := a.pool.QueryRow(ctx, `
		SELECT array_agg(id ORDER BY id) FROM catalog_items WHERE catalog_type = 'TIENDA' AND is_active`).Scan(&tiendas); err != nil || len(tiendas) < 2 {
		t.Fatalf("se necesitan dos tiendas activas en el catálogo: %v %v", tiendas, err)
	}
	admin, _ := f.add("Administrador De Prueba", auth.RoleAdministrador, nil, true, "x")
	supCall, _ := f.add("Supervisor Call De Prueba", auth.RoleSupervisorCall, nil, true, "x")
	supTienda, _ := f.add("Supervisor Tienda De Prueba", auth.RoleSupervisorTienda, &tiendas[0], true, "x")
	// 45 asesores de Call Center (4 inactivos) y 5 de tienda, todos con la marca.
	var firstCall string
	for i := range 45 {
		_, cedula := f.add(fmt.Sprintf("Lucía %s Núñez %02d", f.tag, i), auth.RoleAsesorCall, nil, i >= 4, "x")
		if i == 0 {
			firstCall = cedula
		}
	}
	for i := range 3 {
		f.add(fmt.Sprintf("Camilo %s Tienda Uno %d", f.tag, i), auth.RoleAsesorTienda, &tiendas[0], true, "x")
	}
	for i := range 2 {
		f.add(fmt.Sprintf("Camilo %s Tienda Dos %d", f.tag, i), auth.RoleAsesorTienda, &tiendas[1], true, "x")
	}

	handler := serve(a)
	list := func(tok string, params url.Values) usersPage {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/users?"+params.Encode(), nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/users?%s respondió %d: %s", params.Encode(), rec.Code, rec.Body.String())
		}
		var out usersPage
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if out.Users == nil {
			t.Fatalf("GET /api/users?%s: \"users\" debe ser una lista, no null", params.Encode())
		}
		return out
	}
	q := func(pairs ...string) url.Values {
		v := url.Values{}
		for i := 0; i < len(pairs); i += 2 {
			v.Set(pairs[i], pairs[i+1])
		}
		return v
	}
	adminTok := f.token(admin, auth.RoleAdministrador, nil)

	// Sin filtros responde la primera página con el tamaño por defecto.
	first := list(adminTok, q())
	if first.Page != 1 || first.PageSize != usersPageSizeDefault || first.Total < 52 || len(first.Users) != usersPageSizeDefault {
		t.Fatalf("página por defecto: page=%d size=%d total=%d usuarios=%d", first.Page, first.PageSize, first.Total, len(first.Users))
	}
	for _, u := range first.Users {
		if u.ID == admin {
			t.Fatal("quien consulta no debe aparecer en su propio listado")
		}
	}

	// Paginación sobre los 50 usuarios con la marca: 20 + 20 + 10, sin repetir.
	seen := map[int64]bool{}
	for page, want := range map[int]int{1: 20, 2: 20, 3: 10, 4: 0} {
		got := list(adminTok, q("q", f.tag, "page", fmt.Sprint(page)))
		if got.Total != 50 || len(got.Users) != want || got.Page != page {
			t.Fatalf("página %d: total=%d usuarios=%d (se esperaban 50 y %d)", page, got.Total, len(got.Users), want)
		}
		for _, u := range got.Users {
			if seen[u.ID] {
				t.Fatalf("el usuario %d salió en dos páginas", u.ID)
			}
			seen[u.ID] = true
		}
	}
	// Activos primero y, dentro de cada grupo, por nombre.
	ordered := list(adminTok, q("q", f.tag, "page_size", "100"))
	for i := 1; i < len(ordered.Users); i++ {
		prev, cur := ordered.Users[i-1], ordered.Users[i]
		if (!prev.IsActive && cur.IsActive) || (prev.IsActive == cur.IsActive && prev.FullName > cur.FullName) {
			t.Fatalf("orden incorrecto: %q (activo=%v) antes de %q (activo=%v)", prev.FullName, prev.IsActive, cur.FullName, cur.IsActive)
		}
	}
	// El tamaño de página tiene tope; los valores inválidos usan el de por defecto.
	if got := list(adminTok, q("page_size", "5000")); got.PageSize != usersPageSizeMax {
		t.Fatalf("page_size debía limitarse a %d: %d", usersPageSizeMax, got.PageSize)
	}
	if got := list(adminTok, q("q", f.tag, "page", "-3", "page_size", "abc")); got.Page != 1 || got.PageSize != usersPageSizeDefault {
		t.Fatalf("valores inválidos: page=%d size=%d", got.Page, got.PageSize)
	}

	searches := []struct {
		name   string
		params url.Values
		total  int64
	}{
		{"sin tildes ni mayúsculas", q("q", "lucia NUNEZ "+f.tag), 45},
		{"con tildes", q("q", "Núñez "+f.tag), 45},
		{"palabras en otro orden y a medias", q("q", f.tag+" tien cami"), 5},
		{"cédula completa", q("q", firstCall), 1},
		{"cédula con puntos", q("q", firstCall[:2]+"."+firstCall[2:5]+"."+firstCall[5:]), 1},
		{"comienzo de la cédula", q("q", fmt.Sprint(f.base), "role", auth.RoleAsesorCall), 45},
		{"sin coincidencias", q("q", f.tag+" inexistente"), 0},
		{"comodín escrito como texto", q("q", f.tag+" %"), 0},
		{"rol", q("q", f.tag, "role", auth.RoleAsesorTienda), 5},
		{"rol sin usuarios con la marca", q("q", f.tag, "role", auth.RoleCoordinador), 0},
		{"rol que no existe", q("q", f.tag, "role", "DUEÑO"), 0},
		{"inactivos", q("q", f.tag, "estado", "inactivos"), 4},
		{"activos", q("q", f.tag, "estado", "activos"), 46},
		{"rol y estado", q("q", f.tag, "role", auth.RoleAsesorCall, "estado", "activos"), 41},
	}
	for _, s := range searches {
		if got := list(adminTok, s.params); got.Total != s.total {
			t.Errorf("%s: total=%d, se esperaba %d", s.name, got.Total, s.total)
		}
	}
	if got := list(adminTok, q("q", firstCall)); len(got.Users) != 1 || got.Users[0].Username != firstCall {
		t.Fatalf("la búsqueda por cédula debía traer a ese usuario: %+v", got.Users)
	}

	// Alcance: cada supervisor solo ve los roles (y la tienda) que administra.
	supCallTok := f.token(supCall, auth.RoleSupervisorCall, nil)
	if got := list(supCallTok, q("q", f.tag)); got.Total != 45 {
		t.Errorf("el Supervisor Call debía ver solo a los 45 asesores de Call Center: %d", got.Total)
	}
	if got := list(supCallTok, q("q", f.tag, "role", auth.RoleAsesorTienda)); got.Total != 0 {
		t.Errorf("el Supervisor Call no debía ver asesores de tienda: %d", got.Total)
	}
	// El Supervisor Tienda ya no administra usuarios con la matriz inicial. Si
	// el Administrador le devuelve el módulo, solo ve a los de su tienda.
	supTiendaTok := f.token(supTienda, auth.RoleSupervisorTienda, &tiendas[0])
	if code, _ := request(t, handler, supTiendaTok, http.MethodGet, "/api/users", nil); code != http.StatusForbidden {
		t.Fatalf("el Supervisor Tienda no debía poder listar usuarios con la matriz inicial: %d", code)
	}
	grant(t, a, ctx, auth.RoleSupervisorTienda, auth.ModuleUsuarios, true)
	if got := list(supTiendaTok, q("q", f.tag)); got.Total != 3 {
		t.Errorf("el Supervisor Tienda debía ver solo a los 3 asesores de su tienda: %d", got.Total)
	}
	for _, u := range list(supTiendaTok, q("page_size", "100")).Users {
		if u.Role != auth.RoleAsesorTienda || u.TiendaID == nil || *u.TiendaID != tiendas[0] {
			t.Fatalf("el Supervisor Tienda vio un usuario fuera de su alcance: %+v", u)
		}
	}

	// Los asesores no tienen acceso al módulo.
	req := httptest.NewRequest(http.MethodGet, "/api/users", nil)
	req.Header.Set("Authorization", "Bearer "+f.token(admin, auth.RoleAsesorCall, nil))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("un asesor no debía poder listar usuarios: %d", rec.Code)
	}
}

// Solo se ingresa con la cédula: un usuario con letras recibe la misma
// respuesta que una contraseña incorrecta, sin consultar la base.
func TestLoginOnlyWithCedula(t *testing.T) {
	a, ctx := testApp(t)
	f := newUserFixture(t, a, ctx)
	const password = "Clave2026segura"
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	_, cedula := f.add("Asesora De Ingreso", auth.RoleAsesorCall, nil, true, string(hash))
	// La comparación de relleno usa el costo real de bcrypt; para la prueba basta el mínimo.
	defer func(h []byte) { dummyHash = h }(dummyHash)
	dummyHash = hash

	login := func(username, pass string) (int, map[string]any) {
		t.Helper()
		var buf bytes.Buffer
		if err := json.NewEncoder(&buf).Encode(map[string]string{"username": username, "password": pass}); err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		a.handleLogin(rec, httptest.NewRequest(http.MethodPost, "/api/auth/login", &buf))
		out := map[string]any{}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("respuesta sin JSON: %s", rec.Body.String())
		}
		return rec.Code, out
	}
	rejected := func(username, pass string) {
		t.Helper()
		code, out := login(username, pass)
		e, _ := out["error"].(map[string]any)
		if code != http.StatusUnauthorized || e["code"] != "invalid_credentials" {
			t.Fatalf("ingreso con %q debía rechazarse como credenciales incorrectas: %d %v", username, code, out)
		}
	}
	for _, username := range []string{"admin", "sup.call", "", "12", cedula + "x", strings.Repeat("9", 13)} {
		rejected(username, password)
	}
	// Esos intentos no cuentan contra ningún usuario; una clave errada con la
	// cédula correcta, sí.
	failedAttempts := func() int {
		t.Helper()
		var n int
		if err := a.pool.QueryRow(ctx, `SELECT failed_attempts FROM users WHERE username = $1`, cedula).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := failedAttempts(); n != 0 {
		t.Fatalf("un ingreso con letras no debía sumar intentos fallidos: %d", n)
	}
	rejected(cedula, "otra-clave-2026")
	if n := failedAttempts(); n != 1 {
		t.Fatalf("la clave errada debía sumar un intento fallido: %d", n)
	}

	// La cédula se acepta con puntos o espacios, como en el documento.
	code, out := login(" "+cedula[:2]+"."+cedula[2:5]+"."+cedula[5:]+" ", password)
	user, _ := out["user"].(map[string]any)
	if code != http.StatusOK || user["username"] != cedula || out["access_token"] == "" {
		t.Fatalf("ingreso con cédula: %d %v", code, out)
	}
	if _, ok := user["must_set_cedula"]; ok {
		t.Fatal("el perfil ya no debe pedir registrar la cédula")
	}
	if n := failedAttempts(); n != 0 {
		t.Fatalf("al ingresar se reinician los intentos fallidos: %d", n)
	}
}
