package dbschema

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
)

// Una base nueva (database/schema.sql) y una actualizada por los servicios
// deben terminar iguales: los bloques compartidos tienen que ser idénticos.
func TestSchemaFileHasTheSameBlocks(t *testing.T) {
	raw, err := os.ReadFile("../../../database/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	schema := string(raw)
	for _, st := range []Step{RoleLider, HistorialActions, DropHabeas, OneOpenPerClient, CedulaUsernames,
		RolePermissions, UserEntity, EncryptedData, SupervisorTiendaUsers, ScopeIndexes, DropUnusedNameIndex,
		TwoStepVerification, RoleBack} {
		if !strings.Contains(schema, st.SQL+";") {
			t.Errorf("database/schema.sql no tiene el bloque de %q tal como está en dbschema.go", st.Name)
		}
	}
	// El paso de transición no va en el archivo: una base nueva nace sin esas columnas.
	if strings.Contains(schema, HabeasOptional.SQL) {
		t.Errorf("database/schema.sql no debe incluir el paso de transición %q", HabeasOptional.Name)
	}
}

// oldVersion crea, en un esquema aparte, las tablas tal como las dejó la
// versión anterior (solo las columnas y reglas que tocan los pasos).
var oldVersion = []string{
	`CREATE TABLE users (
		id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
		username text NOT NULL,
		CONSTRAINT users_username_chk CHECK (username ~ '^[a-z0-9._-]{3,40}$'))`,
	`CREATE TABLE legal_notices (
		id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
		code text NOT NULL)`,
	`CREATE TABLE solicitudes_cancelacion (
		id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
		tipo_documento_id bigint NOT NULL,
		numero_documento text NOT NULL,
		producto_id bigint NOT NULL,
		operacion_id bigint NOT NULL,
		estado_gestion text NOT NULL DEFAULT 'PENDIENTE',
		habeas_data_notice_id bigint NOT NULL REFERENCES legal_notices (id),
		habeas_data_accepted_at timestamptz NOT NULL)`,
	`CREATE UNIQUE INDEX solicitudes_duplicada_abierta_key
		ON solicitudes_cancelacion (tipo_documento_id, numero_documento, producto_id, operacion_id)
		WHERE estado_gestion <> 'GESTIONADO'`,
	`CREATE TABLE gestion_historial (
		id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
		accion text NOT NULL,
		CONSTRAINT gestion_historial_accion_chk CHECK (accion IN ('CREACION', 'CIERRE')))`,
	`INSERT INTO users (username) VALUES ('admin'), ('1000000001')`,
	`INSERT INTO legal_notices (code) VALUES ('HABEAS_DATA')`,
	// El mismo cliente con dos solicitudes abiertas (distinto producto) y una cerrada.
	`INSERT INTO solicitudes_cancelacion
		(tipo_documento_id, numero_documento, producto_id, operacion_id, estado_gestion, habeas_data_notice_id, habeas_data_accepted_at)
	 VALUES (1, '80123456', 1, 1, 'PENDIENTE', 1, now()),
	        (1, '80123456', 2, 1, 'RETOMAR', 1, now()),
	        (1, '80123456', 1, 1, 'GESTIONADO', 1, now()),
	        (1, '52000111', 1, 1, 'PENDIENTE', 1, now())`,
}

// testPool abre un pool cuyo search_path es un esquema nuevo y vacío, para no
// tocar las tablas reales de la base de pruebas. Requiere TEST_DATABASE_URL.
func testPool(t *testing.T) (*pgxpool.Pool, context.Context) {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL no definida")
	}
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("dbschema_it_%d", time.Now().UnixNano())
	cfg.MaxConns = 4
	cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeExec
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE") })
	return pool, ctx
}

func names(steps []Step) string {
	out := make([]string, len(steps))
	for i, st := range steps {
		out[i] = st.Name
	}
	return strings.Join(out, " | ")
}

func mustExec(t *testing.T, ctx context.Context, pool *pgxpool.Pool, sql string) {
	t.Helper()
	if _, err := pool.Exec(ctx, sql); err != nil {
		t.Fatalf("%v\n%s", err, sql)
	}
}

func query[T any](t *testing.T, ctx context.Context, pool *pgxpool.Pool, sql string) T {
	t.Helper()
	var v T
	if err := pool.QueryRow(ctx, sql).Scan(&v); err != nil {
		t.Fatalf("%v\n%s", err, sql)
	}
	return v
}

