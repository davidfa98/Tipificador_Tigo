package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/dbschema"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/pii"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/ratelimit"
)

// Pruebas de integración de la búsqueda y los informes. Requieren una base con
// el esquema y los catálogos cargados:
//
//	TEST_DATABASE_URL=postgres://... go test ./search-reporting-service/
//
// Sin la variable se omiten. Crean sus propios datos y los borran al terminar.
type fixture struct {
	t      *testing.T
	a      *app
	ctx    context.Context
	h      http.Handler
	secret []byte
	users  []int64
	leads  []int64
	// catalog son las regionales y tiendas que creó la prueba.
	catalog []int64
	seq     int64
}

func newFixture(t *testing.T, matrix auth.Matrix) *fixture {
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
	// El rol Back de Accesos lo crea el gateway; las pruebas lo necesitan para
	// comprobar que no entra a Búsqueda ni a Informes.
	if pending := dbschema.Apply(ctx, pool, append(append(dbschema.Common(), dbschema.Entities()...), dbschema.RoleBack), time.Hour); len(pending) > 0 {
		t.Fatalf("la base de pruebas no quedó con el esquema actual: falta %q", pending[0].Name)
	}
	guard, err := auth.NewGuard("secreto-de-prueba-con-mas-de-32-caracteres")
	if err != nil {
		t.Fatal(err)
	}
	if matrix != nil {
		guard.WithPermissions(auth.StaticPermissions(matrix))
	}
	a := &app{
		pool: pool, cipher: testCipher(t), loc: time.UTC,
		// Sin caché: cada consulta del informe lee la base.
		cache:         httpx.NewSnapshotCache(0),
		searchLimiter: ratelimit.New(1000, time.Minute), detailLimiter: ratelimit.New(1000, time.Minute),
	}
	f := &fixture{t: t, a: a, ctx: ctx, h: a.routes(guard), secret: guard.Secret(), seq: time.Now().UnixNano() % 10_000_000}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM solicitudes_cancelacion WHERE id = ANY($1::bigint[])`, f.leads)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id = ANY($1::bigint[])`, f.users)
		// Primero las tiendas y después sus regionales.
		slices.Reverse(f.catalog)
		for _, id := range f.catalog {
			if _, err := pool.Exec(ctx, `DELETE FROM catalog_items WHERE id = $1::bigint`, id); err != nil {
				t.Errorf("no se pudo borrar el catálogo de prueba %d: %v", id, err)
			}
		}
	})
	return f
}

// user crea un usuario con ese rol y esa entidad (nil: sin entidad). Los roles
// de tienda quedan en la tienda por defecto, la misma de las solicitudes que
// crea lead sin indicar tienda.
func (f *fixture) user(role string, entidad *int64) int64 {
	f.t.Helper()
	var tienda *int64
	if auth.RoleNeedsTienda(role) {
		id := f.defaultStore()
		tienda = &id
	}
	return f.userAt(role, entidad, tienda)
}

// userAt crea un usuario con ese rol, esa entidad y esa tienda. Los de Call
// Center quedan en la entidad general de Call Center, que no limita: así cada
// prueba mide solo la operación. callUser los crea en un aliado.
func (f *fixture) userAt(role string, entidad, tienda *int64) int64 {
	f.t.Helper()
	f.seq++
	var id int64
	if err := f.a.pool.QueryRow(f.ctx, `
		INSERT INTO users (username, password_hash, full_name, role, entidad_id, tienda_id, entidad_call_id)
		VALUES ($1, 'x', 'Usuario De Prueba Busqueda', $2, $3::bigint, $4::bigint,
		        CASE WHEN $2 IN ('SUPERVISOR_CALL', 'ASESOR_CALL') THEN
		          (SELECT id FROM catalog_items WHERE catalog_type = 'ENTIDAD' AND alcance_general ORDER BY id LIMIT 1) END)
		RETURNING id`,
		fmt.Sprintf("77%08d", f.seq%100_000_000), role, entidad, tienda).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	f.users = append(f.users, id)
	return id
}

