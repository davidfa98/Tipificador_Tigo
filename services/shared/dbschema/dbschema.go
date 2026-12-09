// Package dbschema lleva una base creada con una versión anterior al esquema
// que espera esta versión, sin pasos manuales al desplegar.
//
// Cada ajuste es un paso idempotente: un bloque DO que no hace nada si la base
// ya está al día y una consulta que confirma si quedó aplicado. Los bloques
// compartidos son, letra por letra, los mismos de la sección 5 de
// database/schema.sql (una prueba lo verifica), de modo que una base nueva y
// una actualizada terminan iguales.
//
// Los servicios aplican sus pasos al arrancar y reintentan en segundo plano
// los que queden pendientes. Un paso puede quedar pendiente porque los datos
// todavía no lo permiten (por ejemplo, clientes con varias solicitudes
// abiertas) o porque debe esperar a que el despliegue haya terminado.
package dbschema

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Step es un ajuste idempotente del esquema.
type Step struct {
	Name string
	// SQL es una sola sentencia (un bloque DO) que se puede ejecutar varias veces.
	SQL string
	// Done devuelve true cuando el ajuste ya está aplicado.
	Done string
	// After es el tiempo mínimo que el proceso debe llevar en ejecución antes de
	// aplicar el paso. Se usa para retirar lo que la versión anterior todavía
	// necesita: durante un despliegue las dos versiones conviven unos minutos y,
	// si el despliegue falla, la anterior sigue atendiendo.
	After time.Duration
	// Pending explica, para el registro, por qué el paso puede quedar pendiente.
	Pending string
}

// Todos los bloques toman el mismo candado para no pisarse entre servicios o
// instancias, y esperan como máximo 5 segundos por una tabla ocupada: si no
// la consiguen, fallan y se reintentan en lugar de frenar a la operación.

// HistorialActions agrega la acción DEVOLUCION (devolver una gestión a la
// cola) a las acciones permitidas del historial.
var HistorialActions = Step{
	Name: "acciones del historial",
	SQL: `DO $$
BEGIN
  PERFORM pg_advisory_xact_lock(hashtextextended('tipificador:schema', 0));
  PERFORM set_config('lock_timeout', '5s', true);
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conname = 'gestion_historial_accion_chk'
       AND conrelid = 'gestion_historial'::regclass
       AND pg_get_constraintdef(oid) LIKE '%DEVOLUCION%') THEN
    ALTER TABLE gestion_historial DROP CONSTRAINT IF EXISTS gestion_historial_accion_chk;
    ALTER TABLE gestion_historial ADD CONSTRAINT gestion_historial_accion_chk CHECK (accion IN (
      'CREACION', 'TOMA_MANUAL', 'TOMA_AUTOMATICA', 'RETOMA', 'ACTUALIZACION',
      'SEGUIMIENTO', 'CIERRE', 'REAPERTURA', 'LIBERACION_AUTOMATICA', 'DEVOLUCION'));
  END IF;
END
$$`,
	Done: `SELECT EXISTS (
		SELECT 1 FROM pg_constraint
		 WHERE conname = 'gestion_historial_accion_chk'
		   AND conrelid = 'gestion_historial'::regclass
		   AND pg_get_constraintdef(oid) LIKE '%DEVOLUCION%')`,
}

// HabeasOptional deja opcionales las dos columnas del tratamiento de datos
// personales, que esta versión ya no llena. No borra nada: la versión anterior
// puede seguir escribiéndolas mientras termina el despliegue. Es un paso de
// transición y por eso no está en database/schema.sql, que las elimina.
var HabeasOptional = Step{
	Name: "tratamiento de datos opcional",
	SQL: `DO $$
DECLARE
  col name;
BEGIN
  PERFORM pg_advisory_xact_lock(hashtextextended('tipificador:schema', 0));
  PERFORM set_config('lock_timeout', '5s', true);
  FOR col IN
    SELECT attname FROM pg_attribute
     WHERE attrelid = 'solicitudes_cancelacion'::regclass
       AND attname IN ('habeas_data_notice_id', 'habeas_data_accepted_at')
       AND NOT attisdropped AND attnotnull
  LOOP
    EXECUTE format('ALTER TABLE solicitudes_cancelacion ALTER COLUMN %I DROP NOT NULL', col);
  END LOOP;
END
$$`,
	Done: `SELECT NOT EXISTS (
		SELECT 1 FROM pg_attribute
		 WHERE attrelid = 'solicitudes_cancelacion'::regclass
		   AND attname IN ('habeas_data_notice_id', 'habeas_data_accepted_at')
		   AND NOT attisdropped AND attnotnull)`,
}

