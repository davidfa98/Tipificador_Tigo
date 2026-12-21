package dbschema

import (
	"os"
	"strings"
	"testing"
)

// database/schema.sql lleva los bloques de rendimiento letra por letra, y ya
// no crea los dos índices por fecha que esos bloques retiran: si los creara,
// cada vez que se ejecutara el archivo se construirían para borrarlos enseguida.
func TestSchemaFileHasThePerformanceBlocks(t *testing.T) {
	raw, err := os.ReadFile("../../../database/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	schema := string(raw)
	for _, st := range Performance() {
		if !strings.Contains(schema, st.SQL+";") {
			t.Errorf("database/schema.sql no tiene el bloque de %q tal como está en rendimiento.go", st.Name)
		}
	}
	for _, viejo := range []string{
		"CREATE INDEX IF NOT EXISTS solicitudes_created_at_idx",
		"CREATE INDEX IF NOT EXISTS solicitudes_managed_at_idx",
	} {
		if strings.Contains(schema, viejo) {
			t.Errorf("database/schema.sql no debe volver a crear un índice que se retira: %q", viejo)
		}
	}
}

// beforePerformance crea las dos tablas como las deja la versión anterior (con
// las columnas que tocan los índices nuevos y los dos índices por fecha que se
// reemplazan) y unas solicitudes en cada estado.
var beforePerformance = []string{
	`CREATE TABLE solicitudes_cancelacion (
		id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
		regional_id bigint NOT NULL DEFAULT 1,
		tienda_id bigint NOT NULL DEFAULT 1,
		operacion_id bigint NOT NULL,
		producto_id bigint NOT NULL DEFAULT 1,
		entidad_call_id bigint,
		motivo_escalamiento_id bigint,
		estado_gestion text NOT NULL DEFAULT 'PENDIENTE',
		assigned_agent_id bigint,
		assigned_at timestamptz,
		managed_at timestamptz,
		primera_toma_at timestamptz,
		resultado_id bigint,
		motivo_id bigint,
		created_by_user_id bigint NOT NULL DEFAULT 1,
		created_at timestamptz NOT NULL DEFAULT now())`,
	`CREATE INDEX solicitudes_created_at_idx ON solicitudes_cancelacion (created_at)`,
	`CREATE INDEX solicitudes_managed_at_idx ON solicitudes_cancelacion (managed_at) WHERE managed_at IS NOT NULL`,
	`CREATE TABLE gestion_historial (
		id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
		solicitud_id bigint NOT NULL REFERENCES solicitudes_cancelacion (id) ON DELETE CASCADE,
		agent_id bigint,
		accion text NOT NULL,
		created_at timestamptz NOT NULL DEFAULT now())`,
	`INSERT INTO solicitudes_cancelacion (operacion_id, estado_gestion, assigned_agent_id, assigned_at, managed_at)
	 VALUES (1, 'PENDIENTE', NULL, NULL, NULL), (2, 'PENDIENTE', NULL, NULL, NULL),
	        (1, 'EN_GESTION', 7, now(), NULL), (1, 'RETOMAR', 7, now(), NULL),
	        (2, 'GESTIONADO', 8, now() - interval '1 hour', now())`,
	`INSERT INTO gestion_historial (solicitud_id, agent_id, accion)
	 VALUES (3, 7, 'TOMA_AUTOMATICA'), (4, 7, 'TOMA_MANUAL'), (4, 7, 'SEGUIMIENTO'),
	        (5, 8, 'TOMA_AUTOMATICA'), (5, 8, 'CIERRE'), (1, NULL, 'CREACION')`,
}

// Los pasos de rendimiento llevan una base de la versión anterior a la actual
// sin tocar ningún dato: crean los índices nuevos, retiran los dos que
// reemplazan, ajustan la limpieza automática y se pueden repetir.
func TestIndicesDeRendimientoEsquema(t *testing.T) {
	pool, ctx := testPool(t)
	for _, sql := range beforePerformance {
		mustExec(t, ctx, pool, sql)
	}
	const datos = `
		SELECT concat_ws(' / ',
		  (SELECT string_agg(concat_ws('|', id, operacion_id, estado_gestion, assigned_agent_id), ';' ORDER BY id)
		     FROM solicitudes_cancelacion),
		  (SELECT string_agg(concat_ws('|', id, solicitud_id, agent_id, accion), ';' ORDER BY id) FROM gestion_historial))`
	antes := query[string](t, ctx, pool, datos)
	for _, st := range Performance() {
		if query[bool](t, ctx, pool, st.Done) {
			t.Errorf("%q no debía estar aplicado todavía", st.Name)
		}
	}

	if pending := Apply(ctx, pool, Performance(), 0); len(pending) != 0 {
		t.Fatalf("no debía quedar nada pendiente: %s", names(pending))
	}
	const indices = `
		SELECT string_agg(c.relname, ',' ORDER BY c.relname)
		  FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
		 WHERE i.indrelid IN (to_regclass('solicitudes_cancelacion'), to_regclass('gestion_historial'))
		   AND NOT i.indisprimary AND i.indisvalid`
	const want = "gestion_historial_acciones_idx,solicitudes_cierre_informes_idx,solicitudes_en_curso_idx," +
		"solicitudes_pendientes_idx,solicitudes_registro_informes_idx"
	if got := query[string](t, ctx, pool, indices); got != want {
		t.Errorf("índices después de los pasos:\n  hay:      %s\n  se espera: %s", got, want)
	}
	// Los parciales solo llevan lo que está abierto.
	for index, cond := range map[string]string{
		"solicitudes_pendientes_idx":      "estado_gestion = 'PENDIENTE'",
		"solicitudes_en_curso_idx":        "'EN_GESTION'",
		"gestion_historial_acciones_idx":  "'CIERRE'",
		"solicitudes_cierre_informes_idx": "managed_at IS NOT NULL",
	} {
		def := query[string](t, ctx, pool, `SELECT pg_get_indexdef(to_regclass('`+index+`'))`)
		if !strings.Contains(def, " WHERE ") || !strings.Contains(def, cond) {
			t.Errorf("%s debía ser parcial (%s): %s", index, cond, def)
		}
	}
	if despues := query[string](t, ctx, pool, datos); despues != antes {
		t.Errorf("los pasos no debían cambiar ningún dato:\nantes:   %s\ndespués: %s", antes, despues)
	}
	// La tabla se sigue escribiendo igual.
	mustExec(t, ctx, pool, `UPDATE solicitudes_cancelacion SET estado_gestion = 'EN_GESTION', assigned_agent_id = 9 WHERE id = 1`)
	mustExec(t, ctx, pool, `INSERT INTO gestion_historial (solicitud_id, agent_id, accion) VALUES (1, 9, 'TOMA_MANUAL')`)

	// Repetirlos no cambia nada ni deja nada pendiente.
	for _, st := range Performance() {
		mustExec(t, ctx, pool, st.SQL)
	}
	if pending := Apply(ctx, pool, Performance(), 0); len(pending) != 0 {
		t.Fatalf("aplicados dos veces no debía quedar nada pendiente: %s", names(pending))
	}
	if got := query[string](t, ctx, pool, indices); got != want {
		t.Errorf("repetir los pasos no debía cambiar los índices: %s", got)
	}
}