// callEntities devuelve las entidades de Call Center sembradas: los dos
// aliados y la general.
func (f *fixture) callEntities() (abai, emtelco, general int64) {
	f.t.Helper()
	if err := f.a.pool.QueryRow(f.ctx, `
		SELECT (SELECT id FROM catalog_items WHERE catalog_type = 'ENTIDAD' AND code = 'ABAI'),
		       (SELECT id FROM catalog_items WHERE catalog_type = 'ENTIDAD' AND code = 'EMTELCO'),
		       (SELECT id FROM catalog_items WHERE catalog_type = 'ENTIDAD' AND code = 'TIGO')`).
		Scan(&abai, &emtelco, &general); err != nil {
		f.t.Fatal(err)
	}
	return abai, emtelco, general
}

// callUser crea un usuario de Call Center de esa operación y esa entidad de
// Call Center (nil: sin entidad).
func (f *fixture) callUser(role string, operacion int64, entidadCall *int64) int64 {
	f.t.Helper()
	id := f.userAt(role, &operacion, nil)
	if _, err := f.a.pool.Exec(f.ctx, `UPDATE users SET entidad_call_id = $2::bigint WHERE id = $1::bigint`,
		id, entidadCall); err != nil {
		f.t.Fatal(err)
	}
	return id
}

// defaultStore es la tienda por defecto de las pruebas: la primera del
// catálogo que tiene regional.
func (f *fixture) defaultStore() int64 {
	f.t.Helper()
	var id int64
	if err := f.a.pool.QueryRow(f.ctx, `
		SELECT t.id FROM catalog_items t
		 WHERE t.catalog_type = 'TIENDA' AND t.parent_id IS NOT NULL ORDER BY t.id LIMIT 1`).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	return id
}

// callEntity devuelve la entidad que necesita un usuario de ese rol para
// alcanzar las solicitudes de esa operación: los de Call Center, la operación;
// los demás, ninguna.
func callEntity(role string, operacion int64) *int64 {
	if auth.RoleUsesEntidad(role) {
		return &operacion
	}
	return nil
}

func (f *fixture) token(userID int64, role string) string {
	f.t.Helper()
	tok, _, err := auth.Sign(f.secret, auth.Claims{UserID: userID, Username: "1", Role: role}, time.Minute)
	if err != nil {
		f.t.Fatal(err)
	}
	return tok
}

func (f *fixture) get(tok, target string) (int, map[string]any, string) {
	f.t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)
	out := map[string]any{}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		f.t.Fatalf("GET %s: respuesta sin JSON: %s", target, rec.Body.String())
	}
	return rec.Code, out, rec.Body.String()
}

func (f *fixture) operations() (tigo, coltel int64) {
	f.t.Helper()
	if err := f.a.pool.QueryRow(f.ctx, `
		SELECT (SELECT id FROM catalog_items WHERE catalog_type = 'OPERACION' AND code = 'TIGO' AND is_active),
		       (SELECT id FROM catalog_items WHERE catalog_type = 'OPERACION' AND code = 'COLTEL' AND is_active)`).
		Scan(&tigo, &coltel); err != nil {
		f.t.Fatalf("se necesitan las operaciones TIGO y COLTEL en el catálogo: %v", err)
	}
	return tigo, coltel
}

type client struct {
	id                       int64
	nombre, documento        string
	telefono1, telefono2, qr string
	estado, observaciones    string
	operacion                int64
	// tienda: la tienda (y con ella la regional) de la solicitud. En cero es
	// la tienda por defecto.
	tienda                     int64
	cifrada                    bool
	asignadaA                  *int64
	documentoCifrado, telefono string
	// motivoEscalamiento: el motivo que registró la tienda (0: ninguno, como
	// las solicitudes anteriores al cambio) y, si es «Otro motivo», cuál.
	motivoEscalamiento     int64
	motivoEscalamientoOtro string
}

