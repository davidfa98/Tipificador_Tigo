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
)

// Una base nueva (database/schema.sql) y una actualizada por los servicios
// deben terminar iguales: los bloques compartidos tienen que ser idénticos.
func TestSchemaFileHasTheSameBlocks(t *testing.T) {
	raw, err := os.ReadFile("../../../database/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	schema := string(raw)
	for _, st := range []Step{HistorialActions, DropHabeas, OneOpenPerClient, CedulaUsernames} {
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