// DropHabeas elimina lo que quedaba del tratamiento de datos personales: las
// dos columnas de la solicitud y la tabla de avisos legales.
var DropHabeas = Step{
	Name: "retiro del tratamiento de datos",
	SQL: `DO $$
BEGIN
  PERFORM pg_advisory_xact_lock(hashtextextended('tipificador:schema', 0));
  PERFORM set_config('lock_timeout', '5s', true);
  IF EXISTS (
    SELECT 1 FROM pg_attribute
     WHERE attrelid = 'solicitudes_cancelacion'::regclass
       AND attname IN ('habeas_data_notice_id', 'habeas_data_accepted_at')
       AND NOT attisdropped) THEN
    ALTER TABLE solicitudes_cancelacion
      DROP COLUMN IF EXISTS habeas_data_notice_id,
      DROP COLUMN IF EXISTS habeas_data_accepted_at;
  END IF;
  IF to_regclass('legal_notices') IS NOT NULL THEN
    DROP TABLE legal_notices;
  END IF;
END
$$`,
	Done: `SELECT to_regclass('legal_notices') IS NULL AND NOT EXISTS (
		SELECT 1 FROM pg_attribute
		 WHERE attrelid = 'solicitudes_cancelacion'::regclass
		   AND attname IN ('habeas_data_notice_id', 'habeas_data_accepted_at')
		   AND NOT attisdropped)`,
}

// OneOpenPerClient crea el índice único que garantiza una sola solicitud
// abierta por cliente (tipo y número de documento) y retira la regla anterior,
// que también miraba el producto y la operación. Si ya hay clientes con varias
// solicitudes abiertas el índice no se puede crear: el paso queda pendiente y
// la aplicación bloquea igual los registros nuevos.
var OneOpenPerClient = Step{
	Name: "una solicitud abierta por cliente",
	SQL: `DO $$
BEGIN
  PERFORM pg_advisory_xact_lock(hashtextextended('tipificador:schema', 0));
  PERFORM set_config('lock_timeout', '5s', true);
  IF to_regclass('solicitudes_cliente_abierta_key') IS NULL THEN
    IF EXISTS (
      SELECT 1 FROM solicitudes_cancelacion
       WHERE estado_gestion <> 'GESTIONADO'
       GROUP BY tipo_documento_id, numero_documento
      HAVING count(*) > 1) THEN
      RAISE WARNING 'Hay clientes con más de una solicitud abierta: no se creó el índice solicitudes_cliente_abierta_key. Al cerrar o borrar las repetidas se crea solo.';
      RETURN;
    END IF;
    CREATE UNIQUE INDEX solicitudes_cliente_abierta_key
      ON solicitudes_cancelacion (tipo_documento_id, numero_documento)
      WHERE estado_gestion <> 'GESTIONADO';
  END IF;
  DROP INDEX IF EXISTS solicitudes_duplicada_abierta_key;
END
$$`,
	Done: `SELECT to_regclass('solicitudes_cliente_abierta_key') IS NOT NULL
	          AND to_regclass('solicitudes_duplicada_abierta_key') IS NULL`,
	Pending: "hay clientes con más de una solicitud abierta; los registros nuevos se bloquean igual desde la aplicación",
}