// lead guarda una solicitud. Cifrada, como las registra el formulario; o en
// claro y sin huella, como las que existían antes del cifrado.
func (f *fixture) lead(c client, creator int64) client {
	f.t.Helper()
	f.seq++
	n := f.seq % 100_000_000
	if c.nombre == "" {
		c.nombre = "ROSALBA QUINTERO ZULUAGA"
	}
	c.documento = fmt.Sprintf("88%08d", n)
	c.telefono1, c.telefono2, c.qr = fmt.Sprintf("31%08d", n), fmt.Sprintf("32%08d", n), fmt.Sprintf("30%08d", n)
	if c.estado == "" {
		c.estado = "PENDIENTE"
	}
	if c.tienda == 0 {
		c.tienda = f.defaultStore()
	}
	doc, tel1, tel2, qr := c.documento, c.telefono1, c.telefono2, c.qr
	var docHash, tel1Hash, tel2Hash, qrHash *string
	if c.cifrada {
		enc := func(field pii.Field, plain string) (string, *string) {
			v, err := f.a.cipher.Encrypt(field, plain)
			if err != nil {
				f.t.Fatal(err)
			}
			h := f.a.cipher.Index(field, plain)
			return v, &h
		}
		doc, docHash = enc(pii.Document, c.documento)
		tel1, tel1Hash = enc(pii.Phone, c.telefono1)
		tel2, tel2Hash = enc(pii.Phone, c.telefono2)
		qr, qrHash = enc(pii.Phone, c.qr)
	}
	var obs *string
	if c.observaciones != "" {
		obs = &c.observaciones
	}
	if err := f.a.pool.QueryRow(f.ctx, `
		INSERT INTO solicitudes_cancelacion (
			regional_id, tienda_id, operacion_id, producto_id, nombre_cliente, tipo_documento_id,
			numero_documento, numero_documento_hash, numero_contacto_1, numero_contacto_1_hash,
			numero_contacto_2, numero_contacto_2_hash, numero_qr, numero_qr_hash,
			estado_gestion, assigned_agent_id, assigned_at, managed_at, observaciones_gestion, created_by_user_id,
			motivo_escalamiento_id, motivo_escalamiento_otro)
		SELECT t.parent_id, t.id, $1::bigint,
		       (SELECT id FROM catalog_items WHERE catalog_type = 'PRODUCTO' ORDER BY id LIMIT 1), $2,
		       (SELECT id FROM catalog_items WHERE catalog_type = 'TIPO_DOCUMENTO' ORDER BY id LIMIT 1),
		       $3, $4, $5, $6, $7, $8, $9, $10, $11, $12::bigint,
		       CASE WHEN $12::bigint IS NOT NULL THEN now() END,
		       CASE WHEN $11 = 'GESTIONADO' THEN now() END, $13, $14::bigint,
		       NULLIF($16::bigint, 0), NULLIF($17, '')
		  FROM catalog_items t WHERE t.id = $15::bigint
		RETURNING id`,
		c.operacion, c.nombre, doc, docHash, tel1, tel1Hash, tel2, tel2Hash, qr, qrHash,
		c.estado, c.asignadaA, obs, creator, c.tienda, c.motivoEscalamiento, c.motivoEscalamientoOtro).Scan(&c.id); err != nil {
		f.t.Fatal(err)
	}
	f.leads = append(f.leads, c.id)
	return c
}

func tail(s string) string { return "******" + s[len(s)-3:] }

// itemsOf devuelve los resultados de una búsqueda por id.
func itemsOf(out map[string]any) map[int64]map[string]any {
	got := map[int64]map[string]any{}
	items, _ := out["items"].([]any)
	for _, raw := range items {
		m := raw.(map[string]any)
		got[int64(m["id"].(float64))] = m
	}
	return got
}

