package dbschema

// FirstTake guarda en cada solicitud el momento de su primera toma
// (primera_toma_at): la primera vez que un asesor la tomó de la cola, a mano o
// con la toma automática. De ahí salen la espera hasta la toma y el nivel de
// servicio de Informes.
//
// Antes ese dato se buscaba en el historial, solicitud por solicitud, cada vez
// que se calculaba un informe: con 33 000 solicitudes en el rango eran más de
// 130 000 búsquedas y cerca de un segundo por informe. Con la columna el
// informe lee solo las solicitudes del rango.
//
//   - Un disparador sobre gestion_historial la mantiene: al registrarse una
//     toma (TOMA_MANUAL o TOMA_AUTOMATICA) anota su fecha en la solicitud si
//     todavía no tiene una o si esa es anterior. Vale lo mismo que el mínimo
//     del historial, que es lo que se leía antes, y no cambia aunque la
//     solicitud se devuelva a la cola y se vuelva a tomar. Como vive en la
//     base, aplica igual a la versión anterior de los servicios mientras
//     termina un despliegue y a los datos que se carguen con SQL.
//   - Una sola vez (queda anotado en schema_marks) se llena la columna de las
//     solicitudes que ya existían, con la primera toma de su historial. Ese
//     llenado no es un cambio de la solicitud: mientras dura se apaga el
//     disparador de updated_at, para que la fecha de última modificación de
//     las solicitudes viejas no pase a ser la del despliegue. El apagado va en
//     la misma transacción, con la tabla bloqueada por el ALTER TABLE de
//     arriba: nadie más escribe sin el disparador y, si algo falla, se deshace.
//
// Se revierte con database/revertir_primera_toma.sql.
var FirstTake = Step{
	Name: "primera toma de la solicitud",
	SQL: `DO $$
DECLARE
  con_updated_at BOOLEAN;
BEGIN
  PERFORM pg_advisory_xact_lock(hashtextextended('tipificador:schema', 0));
  PERFORM set_config('lock_timeout', '5s', true);
  ALTER TABLE solicitudes_cancelacion ADD COLUMN IF NOT EXISTS primera_toma_at TIMESTAMPTZ;
  CREATE OR REPLACE FUNCTION set_solicitud_primera_toma() RETURNS trigger
  LANGUAGE plpgsql
  AS $f$
  BEGIN
    UPDATE solicitudes_cancelacion
       SET primera_toma_at = NEW.created_at
     WHERE id = NEW.solicitud_id
       AND (primera_toma_at IS NULL OR primera_toma_at > NEW.created_at);
    RETURN NULL;
  END;
  $f$;
  DROP TRIGGER IF EXISTS gestion_historial_primera_toma ON gestion_historial;
  CREATE TRIGGER gestion_historial_primera_toma
    AFTER INSERT ON gestion_historial
    FOR EACH ROW WHEN (NEW.accion IN ('TOMA_MANUAL', 'TOMA_AUTOMATICA'))
    EXECUTE FUNCTION set_solicitud_primera_toma();
  CREATE TABLE IF NOT EXISTS schema_marks (
    name       TEXT        NOT NULL,
    applied_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT schema_marks_pkey PRIMARY KEY (name)
  );
  ALTER TABLE schema_marks ENABLE ROW LEVEL SECURITY;
  IF NOT EXISTS (SELECT 1 FROM schema_marks WHERE name = 'primera_toma') THEN
    SELECT EXISTS (SELECT 1 FROM pg_trigger
                    WHERE tgname = 'solicitudes_set_updated_at'
                      AND tgrelid = to_regclass('solicitudes_cancelacion'))
      INTO con_updated_at;
    IF con_updated_at THEN
      ALTER TABLE solicitudes_cancelacion DISABLE TRIGGER solicitudes_set_updated_at;
    END IF;
    UPDATE solicitudes_cancelacion s
       SET primera_toma_at = t.toma
      FROM (SELECT h.solicitud_id, min(h.created_at) AS toma
              FROM gestion_historial h
             WHERE h.accion IN ('TOMA_MANUAL', 'TOMA_AUTOMATICA')
             GROUP BY h.solicitud_id) t
     WHERE t.solicitud_id = s.id AND s.primera_toma_at IS DISTINCT FROM t.toma;
    IF con_updated_at THEN
      ALTER TABLE solicitudes_cancelacion ENABLE TRIGGER solicitudes_set_updated_at;
    END IF;
    INSERT INTO schema_marks (name) VALUES ('primera_toma');
  END IF;
END
$$`,
	// La columna, el disparador y el llenado inicial se crean en la misma
	// transacción: si están los dos primeros, el paso se aplicó completo.
	Done: `SELECT EXISTS (
	                SELECT 1 FROM pg_attribute
	                 WHERE attrelid = to_regclass('solicitudes_cancelacion')
	                   AND attname = 'primera_toma_at' AND NOT attisdropped)
	          AND EXISTS (
	                SELECT 1 FROM pg_trigger
	                 WHERE tgname = 'gestion_historial_primera_toma'
	                   AND tgrelid = to_regclass('gestion_historial'))`,
}