// Recorre la actualización completa de una base de la versión anterior con
// datos que al principio no dejan aplicar todo: un cliente con dos solicitudes
// abiertas y un usuario que ingresa con letras.
func TestUpgradeFromPreviousVersion(t *testing.T) {
	pool, ctx := testPool(t)
	for _, sql := range oldVersion {
		mustExec(t, ctx, pool, sql)
	}
	cleanup := DropHabeas
	cleanup.After = time.Hour
	steps := []Step{HistorialActions, HabeasOptional, OneOpenPerClient, CedulaUsernames, cleanup}

	// 1. Recién desplegada: se aplica lo que no rompe a la versión anterior y
	// lo que los datos permiten.
	pending := Apply(ctx, pool, steps, 0)
	if got, want := names(pending), names([]Step{OneOpenPerClient, CedulaUsernames, cleanup}); got != want {
		t.Fatalf("pendientes tras el arranque = %q, se esperaba %q", got, want)
	}
	mustExec(t, ctx, pool, `INSERT INTO gestion_historial (accion) VALUES ('DEVOLUCION')`)
	// Esta versión registra sin tratamiento de datos...
	mustExec(t, ctx, pool, `INSERT INTO solicitudes_cancelacion (tipo_documento_id, numero_documento, producto_id, operacion_id)
		VALUES (1, '1010101010', 1, 1)`)
	// ...y la anterior, que sigue viva durante el despliegue, todavía puede
	// escribirlo y conserva su regla de duplicados.
	mustExec(t, ctx, pool, `INSERT INTO solicitudes_cancelacion
		(tipo_documento_id, numero_documento, producto_id, operacion_id, habeas_data_notice_id, habeas_data_accepted_at)
		VALUES (1, '2020202020', 1, 1, 1, now())`)
	if !query[bool](t, ctx, pool, `SELECT to_regclass('solicitudes_duplicada_abierta_key') IS NOT NULL
		AND to_regclass('solicitudes_cliente_abierta_key') IS NULL AND to_regclass('legal_notices') IS NOT NULL`) {
		t.Fatal("con datos pendientes no debía cambiar la regla de duplicados ni borrarse el aviso legal")
	}

	// 2. Se corrigen los datos: los pasos que esperaban se aplican solos.
	mustExec(t, ctx, pool, `UPDATE solicitudes_cancelacion SET estado_gestion = 'GESTIONADO'
		WHERE numero_documento = '80123456' AND estado_gestion = 'RETOMAR'`)
	mustExec(t, ctx, pool, `UPDATE users SET username = '79000001' WHERE username = 'admin'`)
	pending = Apply(ctx, pool, pending, 0)
	if got, want := names(pending), cleanup.Name; got != want {
		t.Fatalf("pendientes tras corregir los datos = %q, se esperaba %q", got, want)
	}
	if !query[bool](t, ctx, pool, `SELECT to_regclass('solicitudes_duplicada_abierta_key') IS NULL
		AND to_regclass('solicitudes_cliente_abierta_key') IS NOT NULL`) {
		t.Fatal("debía quedar solo el índice de una solicitud abierta por cliente")
	}
	if _, err := pool.Exec(ctx, `INSERT INTO solicitudes_cancelacion (tipo_documento_id, numero_documento, producto_id, operacion_id)
		VALUES (1, '80123456', 2, 2)`); err == nil {
		t.Fatal("la base debía rechazar una segunda solicitud abierta del mismo cliente")
	}
	mustExec(t, ctx, pool, `INSERT INTO solicitudes_cancelacion
		(tipo_documento_id, numero_documento, producto_id, operacion_id, estado_gestion)
		VALUES (1, '80123456', 2, 2, 'GESTIONADO')`)
	if _, err := pool.Exec(ctx, `INSERT INTO users (username) VALUES ('sup.call')`); err == nil {
		t.Fatal("la base debía rechazar un usuario de ingreso con letras")
	}
	mustExec(t, ctx, pool, `INSERT INTO users (username) VALUES ('1000000002')`)

	// 3. Pasado el tiempo de gracia se borra lo que solo usaba la versión
	// anterior. Maintain termina cuando ya no queda nada pendiente.
	finished := make(chan struct{})
	go func() {
		Maintain(ctx, pool, pending, time.Now().Add(-2*time.Hour), 10*time.Millisecond)
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(30 * time.Second):
		t.Fatal("Maintain no terminó de aplicar los pasos pendientes")
	}
	if !query[bool](t, ctx, pool, cleanup.Done) {
		t.Fatal("debían borrarse la tabla de avisos legales y las columnas del tratamiento de datos")
	}
	if n := query[int](t, ctx, pool, `SELECT count(*) FROM solicitudes_cancelacion`); n != 7 {
		t.Fatalf("la actualización no debía borrar solicitudes: quedaron %d de 7", n)
	}

	// 4. Sobre una base ya actualizada ningún paso cambia nada.
	if pending := Apply(ctx, pool, steps, 2*time.Hour); len(pending) != 0 {
		t.Fatalf("no debía quedar nada pendiente: %s", names(pending))
	}
}

// Antes del tiempo de gracia un paso no se aplica aunque los datos lo permitan.
func TestStepWaitsForUptime(t *testing.T) {
	pool, ctx := testPool(t)
	for _, sql := range oldVersion {
		mustExec(t, ctx, pool, sql)
	}
	cleanup := DropHabeas
	cleanup.After = 30 * time.Minute
	if pending := Apply(ctx, pool, []Step{cleanup}, 29*time.Minute); len(pending) != 1 {
		t.Fatal("el paso debía esperar")
	}
	if !query[bool](t, ctx, pool, `SELECT to_regclass('legal_notices') IS NOT NULL`) {
		t.Fatal("no debía borrarse nada antes de tiempo")
	}
	if pending := Apply(ctx, pool, []Step{cleanup}, 30*time.Minute); len(pending) != 0 {
		t.Fatal("cumplido el tiempo el paso debía aplicarse")
	}
}

// Si la base no tiene las tablas, el paso queda pendiente con su error en vez
// de detener el servicio con un pánico.
func TestMissingTablesStayPending(t *testing.T) {
	pool, ctx := testPool(t)
	steps := []Step{HistorialActions, HabeasOptional, OneOpenPerClient, CedulaUsernames, DropHabeas}
	defer func(d time.Duration) { startupPause = d }(startupPause)
	startupPause = time.Millisecond
	if pending := Apply(ctx, pool, steps, time.Hour); len(pending) != len(steps) {
		t.Fatalf("sin tablas todos los pasos quedan pendientes: %s", names(pending))
	}
}