// En Búsqueda, para todos los roles: la cédula y los teléfonos salen ocultos
// (solo los últimos 3 dígitos) y el nombre parcial. Buscar por la cédula o el
// teléfono completos sigue funcionando. El estado y las observaciones de la
// gestión se ven completos. El dato completo nunca viaja al navegador.
func TestBusquedaConDatosOcultosParaTodosLosRoles(t *testing.T) {
	f := newFixture(t, nil)
	tigo, _ := f.operations()
	creator := f.user(auth.RoleAsesorTienda, nil)
	agent := f.user(auth.RoleAsesorCall, &tigo)
	const obs = "Cliente retenido con descuento del 30 por ciento"
	c := f.lead(client{operacion: tigo, cifrada: true, estado: "RETOMAR", asignadaA: &agent, observaciones: obs}, creator)
	secrets := []string{c.documento, c.telefono1, c.telefono2, c.qr, "ROSALBA", "QUINTERO", "ZULUAGA"}

	for _, role := range auth.AllRoles {
		// El Back de Accesos solo administra usuarios: no entra a Búsqueda.
		if role == auth.RoleBack {
			tok := f.token(f.user(role, nil), role)
			for _, path := range []string{
				"/api/search?" + url.Values{"q": {c.documento}, "by": {"documento"}}.Encode(),
				fmt.Sprintf("/api/search/solicitudes/%d", c.id),
			} {
				code, _, raw := f.get(tok, path)
				if code != http.StatusForbidden {
					t.Fatalf("%s como %s: respondió %d, se esperaba 403", path, role, code)
				}
				for _, secret := range secrets {
					if strings.Contains(raw, secret) {
						t.Fatalf("%s como %s: la respuesta trae %q", path, role, secret)
					}
				}
			}
			continue
		}
		// Cada rol dentro de su alcance: los de Call Center, de la entidad de la
		// solicitud; los de tienda, de su regional. El asesor que la tiene
		// asignada tampoco la ve completa en Búsqueda.
		uid := f.user(role, callEntity(role, tigo))
		if role == auth.RoleAsesorCall {
			uid = agent
		}
		tok := f.token(uid, role)
		for _, s := range []struct{ nombre, by, q string }{
			{"cédula completa", "documento", c.documento},
			{"cédula con puntos", "documento", c.documento[:2] + "." + c.documento[2:5] + "." + c.documento[5:]},
			{"teléfono de contacto", "telefono", c.telefono1},
			{"segundo teléfono", "telefono", c.telefono2},
			{"teléfono del QR", "telefono", c.qr},
			{"búsqueda libre por cédula", "auto", c.documento},
			{"búsqueda libre por teléfono", "auto", c.telefono1},
			{"nombre", "nombre", "rosalba quintero"},
			{"número de solicitud", "id", fmt.Sprint(c.id)},
		} {
			code, out, raw := f.get(tok, "/api/search?"+url.Values{"q": {s.q}, "by": {s.by}}.Encode())
			item, found := itemsOf(out)[c.id]
			if code != http.StatusOK || !found {
				t.Fatalf("%s como %s: no encontró la solicitud (%d %v)", s.nombre, role, code, out)
			}
			if item["numero_documento"] != tail(c.documento) || item["numero_contacto_1"] != tail(c.telefono1) ||
				item["numero_contacto_2"] != tail(c.telefono2) || item["numero_qr"] != tail(c.qr) ||
				item["nombre_cliente"] != "RO*** QU*** ZU***" || item["datos_ocultos"] != true {
				t.Fatalf("%s como %s: los datos debían salir ocultos: %v", s.nombre, role, item)
			}
			// La gestión sí se ve completa.
			if item["estado_gestion"] != "RETOMAR" || item["observaciones_gestion"] != obs || item["assigned_agent"] == nil {
				t.Fatalf("%s como %s: el estado y las observaciones debían verse completos: %v", s.nombre, role, item)
			}
			for _, secret := range secrets {
				if strings.Contains(raw, secret) {
					t.Fatalf("%s como %s: viajó al navegador un dato completo del cliente: %q", s.nombre, role, secret)
				}
			}
		}
		// El detalle también va oculto, con el historial completo.
		code, out, raw := f.get(tok, fmt.Sprintf("/api/search/solicitudes/%d", c.id))
		s, _ := out["solicitud"].(map[string]any)
		if code != http.StatusOK || s["numero_documento"] != tail(c.documento) || s["datos_ocultos"] != true || out["historial"] == nil {
			t.Fatalf("detalle como %s: %d %v", role, code, out)
		}
		for _, secret := range secrets {
			if strings.Contains(raw, secret) {
				t.Fatalf("detalle como %s: viajó un dato completo del cliente: %q", role, secret)
			}
		}
	}

	// Con parte de la cédula o del teléfono no se encuentra: hay que tener el
	// número completo.
	tok := f.token(creator, auth.RoleAsesorTienda)
	// El mismo teléfono con el último dígito cambiado (nunca igual al real).
	casi := c.telefono1[:9] + string('0'+(c.telefono1[9]-'0'+1)%10)
	for _, s := range []struct{ by, q string }{
		{"documento", c.documento[:7]}, {"auto", c.documento[:7]}, {"auto", c.documento[3:]}, {"auto", casi},
	} {
		code, out, _ := f.get(tok, "/api/search?"+url.Values{"q": {s.q}, "by": {s.by}}.Encode())
		if _, found := itemsOf(out)[c.id]; code != http.StatusOK || found {
			t.Fatalf("buscar %q (%s) no debía encontrar la solicitud: %d", s.q, s.by, code)
		}
	}
	if code, _, _ := f.get(tok, "/api/search?"+url.Values{"q": {c.telefono1[:6]}, "by": {"telefono"}}.Encode()); code != http.StatusBadRequest {
		t.Fatalf("un teléfono incompleto debía rechazarse: %d", code)
	}
}

