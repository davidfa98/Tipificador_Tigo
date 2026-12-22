package dbschema

// Índices y ajustes que salieron de medir la plataforma con 1.480 usuarios,
// un millón de solicitudes y cinco millones de registros de historial
// (docs/INFORME_SEGURIDAD_RENDIMIENTO.md). Ninguno cambia datos ni resultados:
// solo la forma en que la base llega a ellos.
//
// Todos son pasos idempotentes con el candado común y lock_timeout: si una
// tabla está ocupada, el paso falla y se reintenta sin frenar a la operación.
// Crear un índice impide escribir en esa tabla mientras se construye; con el
// volumen de hoy es instantáneo. Con millones de filas, cada uno de los tres
// índices grandes tarda unos segundos: por eso van en pasos separados, para
// que las escrituras en espera pasen entre uno y otro.

// QueueIndexes crea los dos índices de lo que está abierto:
//
//   - solicitudes_pendientes_idx: solo las PENDIENTE, por entidad y
//     antigüedad, con las columnas del alcance dentro del índice. Contar la
//     cola de una entidad (que la pantalla de Gestión pide cada 10 segundos
//     por asesor) era recorrer el índice general y visitar en la tabla cada
//     pendiente para mirar su entidad de Call Center; ahora se cuenta solo con
//     el índice. Medido con 15.000 pendientes por entidad: de 22 a 30 ms pasó
//     a 4 ms.
//   - solicitudes_en_curso_idx: solo las EN_GESTION y RETOMAR, por entidad y
//     asesor. De él salen "en gestión" y "por retomar" de cada asesor en el
//     resumen de Gestión y en Informes: de 10 ms a 1,4 ms.
//
// Son parciales: una solicitud cerrada sale de ellos, así que se mantienen
// pequeños (1,5 MB y 0,8 MB con un millón de solicitudes) aunque la tabla
// crezca.
var QueueIndexes = Step{
	Name: "índices de la cola pendiente y de la gestión en curso",
	SQL: `DO $$
BEGIN
  PERFORM pg_advisory_xact_lock(hashtextextended('tipificador:schema', 0));
  PERFORM set_config('lock_timeout', '5s', true);
  CREATE INDEX IF NOT EXISTS solicitudes_pendientes_idx
    ON solicitudes_cancelacion (operacion_id, created_at, id)
    INCLUDE (entidad_call_id, regional_id, tienda_id, producto_id, motivo_escalamiento_id)
    WHERE estado_gestion = 'PENDIENTE';
  CREATE INDEX IF NOT EXISTS solicitudes_en_curso_idx
    ON solicitudes_cancelacion (operacion_id, assigned_agent_id)
    INCLUDE (estado_gestion, entidad_call_id, regional_id, tienda_id, producto_id, motivo_escalamiento_id)
    WHERE estado_gestion IN ('EN_GESTION', 'RETOMAR');
END
$$`,
	Done: `SELECT to_regclass('solicitudes_pendientes_idx') IS NOT NULL
	          AND to_regclass('solicitudes_en_curso_idx') IS NOT NULL`,
}

// HistoryActionsIndex crea gestion_historial_acciones_idx: las acciones que
// cuentan el resumen de Gestión y el informe por agente (cierres,
// seguimientos y tomas), por fecha y asesor, con la solicitud dentro del
// índice. Esas consultas recorrían el índice por fecha de todo el historial y
// visitaban la tabla fila por fila; ahora leen solo este índice.
var HistoryActionsIndex = Step{
	Name: "índice del historial para el resumen por agente",
	SQL: `DO $$
BEGIN
  PERFORM pg_advisory_xact_lock(hashtextextended('tipificador:schema', 0));
  PERFORM set_config('lock_timeout', '5s', true);
  CREATE INDEX IF NOT EXISTS gestion_historial_acciones_idx
    ON gestion_historial (created_at, agent_id) INCLUDE (accion, solicitud_id)
    WHERE accion IN ('CIERRE', 'SEGUIMIENTO', 'TOMA_MANUAL', 'TOMA_AUTOMATICA', 'RETOMA');
END
$$`,
	Done: `SELECT to_regclass('gestion_historial_acciones_idx') IS NOT NULL`,
}