// CedulaUsernames deja en la base la regla de que el usuario de ingreso es la
// cédula (solo dígitos). Si todavía hay usuarios con letras la regla no se
// puede endurecer: el paso queda pendiente hasta que se corrijan o se borren.
var CedulaUsernames = Step{
	Name: "usuario de ingreso con cédula",
	SQL: `DO $$
BEGIN
  PERFORM pg_advisory_xact_lock(hashtextextended('tipificador:schema', 0));
  PERFORM set_config('lock_timeout', '5s', true);
  IF EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conname = 'users_username_chk' AND conrelid = 'users'::regclass
       AND pg_get_constraintdef(oid) LIKE '%[0-9]{5,12}%') THEN
    RETURN;
  END IF;
  IF EXISTS (SELECT 1 FROM users WHERE username !~ '^[0-9]{5,12}$') THEN
    RAISE WARNING 'Hay usuarios cuyo usuario de ingreso no es una cédula: no se endureció la regla users_username_chk. Al corregirlos o borrarlos se aplica sola.';
    RETURN;
  END IF;
  ALTER TABLE users DROP CONSTRAINT IF EXISTS users_username_chk;
  ALTER TABLE users ADD CONSTRAINT users_username_chk CHECK (username ~ '^[0-9]{5,12}$');
END
$$`,
	Done: `SELECT EXISTS (
		SELECT 1 FROM pg_constraint
		 WHERE conname = 'users_username_chk' AND conrelid = 'users'::regclass
		   AND pg_get_constraintdef(oid) LIKE '%[0-9]{5,12}%')`,
	Pending: "hay usuarios cuyo usuario de ingreso no es una cédula; no pueden iniciar sesión hasta que se corrijan desde Usuarios",
}

// Al arrancar, un paso que falla se intenta hasta startupAttempts veces con
// una pausa entre intentos. Lo habitual es que falle por una tabla ocupada,
// que se libera en segundos.
const startupAttempts = 3

var startupPause = time.Second

// Apply ejecuta los pasos que aún no están aplicados y devuelve los que quedan
// pendientes. uptime es el tiempo que lleva el proceso en ejecución. Está
// pensado para el arranque del servicio: un paso que falla se reintenta un par
// de veces antes de dejarlo pendiente.
func Apply(ctx context.Context, pool *pgxpool.Pool, steps []Step, uptime time.Duration) []Step {
	return apply(ctx, pool, steps, uptime, true)
}

func apply(ctx context.Context, pool *pgxpool.Pool, steps []Step, uptime time.Duration, startup bool) []Step {
	var pending []Step
	for _, st := range steps {
		done, err := run(ctx, pool, st, uptime)
		for attempt := 1; startup && err != nil && attempt < startupAttempts && ctx.Err() == nil; attempt++ {
			time.Sleep(startupPause)
			done, err = run(ctx, pool, st, uptime)
		}
		switch {
		case err != nil:
			// Los errores se registran siempre: indican un problema real (permisos,
			// tabla ocupada, base sin crear) y no un paso que simplemente espera.
			slog.Error("no se pudo actualizar el esquema; se reintentará", "paso", st.Name, "err", err)
			pending = append(pending, st)
		case !done:
			if startup {
				reason := st.Pending
				if uptime < st.After {
					reason = "espera a que termine el despliegue"
				}
				slog.Warn("actualización del esquema pendiente; se reintentará", "paso", st.Name, "motivo", reason)
			}
			pending = append(pending, st)
		}
	}
	return pending
}

// run aplica un paso si hace falta y ya le corresponde, e indica si quedó aplicado.
func run(ctx context.Context, pool *pgxpool.Pool, st Step, uptime time.Duration) (bool, error) {
	done, err := isDone(ctx, pool, st)
	if err != nil || done || uptime < st.After {
		return done, err
	}
	if _, err := pool.Exec(ctx, st.SQL); err != nil {
		return false, err
	}
	if done, err = isDone(ctx, pool, st); done {
		slog.Info("esquema actualizado", "paso", st.Name)
	}
	return done, err
}

func isDone(ctx context.Context, pool *pgxpool.Pool, st Step) (bool, error) {
	var done bool
	err := pool.QueryRow(ctx, st.Done).Scan(&done)
	return done, err
}

// Maintain reintenta cada interval los pasos pendientes hasta aplicarlos todos
// o hasta que se cancele el contexto. started es el momento en que arrancó el
// proceso. Está pensado para ejecutarse en una goroutine.
func Maintain(ctx context.Context, pool *pgxpool.Pool, pending []Step, started time.Time, interval time.Duration) {
	if len(pending) == 0 {
		return
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		pending = apply(runCtx, pool, pending, time.Since(started), false)
		cancel()
		if len(pending) == 0 {
			return
		}
	}
}
