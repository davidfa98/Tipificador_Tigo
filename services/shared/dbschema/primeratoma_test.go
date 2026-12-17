package dbschema

import (
	"os"
	"strings"
	"testing"
)

// Una base nueva (database/schema.sql) y una actualizada por el servicio deben
// terminar con la misma primera toma: el archivo lleva el bloque letra por letra.
func TestSchemaFileHasTheFirstTakeBlock(t *testing.T) {
	raw, err := os.ReadFile("../../../database/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), FirstTake.SQL+";") {
		t.Errorf("database/schema.sql no tiene el bloque de %q tal como está en primeratoma.go", FirstTake.Name)
	}
}

// beforeFirstTake crea las tablas como las dejó la versión anterior, con el
// disparador de updated_at y con solicitudes que ya tienen historial:
//
//	1 en cola, nunca tomada;
//	2 tomada a mano, devuelta y vuelta a tomar con la toma automática;
//	3 con historial pero sin ninguna toma (solo una retoma y un cierre);
//	4 tomada una vez con la toma automática.
var beforeFirstTake = []string{
	`CREATE FUNCTION set_updated_at() RETURNS trigger LANGUAGE plpgsql AS $f$
	 BEGIN NEW.updated_at := now(); RETURN NEW; END; $f$`,
	`CREATE TABLE solicitudes_cancelacion (
		id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
		estado_gestion text NOT NULL DEFAULT 'PENDIENTE',
		created_at timestamptz NOT NULL DEFAULT now(),
		updated_at timestamptz NOT NULL DEFAULT now())`,
	`CREATE TRIGGER solicitudes_set_updated_at BEFORE UPDATE ON solicitudes_cancelacion
		FOR EACH ROW EXECUTE FUNCTION set_updated_at()`,
	`CREATE TABLE gestion_historial (
		id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
		solicitud_id bigint NOT NULL REFERENCES solicitudes_cancelacion (id) ON DELETE CASCADE,
		accion text NOT NULL,
		created_at timestamptz NOT NULL DEFAULT now())`,
	`INSERT INTO solicitudes_cancelacion (estado_gestion, created_at, updated_at) VALUES
		('PENDIENTE',  '2026-01-05 08:00+00', '2026-01-05 08:00+00'),
		('EN_GESTION', '2026-01-05 08:00+00', '2026-01-05 09:30+00'),
		('GESTIONADO', '2026-01-05 08:00+00', '2026-01-05 10:00+00'),
		('EN_GESTION', '2026-01-05 08:00+00', '2026-01-05 08:20+00')`,
	`INSERT INTO gestion_historial (solicitud_id, accion, created_at) VALUES
		(1, 'CREACION',        '2026-01-05 08:00+00'),
		(2, 'CREACION',        '2026-01-05 08:00+00'),
		(2, 'TOMA_MANUAL',     '2026-01-05 08:10+00'),
		(2, 'DEVOLUCION',      '2026-01-05 08:40+00'),
		(2, 'TOMA_AUTOMATICA', '2026-01-05 09:30+00'),
		(3, 'CREACION',        '2026-01-05 08:00+00'),
		(3, 'RETOMA',          '2026-01-05 09:00+00'),
		(3, 'CIERRE',          '2026-01-05 10:00+00'),
		(4, 'CREACION',        '2026-01-05 08:00+00'),
		(4, 'TOMA_AUTOMATICA', '2026-01-05 08:20+00')`,
}

// primerasTomas lista la primera toma de cada solicitud, en UTC.
const primerasTomas = `
	SELECT string_agg(id || '=' || COALESCE(to_char(primera_toma_at AT TIME ZONE 'UTC', 'HH24:MI'), '-'), ' ' ORDER BY id)
	  FROM solicitudes_cancelacion`