// previousRelease crea, en un esquema aparte, las tablas tal como las dejó la
// versión anterior a los permisos configurables, la entidad por usuario y el
// cifrado (solo las columnas, reglas e índices que tocan esos pasos).
var previousRelease = []string{
	`CREATE TABLE catalog_items (
		id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
		catalog_type text NOT NULL,
		label text NOT NULL)`,
	`CREATE TABLE users (
		id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
		username text NOT NULL,
		role text NOT NULL)`,
	`CREATE TABLE solicitudes_cancelacion (
		id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
		tipo_documento_id bigint NOT NULL,
		operacion_id bigint NOT NULL,
		regional_id bigint NOT NULL DEFAULT 1,
		numero_documento text NOT NULL,
		numero_contacto_1 text NOT NULL,
		numero_contacto_2 text,
		numero_qr text NOT NULL,
		estado_gestion text NOT NULL DEFAULT 'PENDIENTE',
		created_at timestamptz NOT NULL DEFAULT now(),
		CONSTRAINT solicitudes_documento_chk CHECK (numero_documento ~ '^[A-Z0-9]{4,20}$'),
		CONSTRAINT solicitudes_contacto_1_chk CHECK (numero_contacto_1 ~ '^[0-9]{10}$'),
		CONSTRAINT solicitudes_contacto_2_chk CHECK (numero_contacto_2 IS NULL OR numero_contacto_2 ~ '^[0-9]{10}$'),
		CONSTRAINT solicitudes_qr_chk CHECK (numero_qr ~ '^[0-9]{10}$'))`,
	`CREATE INDEX solicitudes_documento_idx ON solicitudes_cancelacion (numero_documento)`,
	`CREATE INDEX solicitudes_contacto_1_idx ON solicitudes_cancelacion (numero_contacto_1)`,
	`CREATE INDEX solicitudes_contacto_2_idx ON solicitudes_cancelacion (numero_contacto_2) WHERE numero_contacto_2 IS NOT NULL`,
	`CREATE INDEX solicitudes_qr_idx ON solicitudes_cancelacion (numero_qr)`,
	`CREATE UNIQUE INDEX solicitudes_cliente_abierta_key
		ON solicitudes_cancelacion (tipo_documento_id, numero_documento) WHERE estado_gestion <> 'GESTIONADO'`,
	`INSERT INTO catalog_items (catalog_type, label) VALUES ('OPERACION', 'Tigo'), ('OPERACION', 'Coltel')`,
	`INSERT INTO users (username, role) VALUES ('1000000001', 'ADMINISTRADOR'), ('1000000002', 'ASESOR_CALL')`,
	`INSERT INTO solicitudes_cancelacion (tipo_documento_id, operacion_id, numero_documento, numero_contacto_1, numero_qr)
	 VALUES (1, 1, '80123456', '3001234567', '3001234567'), (1, 2, '52000111', '3109876543', '3109876543')`,
}