// Una solicitud que todavía no se ha cifrado se encuentra igual por cédula y
// por teléfono, y también sale oculta.
func TestBusquedaEncuentraLoQueAunNoSeHaCifrado(t *testing.T) {
	f := newFixture(t, nil)
	tigo, _ := f.operations()
	creator := f.user(auth.RoleAsesorTienda, nil)
	c := f.lead(client{operacion: tigo, cifrada: false}, creator)
	tok := f.token(creator, auth.RoleAsesorTienda)
	for _, s := range []struct{ by, q string }{
		{"documento", c.documento}, {"telefono", c.telefono1}, {"telefono", c.qr}, {"auto", c.documento}, {"auto", c.telefono2},
	} {
		code, out, raw := f.get(tok, "/api/search?"+url.Values{"q": {s.q}, "by": {s.by}}.Encode())
		item, found := itemsOf(out)[c.id]
		if code != http.StatusOK || !found || item["numero_documento"] != tail(c.documento) || item["datos_ocultos"] != true ||
			strings.Contains(raw, c.documento) || strings.Contains(raw, c.telefono1) {
			t.Fatalf("buscar %q (%s) una solicitud sin cifrar: %d %v", s.q, s.by, code, out)
		}
	}
}

// Quién entra a Búsqueda e Informes: lo decide la matriz de permisos, también
// en el backend.
func TestBusquedaEInformesPorRol(t *testing.T) {
	f := newFixture(t, nil)
	tigo, _ := f.operations()
	informes := []string{auth.RoleAdministrador, auth.RoleLider, auth.RoleSupervisorCall, auth.RoleSupervisorTienda}
	for _, role := range auth.AllRoles {
		tok := f.token(f.user(role, callEntity(role, tigo)), role)
		// Todos buscan, menos el Back de Accesos, que solo administra usuarios.
		busca := http.StatusOK
		if role == auth.RoleBack {
			busca = http.StatusForbidden
		}
		if code, _, _ := f.get(tok, "/api/search?q=1234567890"); code != busca {
			t.Errorf("búsqueda como %s: respondió %d, se esperaba %d", role, code, busca)
		}
		want := http.StatusForbidden
		if slices.Contains(informes, role) {
			want = http.StatusOK
		}
		if code, _, _ := f.get(tok, "/api/reports/dashboard"); code != want {
			t.Errorf("informes como %s: respondió %d, se esperaba %d", role, code, want)
		}
	}

	// El Administrador le quita Búsqueda al Asesor Tienda e Informes al
	// Supervisor Call, y le da Informes al Asesor Call.
	m := auth.DefaultMatrix()
	m[auth.RoleAsesorTienda][auth.ModuleBusqueda] = false
	m[auth.RoleSupervisorCall][auth.ModuleInformes] = false
	m[auth.RoleAsesorCall][auth.ModuleInformes] = true
	g := newFixture(t, m)
	for _, c := range []struct {
		role, path string
		want       int
	}{
		{auth.RoleAsesorTienda, "/api/search?q=1234567890", http.StatusForbidden},
		{auth.RoleAsesorTienda, "/api/search/solicitudes/1", http.StatusForbidden},
		{auth.RoleSupervisorCall, "/api/reports/dashboard", http.StatusForbidden},
		{auth.RoleAsesorCall, "/api/reports/dashboard", http.StatusOK},
		{auth.RoleAdministrador, "/api/search?q=1234567890", http.StatusOK},
		{auth.RoleAdministrador, "/api/reports/dashboard", http.StatusOK},
	} {
		if code, _, _ := g.get(g.token(g.user(c.role, callEntity(c.role, tigo)), c.role), c.path); code != c.want {
			t.Errorf("%s como %s con la matriz cambiada: respondió %d, se esperaba %d", c.path, c.role, code, c.want)
		}
	}
}