// El paso lleva una base de la versión anterior a la actual: llena la primera
// toma de lo que ya existía sin tocar su fecha de modificación, el disparador
// la mantiene después igual al mínimo del historial, y se puede repetir.
func TestPrimeraTomaEsquema(t *testing.T) {
	pool, ctx := testPool(t)
	for _, sql := range beforeFirstTake {
		mustExec(t, ctx, pool, sql)
	}
	if query[bool](t, ctx, pool, FirstTake.Done) {
		t.Fatal("sin aplicar, el paso debía estar pendiente")
	}
	if pending := Apply(ctx, pool, []Step{FirstTake}, 0); len(pending) != 0 {
		t.Fatalf("no debía quedar nada pendiente: %s", names(pending))
	}
	if !query[bool](t, ctx, pool, FirstTake.Done) {
		t.Fatal("aplicado, el paso debía quedar hecho")
	}

	// Lo que ya existía: la primera toma es la más antigua del historial y solo
	// cuentan la toma manual y la automática, como en el informe.
	if got := query[string](t, ctx, pool, primerasTomas); got != "1=- 2=08:10 3=- 4=08:20" {
		t.Errorf("primera toma de las solicitudes que ya existían: %s", got)
	}
	// Llenar la columna no es un cambio de la solicitud: updated_at queda como estaba.
	if got := query[string](t, ctx, pool, `
		SELECT string_agg(to_char(updated_at AT TIME ZONE 'UTC', 'HH24:MI'), ' ' ORDER BY id)
		  FROM solicitudes_cancelacion`); got != "08:00 09:30 10:00 08:20" {
		t.Errorf("el llenado inicial no debía cambiar updated_at: %s", got)
	}
	// Y el disparador de updated_at queda encendido para lo que venga después.
	mustExec(t, ctx, pool, `UPDATE solicitudes_cancelacion SET estado_gestion = 'RETOMAR' WHERE id = 4`)
	if !query[bool](t, ctx, pool, `SELECT updated_at > now() - interval '1 minute' FROM solicitudes_cancelacion WHERE id = 4`) {
		t.Error("el disparador de updated_at debía quedar encendido")
	}

	// De aquí en adelante la mantiene el disparador del historial.
	const insert = `INSERT INTO gestion_historial (solicitud_id, accion, created_at) VALUES `
	// La primera toma de una solicitud que estaba en cola.
	mustExec(t, ctx, pool, insert+`(1, 'TOMA_AUTOMATICA', '2026-01-05 11:00+00')`)
	// Devolverla y volverla a tomar no la cambia, y una retoma no es una toma.
	mustExec(t, ctx, pool, insert+`(1, 'DEVOLUCION', '2026-01-05 11:30+00'), (1, 'TOMA_MANUAL', '2026-01-05 12:00+00')`)
	mustExec(t, ctx, pool, insert+`(3, 'RETOMA', '2026-01-05 12:00+00'), (3, 'ACTUALIZACION', '2026-01-05 12:05+00')`)
	// Una toma más antigua que se cargue después (datos cargados con SQL) sí la adelanta.
	mustExec(t, ctx, pool, insert+`(4, 'TOMA_MANUAL', '2026-01-05 08:15+00')`)
	// Una solicitud nueva con su historial completo en una sola instrucción.
	mustExec(t, ctx, pool, `INSERT INTO solicitudes_cancelacion (created_at) VALUES ('2026-01-05 13:00+00')`)
	mustExec(t, ctx, pool, insert+`(5, 'CREACION', '2026-01-05 13:00+00'), (5, 'TOMA_MANUAL', '2026-01-05 13:45+00'),
		(5, 'DEVOLUCION', '2026-01-05 13:50+00'), (5, 'TOMA_AUTOMATICA', '2026-01-05 13:40+00')`)
	if got := query[string](t, ctx, pool, primerasTomas); got != "1=11:00 2=08:10 3=- 4=08:15 5=13:40" {
		t.Errorf("primera toma mantenida por el disparador: %s", got)
	}
	// Siempre coincide con lo que el informe leía antes del historial.
	if n := query[int](t, ctx, pool, `
		SELECT count(*) FROM solicitudes_cancelacion s
		 WHERE s.primera_toma_at IS DISTINCT FROM (
		         SELECT min(h.created_at) FROM gestion_historial h
		          WHERE h.solicitud_id = s.id AND h.accion IN ('TOMA_MANUAL', 'TOMA_AUTOMATICA'))`); n != 0 {
		t.Errorf("la columna debía coincidir con el mínimo del historial en todas: difieren %d", n)
	}

	// Repetir el paso no vuelve a llenar ni cambia nada: el llenado es de una sola vez.
	mustExec(t, ctx, pool, `ALTER TABLE solicitudes_cancelacion DISABLE TRIGGER solicitudes_set_updated_at`)
	mustExec(t, ctx, pool, `UPDATE solicitudes_cancelacion SET primera_toma_at = NULL WHERE id = 2`)
	mustExec(t, ctx, pool, `ALTER TABLE solicitudes_cancelacion ENABLE TRIGGER solicitudes_set_updated_at`)
	mustExec(t, ctx, pool, FirstTake.SQL)
	if pending := Apply(ctx, pool, []Step{FirstTake}, 0); len(pending) != 0 {
		t.Fatalf("repetir no debía dejar nada pendiente: %s", names(pending))
	}
	if got := query[string](t, ctx, pool, primerasTomas); got != "1=11:00 2=- 3=- 4=08:15 5=13:40" {
		t.Errorf("repetir el paso no debía volver a llenar la columna: %s", got)
	}
	if n := query[int](t, ctx, pool, `
		SELECT count(*) FROM pg_trigger
		 WHERE tgname = 'gestion_historial_primera_toma' AND tgrelid = to_regclass('gestion_historial')`); n != 1 {
		t.Errorf("debía quedar un solo disparador de la primera toma: %d", n)
	}
	if n := query[int](t, ctx, pool, `
		SELECT count(*) FROM pg_trigger
		 WHERE tgname = 'solicitudes_set_updated_at' AND tgenabled = 'O'
		   AND tgrelid = to_regclass('solicitudes_cancelacion')`); n != 1 {
		t.Errorf("el disparador de updated_at debía seguir encendido: %d", n)
	}
}

// El paso no depende del disparador de updated_at: en una base que no lo
// tenga también se aplica y llena la columna.
func TestPrimeraTomaSinDisparadorDeUpdatedAt(t *testing.T) {
	pool, ctx := testPool(t)
	mustExec(t, ctx, pool, `CREATE TABLE solicitudes_cancelacion (
		id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
		created_at timestamptz NOT NULL DEFAULT now())`)
	mustExec(t, ctx, pool, `CREATE TABLE gestion_historial (
		id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
		solicitud_id bigint NOT NULL REFERENCES solicitudes_cancelacion (id),
		accion text NOT NULL,
		created_at timestamptz NOT NULL DEFAULT now())`)
	mustExec(t, ctx, pool, `INSERT INTO solicitudes_cancelacion (created_at) VALUES ('2026-01-05 08:00+00'), ('2026-01-05 08:00+00')`)
	mustExec(t, ctx, pool, `INSERT INTO gestion_historial (solicitud_id, accion, created_at) VALUES (2, 'TOMA_MANUAL', '2026-01-05 08:30+00')`)
	if pending := Apply(ctx, pool, []Step{FirstTake}, 0); len(pending) != 0 {
		t.Fatalf("no debía quedar nada pendiente: %s", names(pending))
	}
	if got := query[string](t, ctx, pool, primerasTomas); got != "1=- 2=08:30" {
		t.Errorf("primera toma sin el disparador de updated_at: %s", got)
	}
}