// Recorre la actualización de una base de la versión anterior: aparecen la
// matriz de permisos con sus valores iniciales, la entidad por usuario (nadie
// queda con entidad: se asignan a mano), las columnas para guardar cifrados
// los datos del cliente y el índice de lo abierto por regional, sin perder ni
// romper lo que ya estaba guardado.
func TestUpgradeAddsPermissionsEntityAndEncryption(t *testing.T) {
	pool, ctx := testPool(t)
	for _, sql := range previousRelease {
		mustExec(t, ctx, pool, sql)
	}
	if pending := Apply(ctx, pool, Common(), 0); len(pending) != 0 {
		t.Fatalf("no debía quedar nada pendiente: %s", names(pending))
	}

	// 1. Permisos por rol: la matriz inicial de la base es la misma del código.
	rows, err := pool.Query(ctx, `SELECT role, module, allowed FROM role_permissions`)
	if err != nil {
		t.Fatal(err)
	}
	seeded := auth.Matrix{}
	for rows.Next() {
		var role, module string
		var allowed bool
		if err := rows.Scan(&role, &module, &allowed); err != nil {
			t.Fatal(err)
		}
		if seeded[role] == nil {
			seeded[role] = map[string]bool{}
		}
		seeded[role][module] = allowed
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := auth.DefaultMatrix()
	for _, role := range auth.AllRoles {
		if role == auth.RoleAdministrador || role == auth.RoleBack {
			// Sin filas: sus módulos son fijos. El Administrador conserva
			// siempre acceso total y el Back de Accesos solo tiene Usuarios.
			if len(seeded[role]) != 0 {
				t.Errorf("%s no debía tener filas en role_permissions: %v", role, seeded[role])
			}
			continue
		}
		for _, module := range auth.AllModules {
			got, ok := seeded[role][module]
			if !ok {
				t.Errorf("falta el permiso inicial %s/%s", role, module)
			}
			// Una casilla fija no depende de lo que haya guardado.
			if locked, _ := auth.Locked(role, module); !locked && got != want[role][module] {
				t.Errorf("permiso inicial %s/%s = %v, se esperaba %v", role, module, got, want[role][module])
			}
		}
	}
	// Con lo sembrado, la matriz vigente es la inicial del código, casilla por
	// casilla.
	vigente := seeded.Complete()
	for _, role := range auth.AllRoles {
		for _, module := range auth.AllModules {
			if vigente[role][module] != want[role][module] {
				t.Errorf("permiso vigente %s/%s = %v, se esperaba %v", role, module, vigente[role][module], want[role][module])
			}
		}
	}
	// Control de accesos centralizado: las filas de Usuarios de los dos
	// supervisores se siembran como en las versiones anteriores. La del
	// Supervisor Tienda no decide nada; la del Supervisor Call sí, porque
	// administra a los asesores de su entidad. Con la matriz sembrada
	// administran usuarios el Administrador, el Líder, el Back de Accesos y
	// el Supervisor Call.
	if !seeded[auth.RoleSupervisorTienda][auth.ModuleUsuarios] || !seeded[auth.RoleSupervisorCall][auth.ModuleUsuarios] ||
		!seeded[auth.RoleLider][auth.ModuleUsuarios] {
		t.Error("las filas de Usuarios del Líder y de los supervisores debían sembrarse como en la versión anterior")
	}
	for _, role := range auth.AllRoles {
		administra := role == auth.RoleAdministrador || role == auth.RoleLider || role == auth.RoleBack ||
			role == auth.RoleSupervisorCall
		if seeded.Allowed(role, auth.ModuleUsuarios) != administra {
			t.Errorf("Usuarios para %s con la matriz sembrada = %v, se esperaba %v", role, !administra, administra)
		}
	}
	// La base no admite restringir al Administrador ni módulos inventados.
	for _, bad := range []string{
		`INSERT INTO role_permissions (role, module, allowed) VALUES ('ADMINISTRADOR', 'USUARIOS', FALSE)`,
		`INSERT INTO role_permissions (role, module, allowed) VALUES ('LIDER', 'NOMINA', TRUE)`,
	} {
		if _, err := pool.Exec(ctx, bad); err == nil {
			t.Errorf("la base debía rechazar: %s", bad)
		}
	}
	// Volver a ejecutar los bloques (como hace database/schema.sql) no pisa lo
	// que el Administrador haya configurado.
	mustExec(t, ctx, pool, `UPDATE role_permissions SET allowed = FALSE, updated_by_user_id = 1
		WHERE role = 'SUPERVISOR_TIENDA' AND module = 'USUARIOS'`)
	mustExec(t, ctx, pool, `UPDATE role_permissions SET allowed = TRUE, updated_by_user_id = 1
		WHERE role = 'ASESOR_CALL' AND module = 'INFORMES'`)
	mustExec(t, ctx, pool, RolePermissions.SQL)
	mustExec(t, ctx, pool, SupervisorTiendaUsers.SQL)
	if query[bool](t, ctx, pool, `SELECT allowed FROM role_permissions WHERE role = 'SUPERVISOR_TIENDA' AND module = 'USUARIOS'`) ||
		!query[bool](t, ctx, pool, `SELECT allowed FROM role_permissions WHERE role = 'ASESOR_CALL' AND module = 'INFORMES'`) {
		t.Error("reaplicar el esquema no debía devolver los permisos a su valor inicial")
	}
	// El historial exige quién hizo el cambio.
	if _, err := pool.Exec(ctx, `INSERT INTO permission_audit (role, module, allowed_before, allowed_after)
		VALUES ('LIDER', 'INFORMES', TRUE, FALSE)`); err == nil {
		t.Error("el historial debía exigir el usuario que hizo el cambio")
	}
	mustExec(t, ctx, pool, `INSERT INTO permission_audit (changed_by_user_id, role, module, allowed_before, allowed_after)
		VALUES (1, 'LIDER', 'INFORMES', TRUE, FALSE)`)

	// 2. Entidad por usuario: a los que ya existían no se les asigna ninguna
	// (los reasigna una persona, con database/usuarios_en_mixto.sql) y la
	// entidad debe ser un valor del catálogo.
	if n := query[int](t, ctx, pool, `SELECT count(*) FROM users WHERE entidad_id IS NOT NULL`); n != 0 {
		t.Errorf("la actualización no debía asignar entidades: %d usuarios con entidad", n)
	}
	mustExec(t, ctx, pool, `UPDATE users SET entidad_id = 2 WHERE username = '1000000002'`)
	if _, err := pool.Exec(ctx, `UPDATE users SET entidad_id = 999 WHERE username = '1000000002'`); err == nil {
		t.Error("la entidad debía ser un valor del catálogo")
	}

	// 3. Cifrado: lo guardado sigue ahí, en claro y sin huella, hasta que el
	// servicio lo cifre. La versión anterior puede seguir escribiendo en claro
	// mientras termina el despliegue, y esta escribe cifrado.
	if n := query[int](t, ctx, pool, `SELECT count(*) FROM solicitudes_cancelacion
		WHERE numero_documento IN ('80123456', '52000111') AND numero_documento_hash IS NULL`); n != 2 {
		t.Fatalf("la actualización no debía tocar las solicitudes guardadas: %d de 2", n)
	}
	mustExec(t, ctx, pool, `INSERT INTO solicitudes_cancelacion (tipo_documento_id, operacion_id, numero_documento, numero_contacto_1, numero_qr)
		VALUES (1, 1, '1010101010', '3000000000', '3000000000')`)
	const enc = `'enc:v1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA'`
	mustExec(t, ctx, pool, `INSERT INTO solicitudes_cancelacion
		(tipo_documento_id, operacion_id, numero_documento, numero_documento_hash, numero_contacto_1, numero_contacto_1_hash,
		 numero_contacto_2, numero_contacto_2_hash, numero_qr, numero_qr_hash)
		VALUES (1, 1, `+enc+`, 'huella-a', `+enc+`, 'h1', `+enc+`, 'h2', `+enc+`, 'h3')`)
	for _, bad := range []string{`'abc'`, `'enc:v1:corto'`, `'enc:v2:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA'`, `'300123456'`} {
		if _, err := pool.Exec(ctx, `INSERT INTO solicitudes_cancelacion
			(tipo_documento_id, operacion_id, numero_documento, numero_contacto_1, numero_qr)
			VALUES (1, 1, '99887766', `+bad+`, '3000000000')`); err == nil {
			t.Errorf("la base debía rechazar el teléfono %s", bad)
		}
	}
	// Una sola solicitud abierta por cliente, ahora por la huella del documento.
	if _, err := pool.Exec(ctx, `INSERT INTO solicitudes_cancelacion
		(tipo_documento_id, operacion_id, numero_documento, numero_documento_hash, numero_contacto_1, numero_qr)
		VALUES (1, 2, 'enc:v1:BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB', 'huella-a', '3000000000', '3000000000')`); err == nil {
		t.Error("la base debía rechazar una segunda solicitud abierta del mismo cliente (misma huella)")
	}
	mustExec(t, ctx, pool, `INSERT INTO solicitudes_cancelacion
		(tipo_documento_id, operacion_id, numero_documento, numero_documento_hash, numero_contacto_1, numero_qr, estado_gestion)
		VALUES (1, 2, 'enc:v1:BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB', 'huella-a', '3000000000', '3000000000', 'GESTIONADO')`)
	// Se busca por las huellas: los índices sobre el dato en claro ya no sirven
	// y se retiran; quedan los de las huellas y el de la cola por entidad.
	if !query[bool](t, ctx, pool, `SELECT to_regclass('solicitudes_documento_idx') IS NULL
		AND to_regclass('solicitudes_contacto_1_idx') IS NULL AND to_regclass('solicitudes_contacto_2_idx') IS NULL
		AND to_regclass('solicitudes_qr_idx') IS NULL
		AND to_regclass('solicitudes_documento_hash_idx') IS NOT NULL AND to_regclass('solicitudes_contacto_1_hash_idx') IS NOT NULL
		AND to_regclass('solicitudes_contacto_2_hash_idx') IS NOT NULL AND to_regclass('solicitudes_qr_hash_idx') IS NOT NULL
		AND to_regclass('solicitudes_cola_entidad_idx') IS NOT NULL AND to_regclass('solicitudes_sin_cifrar_idx') IS NOT NULL`) {
		t.Error("los índices no quedaron como se esperaba")
	}
	// El índice de lo abierto por regional: parcial, solo solicitudes abiertas.
	if def := query[string](t, ctx, pool, `SELECT indexdef FROM pg_indexes
		WHERE schemaname = current_schema() AND indexname = 'solicitudes_abiertas_regional_idx'`); !strings.Contains(def, "(regional_id, estado_gestion, created_at)") ||
		!strings.Contains(def, "WHERE (estado_gestion <> 'GESTIONADO'::text)") {
		t.Errorf("el índice de lo abierto por regional no quedó como se esperaba: %s", def)
	}

	// 4. Sobre una base ya actualizada ningún paso cambia nada.
	if pending := Apply(ctx, pool, Common(), time.Hour); len(pending) != 0 {
		t.Fatalf("no debía quedar nada pendiente: %s", names(pending))
	}
	if n := query[int](t, ctx, pool, `SELECT count(*) FROM solicitudes_cancelacion`); n != 5 {
		t.Fatalf("quedaron %d solicitudes, se esperaban 5", n)
	}
}

// supervisorTiendaUsuarios lee la casilla Usuarios del Supervisor Tienda.
func supervisorTiendaUsuarios(t *testing.T, ctx context.Context, pool *pgxpool.Pool) bool {
	t.Helper()
	return query[bool](t, ctx, pool,
		`SELECT allowed FROM role_permissions WHERE role = 'SUPERVISOR_TIENDA' AND module = 'USUARIOS'`)
}

// previousMatrix deja la matriz como la sembró la versión anterior: con el
// Supervisor Tienda sin el módulo Usuarios y sin que nadie la haya tocado.
func previousMatrix(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	for _, sql := range previousRelease {
		mustExec(t, ctx, pool, sql)
	}
	mustExec(t, ctx, pool, RolePermissions.SQL)
	mustExec(t, ctx, pool, `UPDATE role_permissions SET allowed = FALSE
		WHERE role = 'SUPERVISOR_TIENDA' AND module = 'USUARIOS'`)
}

// En una base que viene de la versión anterior, el Supervisor Tienda recupera
// el módulo Usuarios una sola vez: si después el Administrador se lo quita, ni
// los servicios al arrancar ni database/schema.sql se lo devuelven.
func TestSupervisorTiendaRecuperaUsuariosUnaSolaVez(t *testing.T) {
	pool, ctx := testPool(t)
	previousMatrix(t, ctx, pool)

	if pending := Apply(ctx, pool, Common(), 0); len(pending) != 0 {
		t.Fatalf("no debía quedar nada pendiente: %s", names(pending))
	}
	if !supervisorTiendaUsuarios(t, ctx, pool) {
		t.Fatal("la actualización debía devolverle Usuarios al Supervisor Tienda")
	}
	if n := query[int](t, ctx, pool, `SELECT count(*) FROM schema_marks WHERE name = 'supervisor_tienda_usuarios'`); n != 1 {
		t.Fatalf("el ajuste debía quedar anotado una vez: %d", n)
	}
	// Los demás permisos no se tocan.
	if n := query[int](t, ctx, pool, `SELECT count(*) FROM role_permissions
		WHERE allowed AND role IN ('ASESOR_CALL', 'ASESOR_TIENDA') AND module = 'USUARIOS'`); n != 0 {
		t.Fatalf("el ajuste solo debía tocar al Supervisor Tienda: %d asesores con Usuarios", n)
	}

	// El Administrador lo desmarca desde Roles y permisos.
	mustExec(t, ctx, pool, `UPDATE role_permissions SET allowed = FALSE, updated_by_user_id = 1
		WHERE role = 'SUPERVISOR_TIENDA' AND module = 'USUARIOS'`)
	if pending := Apply(ctx, pool, Common(), time.Hour); len(pending) != 0 {
		t.Fatalf("no debía quedar nada pendiente: %s", names(pending))
	}
	mustExec(t, ctx, pool, RolePermissions.SQL)
	mustExec(t, ctx, pool, SupervisorTiendaUsers.SQL)
	if supervisorTiendaUsuarios(t, ctx, pool) {
		t.Fatal("la decisión del Administrador debía respetarse al reaplicar el esquema")
	}
	if n := query[int](t, ctx, pool, `SELECT count(*) FROM schema_marks`); n != 1 {
		t.Fatalf("reaplicar el esquema no debía repetir la marca: %d", n)
	}
}

// Si el Administrador ya había decidido esa casilla antes de actualizar, la
// actualización no se la cambia.
func TestSupervisorTiendaRespetaLaDecisionDelAdministrador(t *testing.T) {
	pool, ctx := testPool(t)
	previousMatrix(t, ctx, pool)
	mustExec(t, ctx, pool, `UPDATE role_permissions SET updated_by_user_id = 1
		WHERE role = 'SUPERVISOR_TIENDA' AND module = 'USUARIOS'`)

	if pending := Apply(ctx, pool, Common(), 0); len(pending) != 0 {
		t.Fatalf("no debía quedar nada pendiente: %s", names(pending))
	}
	if supervisorTiendaUsuarios(t, ctx, pool) {
		t.Fatal("la casilla la había decidido el Administrador: no debía cambiar")
	}
}

// coordinadorRelease deja la base como la dejó la versión anterior al cambio
// de nombre: el rol se llamaba COORDINADOR en los usuarios, en la matriz de
// permisos (con una casilla que el Administrador había cambiado) y en el
// historial de permisos.
var coordinadorRelease = []string{
	`CREATE TABLE users (
		id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
		username text NOT NULL,
		role text NOT NULL,
		password_hash text NOT NULL DEFAULT 'hash',
		CONSTRAINT users_role_chk CHECK (role IN (
			'ADMINISTRADOR', 'COORDINADOR', 'SUPERVISOR_CALL', 'SUPERVISOR_TIENDA',
			'ASESOR_CALL', 'ASESOR_TIENDA')))`,
	`CREATE TABLE role_permissions (
		role text NOT NULL,
		module text NOT NULL,
		allowed boolean NOT NULL,
		updated_by_user_id bigint REFERENCES users (id),
		updated_at timestamptz NOT NULL DEFAULT now(),
		CONSTRAINT role_permissions_pkey PRIMARY KEY (role, module),
		CONSTRAINT role_permissions_role_chk CHECK (role IN (
			'COORDINADOR', 'SUPERVISOR_CALL', 'SUPERVISOR_TIENDA', 'ASESOR_CALL', 'ASESOR_TIENDA')))`,
	`CREATE TABLE permission_audit (
		id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
		changed_by_user_id bigint NOT NULL REFERENCES users (id),
		role text NOT NULL,
		module text NOT NULL,
		allowed_before boolean NOT NULL,
		allowed_after boolean NOT NULL,
		created_at timestamptz NOT NULL DEFAULT now())`,
	`INSERT INTO users (username, role, password_hash) VALUES
		('1000000001', 'ADMINISTRADOR', 'h-admin'), ('1000000002', 'COORDINADOR', 'h-coord-1'),
		('1000000003', 'COORDINADOR', 'h-coord-2'), ('1000000004', 'SUPERVISOR_CALL', 'h-sup')`,
	`INSERT INTO role_permissions (role, module, allowed, updated_by_user_id) VALUES
		('COORDINADOR', 'BUSQUEDA', TRUE, NULL), ('COORDINADOR', 'INFORMES', TRUE, NULL),
		('COORDINADOR', 'USUARIOS', TRUE, NULL), ('COORDINADOR', 'CATALOGOS', FALSE, 1),
		('COORDINADOR', 'FORMULARIO', FALSE, NULL), ('COORDINADOR', 'GESTION', FALSE, NULL),
		('SUPERVISOR_CALL', 'INFORMES', TRUE, NULL)`,
	`INSERT INTO permission_audit (changed_by_user_id, role, module, allowed_before, allowed_after)
		VALUES (1, 'COORDINADOR', 'CATALOGOS', TRUE, FALSE)`,
}

// El cambio de nombre conserva a los mismos usuarios, con todo lo demás
// igual, y los permisos que tenían (también los que cambió el Administrador).
// Después la base ya no admite COORDINADOR, y volver a aplicar los bloques no
// cambia nada.
func TestRolCoordinadorPasaALider(t *testing.T) {
	pool, ctx := testPool(t)
	for _, sql := range coordinadorRelease {
		mustExec(t, ctx, pool, sql)
	}
	type userRow struct {
		ID         int64
		Username   string
		Role, Hash string
	}
	readUsers := func() []userRow {
		t.Helper()
		rows, err := pool.Query(ctx, `SELECT id, username, role, password_hash FROM users ORDER BY id`)
		if err != nil {
			t.Fatal(err)
		}
		out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[userRow])
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	before := readUsers()

	if pending := Apply(ctx, pool, []Step{RoleLider, RolePermissions}, 0); len(pending) != 0 {
		t.Fatalf("no debía quedar nada pendiente: %s", names(pending))
	}
	after := readUsers()
	if len(after) != len(before) {
		t.Fatalf("cambió la cantidad de usuarios: %d -> %d", len(before), len(after))
	}
	for i, u := range before {
		want := u
		if u.Role == "COORDINADOR" {
			want.Role = auth.RoleLider
		}
		if after[i] != want {
			t.Errorf("usuario %d: %+v, se esperaba %+v", u.ID, after[i], want)
		}
	}
	// Los permisos conservan su valor, incluida la casilla que había cambiado
	// el Administrador, y quedan a nombre de LIDER; nada queda con el nombre
	// anterior.
	if n := query[int](t, ctx, pool, `SELECT count(*) FROM role_permissions WHERE role = 'COORDINADOR'`); n != 0 {
		t.Fatalf("quedaron %d permisos con COORDINADOR", n)
	}
	if !query[bool](t, ctx, pool, `SELECT NOT allowed AND updated_by_user_id = 1 FROM role_permissions
		WHERE role = 'LIDER' AND module = 'CATALOGOS'`) {
		t.Error("la casilla que había cambiado el Administrador debía conservarse")
	}
	if n := query[int](t, ctx, pool, `SELECT count(*) FROM role_permissions WHERE role = 'LIDER' AND allowed`); n != 3 {
		t.Errorf("el Líder debía conservar sus 3 módulos (Búsqueda, Informes y Usuarios): %d", n)
	}
	if n := query[int](t, ctx, pool, `SELECT count(*) FROM permission_audit WHERE role = 'LIDER'`); n != 1 {
		t.Errorf("el historial de permisos debía quedar a nombre del Líder: %d", n)
	}
	// La base ya no admite el nombre anterior.
	for _, bad := range []string{
		`UPDATE users SET role = 'COORDINADOR' WHERE username = '1000000002'`,
		`INSERT INTO role_permissions (role, module, allowed) VALUES ('COORDINADOR', 'NOMINA', TRUE)`,
	} {
		if _, err := pool.Exec(ctx, bad); err == nil {
			t.Errorf("la base debía rechazar: %s", bad)
		}
	}
	mustExec(t, ctx, pool, `INSERT INTO users (username, role) VALUES ('1000000005', 'LIDER')`)

	// Volver a aplicar no cambia nada (como al reiniciar un servicio o volver
	// a ejecutar database/schema.sql).
	snapshot := readUsers()
	mustExec(t, ctx, pool, RoleLider.SQL)
	if pending := Apply(ctx, pool, []Step{RoleLider, RolePermissions}, time.Hour); len(pending) != 0 {
		t.Fatalf("no debía quedar nada pendiente: %s", names(pending))
	}
	again := readUsers()
	if len(again) != len(snapshot) {
		t.Fatal("volver a aplicar no debía cambiar los usuarios")
	}
	for i := range snapshot {
		if again[i] != snapshot[i] {
			t.Errorf("volver a aplicar cambió al usuario %+v", again[i])
		}
	}
	if !query[bool](t, ctx, pool, `SELECT NOT allowed FROM role_permissions WHERE role = 'LIDER' AND module = 'CATALOGOS'`) {
		t.Error("volver a aplicar no debía pisar los permisos")
	}
}

// La verificación en dos pasos nace obligatoria para quienes administran
// usuarios (el Administrador, el Líder y el Back de Accesos) y apagada para
// los demás. La base no deja apagar la del Administrador ni guardar un secreto
// sin cifrar.
func TestVerificacionEnDosPasosEsquema(t *testing.T) {
	pool, ctx := testPool(t)
	for _, sql := range previousRelease {
		mustExec(t, ctx, pool, sql)
	}
	steps := append(Common(), TwoStepVerification, RoleBack)
	if pending := Apply(ctx, pool, steps, 0); len(pending) != 0 {
		t.Fatalf("no debía quedar nada pendiente: %s", names(pending))
	}
	rows, err := pool.Query(ctx, `SELECT role, required FROM mfa_role_settings`)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for rows.Next() {
		var role string
		var required bool
		if err := rows.Scan(&role, &required); err != nil {
			t.Fatal(err)
		}
		got[role] = required
	}
	rows.Close()
	for _, role := range auth.AllRoles {
		want := role == auth.RoleAdministrador || role == auth.RoleLider || role == auth.RoleBack
		if v, ok := got[role]; !ok || v != want {
			t.Errorf("%s: exigida=%v (existe=%v), se esperaba %v", role, v, ok, want)
		}
	}
	for _, bad := range []string{
		`UPDATE mfa_role_settings SET required = FALSE WHERE role = 'ADMINISTRADOR'`,
		`UPDATE users SET mfa_secret = 'JBSWY3DPEHPK3PXP' WHERE username = '1000000001'`,
		`INSERT INTO mfa_audit (actor_user_id, accion) VALUES (1, 'BORRADO')`,
	} {
		if _, err := pool.Exec(ctx, bad); err == nil {
			t.Errorf("la base debía rechazar: %s", bad)
		}
	}
	// Volver a aplicar no pisa lo configurado.
	mustExec(t, ctx, pool, `UPDATE mfa_role_settings SET required = TRUE WHERE role = 'ASESOR_CALL'`)
	mustExec(t, ctx, pool, TwoStepVerification.SQL)
	if !query[bool](t, ctx, pool, `SELECT required FROM mfa_role_settings WHERE role = 'ASESOR_CALL'`) {
		t.Error("volver a aplicar no debía cambiar la configuración por rol")
	}
}

// El rol Back de Accesos entra a una base de la versión anterior sin tocar lo
// que ya estaba: los usuarios, la matriz de permisos y lo que el Administrador
// haya decidido sobre la verificación en dos pasos. Desde entonces la base
// admite usuarios con ese rol y le exige la verificación.
func TestRolBackDeAccesosEsquema(t *testing.T) {
	pool, ctx := testPool(t)
	for _, sql := range previousRelease {
		mustExec(t, ctx, pool, sql)
	}
	if pending := Apply(ctx, pool, append(Common(), TwoStepVerification), 0); len(pending) != 0 {
		t.Fatalf("no debía quedar nada pendiente: %s", names(pending))
	}
	// La versión anterior no admite el rol.
	const nuevoBack = `INSERT INTO users (username, role) VALUES ('1000000010', 'BACK')`
	if _, err := pool.Exec(ctx, nuevoBack); err == nil {
		t.Fatal("antes del paso la base no debía admitir un usuario con rol BACK")
	}
	// Lo que el Administrador ya había decidido.
	mustExec(t, ctx, pool, `UPDATE mfa_role_settings SET required = TRUE WHERE role = 'SUPERVISOR_CALL'`)
	mustExec(t, ctx, pool, `UPDATE role_permissions SET allowed = FALSE WHERE role = 'SUPERVISOR_TIENDA' AND module = 'INFORMES'`)
	const permisos = `SELECT string_agg(concat_ws('/', role, module, allowed), ',' ORDER BY role, module) FROM role_permissions`
	antes := query[string](t, ctx, pool, permisos)

	if pending := Apply(ctx, pool, []Step{RoleBack}, 0); len(pending) != 0 {
		t.Fatalf("el rol Back de Accesos no debía quedar pendiente: %s", names(pending))
	}
	mustExec(t, ctx, pool, nuevoBack)
	for _, bad := range []string{
		`INSERT INTO users (username, role) VALUES ('1000000011', 'DUEÑO')`,
		`INSERT INTO mfa_role_settings (role, required) VALUES ('DUEÑO', TRUE)`,
		`INSERT INTO role_permissions (role, module, allowed) VALUES ('BACK', 'BUSQUEDA', TRUE)`,
	} {
		if _, err := pool.Exec(ctx, bad); err == nil {
			t.Errorf("la base debía rechazar: %s", bad)
		}
	}
	// Nace exigida para el Back de Accesos y no cambia la de nadie más.
	if got := query[string](t, ctx, pool, `
		SELECT string_agg(role, ',' ORDER BY role) FROM mfa_role_settings WHERE required`); got != "ADMINISTRADOR,BACK,LIDER,SUPERVISOR_CALL" {
		t.Errorf("roles con la verificación exigida = %s", got)
	}
	if n := query[int](t, ctx, pool, `SELECT count(*) FROM mfa_role_settings`); n != len(auth.AllRoles) {
		t.Errorf("mfa_role_settings debía tener una fila por rol: %d", n)
	}
	// La matriz de permisos queda como estaba, sin filas para el rol nuevo, y
	// los usuarios conservan su rol.
	if despues := query[string](t, ctx, pool, permisos); despues != antes {
		t.Errorf("el paso no debía tocar role_permissions:\nantes:   %s\ndespués: %s", antes, despues)
	}
	if got := query[string](t, ctx, pool, `SELECT string_agg(role, ',' ORDER BY id) FROM users`); got != "ADMINISTRADOR,ASESOR_CALL,BACK" {
		t.Errorf("los usuarios debían conservar su rol: %s", got)
	}

	// Volver a aplicar no pisa lo que el Administrador decida después.
	mustExec(t, ctx, pool, `UPDATE mfa_role_settings SET required = FALSE WHERE role = 'BACK'`)
	mustExec(t, ctx, pool, RoleBack.SQL)
	mustExec(t, ctx, pool, RoleBack.SQL)
	if query[bool](t, ctx, pool, `SELECT required FROM mfa_role_settings WHERE role = 'BACK'`) {
		t.Error("volver a aplicar no debía volver a exigir la verificación del Back de Accesos")
	}
	if pending := Apply(ctx, pool, []Step{RoleBack}, 0); len(pending) != 0 {
		t.Fatalf("aplicado dos veces no debía quedar pendiente: %s", names(pending))
	}
}

// Si el paso corre antes de que exista la tabla de la verificación en dos
// pasos, admite el rol en los usuarios y, cuando la tabla aparece, vuelve a
// quedar pendiente hasta completarla.
func TestRolBackDeAccesosSinVerificacionTodavia(t *testing.T) {
	pool, ctx := testPool(t)
	for _, sql := range previousRelease {
		mustExec(t, ctx, pool, sql)
	}
	if pending := Apply(ctx, pool, append(Common(), RoleBack), 0); len(pending) != 0 {
		t.Fatalf("no debía quedar nada pendiente: %s", names(pending))
	}
	mustExec(t, ctx, pool, `INSERT INTO users (username, role) VALUES ('1000000010', 'BACK')`)

	mustExec(t, ctx, pool, TwoStepVerification.SQL)
	if done := query[bool](t, ctx, pool, RoleBack.Done); done {
		t.Fatal("con la tabla recién creada el paso debía volver a quedar pendiente")
	}
	if pending := Apply(ctx, pool, []Step{RoleBack}, 0); len(pending) != 0 {
		t.Fatalf("el rol Back de Accesos no debía quedar pendiente: %s", names(pending))
	}
	if !query[bool](t, ctx, pool, `SELECT required FROM mfa_role_settings WHERE role = 'BACK'`) {
		t.Error("la verificación debía quedar exigida para el Back de Accesos")
	}
}