// Límite de búsquedas por usuario y por minuto.
func TestLimiteDeBusquedasPorUsuario(t *testing.T) {
	f := newFixture(t, nil)
	f.a.searchLimiter = ratelimit.New(3, time.Minute)
	uno, dos := f.token(f.user(auth.RoleAsesorTienda, nil), auth.RoleAsesorTienda), f.token(f.user(auth.RoleAsesorTienda, nil), auth.RoleAsesorTienda)
	for i := range 3 {
		if code, _, _ := f.get(uno, "/api/search?q=1234567890"); code != http.StatusOK {
			t.Fatalf("búsqueda %d: %d", i+1, code)
		}
	}
	code, out, _ := f.get(uno, "/api/search?q=1234567890")
	e, _ := out["error"].(map[string]any)
	if code != http.StatusTooManyRequests || e["code"] != "too_many_requests" {
		t.Fatalf("la cuarta búsqueda en un minuto debía rechazarse: %d %v", code, out)
	}
	if code, _, _ := f.get(dos, "/api/search?q=1234567890"); code != http.StatusOK {
		t.Fatalf("el límite es por usuario: otro debía poder buscar: %d", code)
	}
}

// testEntities crea dos operaciones (dos entidades) solo para la prueba, para
// que sus conteos no dependan de qué más haya en la base ni de otras pruebas
// que corran a la vez. Hay que llamarla antes de crear usuarios o solicitudes.
func (f *fixture) testEntities() (idA, idB int64, labelA, labelB string) {
	f.t.Helper()
	n := time.Now().UnixNano() % 1_000_000_000
	labelA, labelB = fmt.Sprintf("Entidad A %d", n), fmt.Sprintf("Entidad B %d", n)
	if err := f.a.pool.QueryRow(f.ctx, `
		WITH nuevas AS (
			INSERT INTO catalog_items (catalog_type, code, label, is_active, sort_order)
			VALUES ('OPERACION', $1, $2, FALSE, 9000), ('OPERACION', $3, $4, FALSE, 9001)
			RETURNING id, label)
		SELECT (SELECT id FROM nuevas WHERE label = $2), (SELECT id FROM nuevas WHERE label = $4)`,
		fmt.Sprintf("IT_A_%d", n), labelA, fmt.Sprintf("IT_B_%d", n), labelB).Scan(&idA, &idB); err != nil {
		f.t.Fatal(err)
	}
	ids := []int64{idA, idB}
	f.t.Cleanup(func() {
		_, _ = f.a.pool.Exec(f.ctx, `DELETE FROM solicitudes_cancelacion WHERE operacion_id = ANY($1::bigint[])`, ids)
		_, _ = f.a.pool.Exec(f.ctx, `UPDATE users SET entidad_id = NULL WHERE entidad_id = ANY($1::bigint[])`, ids)
		if _, err := f.a.pool.Exec(f.ctx, `DELETE FROM catalog_items WHERE id = ANY($1::bigint[])`, ids); err != nil {
			f.t.Errorf("no se pudieron borrar las entidades de prueba: %v", err)
		}
	})
	return idA, idB, labelA, labelB
}