// ReportCreatedIndex cambia el índice por fecha de registro de las
// solicitudes por uno que lleva dentro las columnas que usan los informes del
// periodo (alcance, primera toma, quién registró y estado). Informes recorre
// seis veces las solicitudes registradas en el rango; con el índice simple
// cada una era una visita a la tabla. El índice anterior
// (solicitudes_created_at_idx) se retira en el mismo paso, una vez creado el
// nuevo, para no mantener los dos en cada registro.
var ReportCreatedIndex = Step{
	Name: "índice de informes por fecha de registro",
	SQL: `DO $$
BEGIN
  PERFORM pg_advisory_xact_lock(hashtextextended('tipificador:schema', 0));
  PERFORM set_config('lock_timeout', '5s', true);
  CREATE INDEX IF NOT EXISTS solicitudes_registro_informes_idx
    ON solicitudes_cancelacion (created_at)
    INCLUDE (tienda_id, regional_id, operacion_id, producto_id, entidad_call_id, motivo_escalamiento_id,
             primera_toma_at, created_by_user_id, estado_gestion);
  DROP INDEX IF EXISTS solicitudes_created_at_idx;
END
$$`,
	Done: `SELECT to_regclass('solicitudes_registro_informes_idx') IS NOT NULL
	          AND to_regclass('solicitudes_created_at_idx') IS NULL`,
}

// ReportManagedIndex hace lo mismo con la fecha de cierre: las gestionadas en
// el rango (totales, tiempos, por hora, por resultado, por motivo, por agente
// y por tienda) salen de un índice que ya trae lo que esas consultas leen. El
// anterior (solicitudes_managed_at_idx) se retira en el mismo paso.
var ReportManagedIndex = Step{
	Name: "índice de informes por fecha de cierre",
	SQL: `DO $$
BEGIN
  PERFORM pg_advisory_xact_lock(hashtextextended('tipificador:schema', 0));
  PERFORM set_config('lock_timeout', '5s', true);
  CREATE INDEX IF NOT EXISTS solicitudes_cierre_informes_idx
    ON solicitudes_cancelacion (managed_at)
    INCLUDE (tienda_id, regional_id, operacion_id, producto_id, entidad_call_id, motivo_escalamiento_id,
             assigned_at, created_at, assigned_agent_id, resultado_id, motivo_id)
    WHERE managed_at IS NOT NULL;
  DROP INDEX IF EXISTS solicitudes_managed_at_idx;
END
$$`,
	Done: `SELECT to_regclass('solicitudes_cierre_informes_idx') IS NOT NULL
	          AND to_regclass('solicitudes_managed_at_idx') IS NULL`,
}

// VacuumTuning hace que la limpieza automática de la base pase más seguido
// por las dos tablas que más se escriben. Los índices de arriba se leen sin
// visitar la tabla solo en las páginas que la limpieza ya marcó como visibles
// para todos; con el ajuste de fábrica (20 % de la tabla) una tabla de
// millones de filas pasaba días sin marcarse y cada consulta volvía a la
// tabla. Con 2 % se marca cada pocos miles de registros. No bloquea lecturas
// ni escrituras y no cambia ningún dato.
var VacuumTuning = Step{
	Name: "limpieza automática de solicitudes e historial",
	SQL: `DO $$
BEGIN
  PERFORM pg_advisory_xact_lock(hashtextextended('tipificador:schema', 0));
  PERFORM set_config('lock_timeout', '5s', true);
  ALTER TABLE solicitudes_cancelacion SET (
    autovacuum_vacuum_scale_factor = 0.02,
    autovacuum_vacuum_insert_scale_factor = 0.02,
    autovacuum_analyze_scale_factor = 0.02);
  ALTER TABLE gestion_historial SET (
    autovacuum_vacuum_scale_factor = 0.02,
    autovacuum_vacuum_insert_scale_factor = 0.02,
    autovacuum_analyze_scale_factor = 0.02);
END
$$`,
	Done: `SELECT count(*) = 2 FROM pg_class
	        WHERE oid IN (to_regclass('solicitudes_cancelacion'), to_regclass('gestion_historial'))
	          AND reloptions @> ARRAY['autovacuum_vacuum_scale_factor=0.02',
	                                  'autovacuum_vacuum_insert_scale_factor=0.02',
	                                  'autovacuum_analyze_scale_factor=0.02']`,
}

// Performance son los pasos de rendimiento, en el orden en que se aplican. Los
// usan la cola y la búsqueda, que son los servicios que leen esas tablas.
// Ninguno es indispensable para arrancar: si alguno queda pendiente, el
// servicio atiende igual y lo reintenta en segundo plano.
func Performance() []Step {
	return []Step{QueueIndexes, HistoryActionsIndex, ReportCreatedIndex, ReportManagedIndex, VacuumTuning}
}