// Informes del Líder, que ve todas las entidades: filtro por entidad y
// conteo de la cola por entidad. La prueba usa dos entidades propias; las
// variables se llaman tigo y coltel para leerla como el caso real.
func TestInformesPorEntidad(t *testing.T) {
	f := newFixture(t, nil)
	tigo, coltel, labelTigo, labelColtel := f.testEntities()
	sup := f.token(f.user(auth.RoleLider, nil), auth.RoleLider)

	type queue struct {
		entidad                                     string
		pendientes, enGestion, porRetomar, asesores float64
		masAntigua                                  any
	}
	read := func(entidad string) (map[string]any, map[int64]queue) {
		t.Helper()
		target := "/api/reports/dashboard?range=today"
		if entidad != "" {
			target += "&entidad=" + entidad
		}
		code, out, _ := f.get(sup, target)
		if code != http.StatusOK {
			t.Fatalf("GET %s: %d %v", target, code, out)
		}
		colas := map[int64]queue{}
		for _, raw := range out["cola_por_entidad"].([]any) {
			m := raw.(map[string]any)
			colas[int64(m["entidad_id"].(float64))] = queue{m["entidad"].(string),
				m["pendientes"].(float64), m["en_gestion"].(float64), m["por_retomar"].(float64), m["asesores"].(float64),
				m["pendiente_mas_antigua"]}
		}
		return out, colas
	}
	general := func(out map[string]any, key string) float64 {
		return out["general"].(map[string]any)[key].(float64)
	}

	// 3 pendientes de Tigo; 1 pendiente, 1 en gestión y 1 por retomar de
	// Coltel; un asesor de Tigo, uno de Coltel y uno sin entidad (lo que era
	// Mixto), que tiene una gestión de Coltel de antes.
	creator := f.user(auth.RoleAsesorTienda, nil)
	deTigo := f.user(auth.RoleAsesorCall, &tigo)
	deColtel := f.user(auth.RoleAsesorCall, &coltel)
	mixto := f.user(auth.RoleAsesorCall, nil)
	for range 3 {
		f.lead(client{operacion: tigo, cifrada: true}, creator)
	}
	f.lead(client{operacion: coltel, cifrada: true}, creator)
	f.lead(client{operacion: coltel, cifrada: true, estado: "RETOMAR", asignadaA: &deColtel}, creator)
	f.lead(client{operacion: coltel, cifrada: true, estado: "EN_GESTION", asignadaA: &mixto}, creator)

	// Cola por entidad: cuánto hay represado en cada una y quién la atiende.
	all, colas := read("")
	if got, want := colas[tigo], (queue{labelTigo, 3, 0, 0, 1, colas[tigo].masAntigua}); got != want || got.masAntigua == nil {
		t.Fatalf("cola de Tigo: %+v, se esperaba %+v", got, want)
	}
	if got, want := colas[coltel], (queue{labelColtel, 1, 1, 1, 1, colas[coltel].masAntigua}); got != want || got.masAntigua == nil {
		t.Fatalf("cola de Coltel: %+v, se esperaba %+v", got, want)
	}
	if all["asesores_mixto"].(float64) < 1 || all["mixto_enabled"] != false {
		t.Fatalf("debía contarse al menos el asesor sin entidad de la prueba: %v", all["asesores_mixto"])
	}
	// Sin filtro el informe cuenta todas las entidades, y el Líder puede
	// cambiar el filtro.
	if general(all, "pendientes") < 4 || general(all, "creadas_en_rango") < 6 || all["entidad_id"] != nil || all["entidad"] != nil ||
		all["entidad_fija"] != false || all["regional_scope_id"] != nil || all["tienda_scope_id"] != nil {
		t.Fatalf("informe sin filtro: %v", all["general"])
	}

	// Con el filtro, el informe cuenta solo esa entidad; la cola por entidad
	// sigue mostrando todas, para comparar.
	soloTigo, colasConFiltro := read(fmt.Sprint(tigo))
	if general(soloTigo, "pendientes") != 3 || general(soloTigo, "en_gestion") != 0 || general(soloTigo, "por_retomar") != 0 ||
		general(soloTigo, "creadas_en_rango") != 3 || soloTigo["entidad_id"] != float64(tigo) || soloTigo["entidad"] != labelTigo {
		t.Fatalf("informe filtrado por Tigo: %v", soloTigo["general"])
	}
	soloColtel, _ := read(fmt.Sprint(coltel))
	if general(soloColtel, "pendientes") != 1 || general(soloColtel, "en_gestion") != 1 || general(soloColtel, "por_retomar") != 1 ||
		general(soloColtel, "creadas_en_rango") != 3 {
		t.Fatalf("informe filtrado por Coltel: %v", soloColtel["general"])
	}
	if colasConFiltro[coltel] != colas[coltel] || colasConFiltro[tigo] != colas[tigo] {
		t.Fatal("la cola por entidad no debía depender del filtro")
	}
	// Las tiendas y los asesores de tienda también se filtran.
	creadas := func(out map[string]any, list, idKey string, id int64) float64 {
		for _, raw := range out[list].([]any) {
			if m := raw.(map[string]any); int64(m[idKey].(float64)) == id {
				return m["creadas"].(float64)
			}
		}
		return 0
	}
	if got := creadas(soloTigo, "asesores_tienda", "user_id", creator); got != 3 {
		t.Fatalf("solicitudes de Tigo registradas por el asesor de tienda: %v, se esperaban 3", got)
	}
	if got := creadas(all, "asesores_tienda", "user_id", creator); got != 6 {
		t.Fatalf("solicitudes registradas por el asesor de tienda sin filtro: %v, se esperaban 6", got)
	}

	// Gestiones por agente: cada asesor sale con su entidad. Con el filtro
	// salen los que atienden esa entidad y los que tengan gestiones en ella.
	// El asesor sin entidad no atiende ninguna mientras Mixto esté desactivado.
	type agent struct {
		entidad               string
		enGestion, porRetomar float64
	}
	agents := func(out map[string]any) map[int64]agent {
		got := map[int64]agent{}
		for _, raw := range out["agentes"].([]any) {
			m := raw.(map[string]any)
			got[int64(m["agent_id"].(float64))] = agent{m["entidad"].(string), m["en_gestion"].(float64), m["por_retomar"].(float64)}
		}
		return got
	}
	todos := agents(all)
	if todos[deTigo] != (agent{labelTigo, 0, 0}) || todos[deColtel] != (agent{labelColtel, 0, 1}) || todos[mixto] != (agent{"Sin operación", 1, 0}) {
		t.Fatalf("cada asesor debía salir con su entidad y sus gestiones: %v %v %v", todos[deTigo], todos[deColtel], todos[mixto])
	}
	enTigo := agents(soloTigo)
	if enTigo[deTigo] != (agent{labelTigo, 0, 0}) {
		t.Fatalf("con el filtro por Tigo debía salir su asesor, sin gestiones de otra entidad: %v", enTigo[deTigo])
	}
	for name, id := range map[string]int64{"un asesor de Coltel": deColtel, "un asesor sin entidad": mixto} {
		if _, ok := enTigo[id]; ok {
			t.Fatalf("con el filtro por Tigo no debía salir %s sin gestiones en Tigo", name)
		}
	}
	enColtel := agents(soloColtel)
	if enColtel[deColtel] != (agent{labelColtel, 0, 1}) || enColtel[mixto] != (agent{"Sin operación", 1, 0}) {
		t.Fatalf("filtro por Coltel: %v %v", enColtel[deColtel], enColtel[mixto])
	}
	if _, ok := enColtel[deTigo]; ok {
		t.Fatal("con el filtro por Coltel no debía salir el asesor de Tigo")
	}
	// Con Mixto activado por configuración, el asesor sin entidad vuelve a
	// atender todas las colas: sale en el filtro de cada entidad, como Mixto.
	f.a.mixto = true
	conMixto, _ := read(fmt.Sprint(tigo))
	f.a.mixto = false
	if got := agents(conMixto); got[mixto] != (agent{"Mixto", 0, 0}) || got[deTigo] != (agent{labelTigo, 0, 0}) || conMixto["mixto_enabled"] != true {
		t.Fatalf("con Mixto activado, el filtro por Tigo debía incluir al asesor Mixto: %v", got)
	}

	// Una entidad que no es una operación del catálogo se rechaza.
	for _, bad := range []string{"abc", "-1", "999999999999"} {
		if code, _, _ := f.get(sup, "/api/reports/dashboard?entidad="+bad); code != http.StatusBadRequest {
			t.Errorf("entidad %q debía rechazarse: %d", bad, code)
		}
	}
}
