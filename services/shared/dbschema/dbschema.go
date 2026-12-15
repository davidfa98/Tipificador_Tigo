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
	"fmt"
	"log/slog"
	"slices"
	"strings"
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

// RoleLider cambia el valor del rol Coordinador por LIDER en la base, con sus
// usuarios, sus permisos y el historial de esos permisos, en una sola
// transacción: o queda todo con el nombre nuevo o no cambia nada. Los usuarios
// conservan su id, su contraseña, sus sesiones y todo lo que han registrado;
// los permisos, los valores que tenían (incluidos los que el Administrador
// haya cambiado). Va antes de "permisos por rol" porque ese paso ya siembra la
// matriz con LIDER.
var RoleLider = Step{
	Name: "rol Líder",
	SQL: `DO $$
BEGIN
  PERFORM pg_advisory_xact_lock(hashtextextended('tipificador:schema', 0));
  PERFORM set_config('lock_timeout', '5s', true);
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conname = 'users_role_chk' AND conrelid = to_regclass('users')
       AND pg_get_constraintdef(oid) LIKE '%LIDER%') THEN
    ALTER TABLE users DROP CONSTRAINT IF EXISTS users_role_chk;
    UPDATE users SET role = 'LIDER' WHERE role = 'COORDINADOR';
    ALTER TABLE users ADD CONSTRAINT users_role_chk CHECK (role IN (
      'ADMINISTRADOR', 'LIDER', 'SUPERVISOR_CALL', 'SUPERVISOR_TIENDA',
      'ASESOR_CALL', 'ASESOR_TIENDA'));
  END IF;
  IF to_regclass('role_permissions') IS NOT NULL AND NOT EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conname = 'role_permissions_role_chk' AND conrelid = to_regclass('role_permissions')
       AND pg_get_constraintdef(oid) LIKE '%LIDER%') THEN
    ALTER TABLE role_permissions DROP CONSTRAINT IF EXISTS role_permissions_role_chk;
    UPDATE role_permissions SET role = 'LIDER' WHERE role = 'COORDINADOR';
    ALTER TABLE role_permissions ADD CONSTRAINT role_permissions_role_chk CHECK (role IN (
      'LIDER', 'SUPERVISOR_CALL', 'SUPERVISOR_TIENDA', 'ASESOR_CALL', 'ASESOR_TIENDA'));
  END IF;
  IF to_regclass('permission_audit') IS NOT NULL THEN
    UPDATE permission_audit SET role = 'LIDER' WHERE role = 'COORDINADOR';
  END IF;
END
$$`,
	Done: `SELECT EXISTS (
		SELECT 1 FROM pg_constraint
		 WHERE conname = 'users_role_chk' AND conrelid = to_regclass('users')
		   AND pg_get_constraintdef(oid) LIKE '%LIDER%')
	   AND (to_regclass('role_permissions') IS NULL OR EXISTS (
		SELECT 1 FROM pg_constraint
		 WHERE conname = 'role_permissions_role_chk' AND conrelid = to_regclass('role_permissions')
		   AND pg_get_constraintdef(oid) LIKE '%LIDER%'))`,
}

// RolePermissions crea la matriz de permisos por rol (qué módulos usa cada
// rol) y el historial de sus cambios, con la matriz inicial. El Administrador
// no tiene filas: siempre conserva acceso total y la base ni siquiera admite
// restringirlo. Tampoco las tiene el Back de Accesos, cuyos módulos son fijos.
//
// Las filas de Usuarios de los dos supervisores se siembran en TRUE, como en
// las versiones anteriores, pero ya no deciden nada: el control de accesos
// está centralizado y esa casilla es fija en el código (auth.Locked).
var RolePermissions = Step{
	Name: "permisos por rol",
	SQL: `DO $$
BEGIN
  PERFORM pg_advisory_xact_lock(hashtextextended('tipificador:schema', 0));
  PERFORM set_config('lock_timeout', '5s', true);
  CREATE TABLE IF NOT EXISTS role_permissions (
    role               TEXT        NOT NULL,
    module             TEXT        NOT NULL,
    allowed            BOOLEAN     NOT NULL,
    updated_by_user_id BIGINT      REFERENCES users (id),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT role_permissions_pkey PRIMARY KEY (role, module),
    CONSTRAINT role_permissions_role_chk CHECK (role IN (
      'LIDER', 'SUPERVISOR_CALL', 'SUPERVISOR_TIENDA', 'ASESOR_CALL', 'ASESOR_TIENDA')),
    CONSTRAINT role_permissions_module_chk CHECK (module IN (
      'FORMULARIO', 'GESTION', 'BUSQUEDA', 'INFORMES', 'USUARIOS', 'CATALOGOS'))
  );
  CREATE TABLE IF NOT EXISTS permission_audit (
    id                 BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    changed_by_user_id BIGINT      NOT NULL REFERENCES users (id),
    role               TEXT        NOT NULL,
    module             TEXT        NOT NULL,
    allowed_before     BOOLEAN     NOT NULL,
    allowed_after      BOOLEAN     NOT NULL,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now()
  );
  CREATE INDEX IF NOT EXISTS permission_audit_created_idx
    ON permission_audit (created_at DESC, id DESC);
  ALTER TABLE role_permissions ENABLE ROW LEVEL SECURITY;
  ALTER TABLE permission_audit ENABLE ROW LEVEL SECURITY;
  INSERT INTO role_permissions (role, module, allowed) VALUES
    ('LIDER',             'FORMULARIO', FALSE), ('LIDER',             'GESTION',   FALSE),
    ('LIDER',             'BUSQUEDA',   TRUE),  ('LIDER',             'INFORMES',  TRUE),
    ('LIDER',             'USUARIOS',   TRUE),  ('LIDER',             'CATALOGOS', TRUE),
    ('SUPERVISOR_CALL',   'FORMULARIO', FALSE), ('SUPERVISOR_CALL',   'GESTION',   FALSE),
    ('SUPERVISOR_CALL',   'BUSQUEDA',   TRUE),  ('SUPERVISOR_CALL',   'INFORMES',  TRUE),
    ('SUPERVISOR_CALL',   'USUARIOS',   TRUE),  ('SUPERVISOR_CALL',   'CATALOGOS', FALSE),
    ('SUPERVISOR_TIENDA', 'FORMULARIO', FALSE), ('SUPERVISOR_TIENDA', 'GESTION',   FALSE),
    ('SUPERVISOR_TIENDA', 'BUSQUEDA',   TRUE),  ('SUPERVISOR_TIENDA', 'INFORMES',  TRUE),
    ('SUPERVISOR_TIENDA', 'USUARIOS',   TRUE),  ('SUPERVISOR_TIENDA', 'CATALOGOS', FALSE),
    ('ASESOR_CALL',       'FORMULARIO', FALSE), ('ASESOR_CALL',       'GESTION',   TRUE),
    ('ASESOR_CALL',       'BUSQUEDA',   TRUE),  ('ASESOR_CALL',       'INFORMES',  FALSE),
    ('ASESOR_CALL',       'USUARIOS',   FALSE), ('ASESOR_CALL',       'CATALOGOS', FALSE),
    ('ASESOR_TIENDA',     'FORMULARIO', TRUE),  ('ASESOR_TIENDA',     'GESTION',   FALSE),
    ('ASESOR_TIENDA',     'BUSQUEDA',   TRUE),  ('ASESOR_TIENDA',     'INFORMES',  FALSE),
    ('ASESOR_TIENDA',     'USUARIOS',   FALSE), ('ASESOR_TIENDA',     'CATALOGOS', FALSE)
  ON CONFLICT (role, module) DO NOTHING;
END
$$`,
	Done: `SELECT to_regclass('role_permissions') IS NOT NULL
	          AND to_regclass('permission_audit') IS NOT NULL
	          AND to_regclass('permission_audit_created_idx') IS NOT NULL`,
}

// UserEntity agrega la entidad del usuario: la operación (Tigo, Coltel...)
// cuyas solicitudes atiende en Gestión. Vacía significa Mixto: atiende todas.
// Los usuarios que ya existían quedan en Mixto, para no cortar la operación.
var UserEntity = Step{
	Name: "entidad por usuario",
	SQL: `DO $$
BEGIN
  PERFORM pg_advisory_xact_lock(hashtextextended('tipificador:schema', 0));
  PERFORM set_config('lock_timeout', '5s', true);
  ALTER TABLE users ADD COLUMN IF NOT EXISTS entidad_id BIGINT REFERENCES catalog_items (id);
  CREATE INDEX IF NOT EXISTS users_entidad_idx ON users (entidad_id) WHERE entidad_id IS NOT NULL;
END
$$`,
	Done: `SELECT to_regclass('users_entidad_idx') IS NOT NULL AND EXISTS (
		SELECT 1 FROM pg_attribute
		 WHERE attrelid = 'users'::regclass AND attname = 'entidad_id' AND NOT attisdropped)`,
}

// EncryptedData prepara la solicitud para guardar cifrados el documento y los
// teléfonos del cliente. Las columnas de siempre pasan a guardar el dato
// cifrado (enc:v1:...) y cada una gana una columna hermana con su huella, que
// es por la que se busca y se detectan los duplicados. No cifra nada por sí
// mismo: las filas que ya existían las cifra leads-queue-service, que es quien
// tiene la llave. El índice de la cola por entidad también va aquí.
var EncryptedData = Step{
	Name: "datos del cliente cifrados",
	SQL: `DO $$
BEGIN
  PERFORM pg_advisory_xact_lock(hashtextextended('tipificador:schema', 0));
  PERFORM set_config('lock_timeout', '5s', true);
  ALTER TABLE solicitudes_cancelacion
    ADD COLUMN IF NOT EXISTS numero_documento_hash  TEXT,
    ADD COLUMN IF NOT EXISTS numero_contacto_1_hash TEXT,
    ADD COLUMN IF NOT EXISTS numero_contacto_2_hash TEXT,
    ADD COLUMN IF NOT EXISTS numero_qr_hash         TEXT;
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conname = 'solicitudes_qr_chk'
       AND conrelid = 'solicitudes_cancelacion'::regclass
       AND pg_get_constraintdef(oid) LIKE '%enc:v1:%') THEN
    ALTER TABLE solicitudes_cancelacion
      DROP CONSTRAINT IF EXISTS solicitudes_documento_chk,
      DROP CONSTRAINT IF EXISTS solicitudes_contacto_1_chk,
      DROP CONSTRAINT IF EXISTS solicitudes_contacto_2_chk,
      DROP CONSTRAINT IF EXISTS solicitudes_qr_chk;
    ALTER TABLE solicitudes_cancelacion
      ADD CONSTRAINT solicitudes_documento_chk CHECK (
        numero_documento ~ '^[A-Z0-9]{4,20}$' OR numero_documento ~ '^enc:v1:[A-Za-z0-9_-]{24,}$'),
      ADD CONSTRAINT solicitudes_contacto_1_chk CHECK (
        numero_contacto_1 ~ '^[0-9]{10}$' OR numero_contacto_1 ~ '^enc:v1:[A-Za-z0-9_-]{24,}$'),
      ADD CONSTRAINT solicitudes_contacto_2_chk CHECK (
        numero_contacto_2 IS NULL OR numero_contacto_2 ~ '^[0-9]{10}$'
        OR numero_contacto_2 ~ '^enc:v1:[A-Za-z0-9_-]{24,}$'),
      ADD CONSTRAINT solicitudes_qr_chk CHECK (
        numero_qr ~ '^[0-9]{10}$' OR numero_qr ~ '^enc:v1:[A-Za-z0-9_-]{24,}$');
  END IF;
  CREATE INDEX IF NOT EXISTS solicitudes_documento_hash_idx
    ON solicitudes_cancelacion (numero_documento_hash);
  CREATE INDEX IF NOT EXISTS solicitudes_contacto_1_hash_idx
    ON solicitudes_cancelacion (numero_contacto_1_hash);
  CREATE INDEX IF NOT EXISTS solicitudes_contacto_2_hash_idx
    ON solicitudes_cancelacion (numero_contacto_2_hash) WHERE numero_contacto_2_hash IS NOT NULL;
  CREATE INDEX IF NOT EXISTS solicitudes_qr_hash_idx
    ON solicitudes_cancelacion (numero_qr_hash);
  CREATE UNIQUE INDEX IF NOT EXISTS solicitudes_cliente_abierta_hash_key
    ON solicitudes_cancelacion (tipo_documento_id, numero_documento_hash)
    WHERE estado_gestion <> 'GESTIONADO';
  CREATE INDEX IF NOT EXISTS solicitudes_sin_cifrar_idx
    ON solicitudes_cancelacion (numero_documento) WHERE numero_documento_hash IS NULL;
  CREATE INDEX IF NOT EXISTS solicitudes_cola_entidad_idx
    ON solicitudes_cancelacion (estado_gestion, operacion_id, created_at ASC, id ASC);
  DROP INDEX IF EXISTS solicitudes_documento_idx;
  DROP INDEX IF EXISTS solicitudes_contacto_1_idx;
  DROP INDEX IF EXISTS solicitudes_contacto_2_idx;
  DROP INDEX IF EXISTS solicitudes_qr_idx;
END
$$`,
	Done: `SELECT to_regclass('solicitudes_cliente_abierta_hash_key') IS NOT NULL
	          AND to_regclass('solicitudes_sin_cifrar_idx') IS NOT NULL
	          AND to_regclass('solicitudes_cola_entidad_idx') IS NOT NULL
	          AND to_regclass('solicitudes_contacto_1_hash_idx') IS NOT NULL
	          AND to_regclass('solicitudes_contacto_2_hash_idx') IS NOT NULL
	          AND to_regclass('solicitudes_qr_hash_idx') IS NOT NULL
	          AND to_regclass('solicitudes_documento_hash_idx') IS NOT NULL
	          AND to_regclass('solicitudes_documento_idx') IS NULL
	          AND to_regclass('solicitudes_contacto_1_idx') IS NULL
	          AND to_regclass('solicitudes_contacto_2_idx') IS NULL
	          AND to_regclass('solicitudes_qr_idx') IS NULL
	          AND EXISTS (
	                SELECT 1 FROM pg_constraint
	                 WHERE conname = 'solicitudes_qr_chk'
	                   AND conrelid = 'solicitudes_cancelacion'::regclass
	                   AND pg_get_constraintdef(oid) LIKE '%enc:v1:%')`,
}

// SupervisorTiendaUsers le devuelve el módulo Usuarios al Supervisor Tienda en
// una base que venía de la versión anterior, donde la matriz inicial se lo
// había quitado: ahora crea y administra a los asesores de tienda de su
// regional. Se aplica una sola vez (queda anotado en schema_marks, la tabla de
// los ajustes de datos que no se repiten) y solo si el Administrador nunca
// cambió esa casilla: si después la desmarca, o si ya la había decidido él, su
// decisión se respeta.
var SupervisorTiendaUsers = Step{
	Name: "usuarios para el supervisor tienda",
	SQL: `DO $$
BEGIN
  PERFORM pg_advisory_xact_lock(hashtextextended('tipificador:schema', 0));
  PERFORM set_config('lock_timeout', '5s', true);
  CREATE TABLE IF NOT EXISTS schema_marks (
    name       TEXT        NOT NULL,
    applied_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT schema_marks_pkey PRIMARY KEY (name)
  );
  ALTER TABLE schema_marks ENABLE ROW LEVEL SECURITY;
  IF NOT EXISTS (SELECT 1 FROM schema_marks WHERE name = 'supervisor_tienda_usuarios') THEN
    UPDATE role_permissions SET allowed = TRUE, updated_at = now()
     WHERE role = 'SUPERVISOR_TIENDA' AND module = 'USUARIOS'
       AND NOT allowed AND updated_by_user_id IS NULL;
    INSERT INTO schema_marks (name) VALUES ('supervisor_tienda_usuarios');
  END IF;
END
$$`,
	// La tabla nace con su marca en la misma transacción: si existe, el paso
	// ya se aplicó. (La marca no se puede consultar aquí directamente, porque
	// la consulta fallaría mientras la tabla no exista.)
	Done: `SELECT to_regclass('schema_marks') IS NOT NULL`,
}

// ScopeIndexes completa los índices que sostienen los filtros por alcance.
//
// Por entidad no hace falta ninguno nuevo: la cola, la toma y lo abierto de
// una entidad ya salen de solicitudes_cola_entidad_idx (estado, operación,
// antigüedad), y la cola sin límite de entidad de solicitudes_cola_fifo_idx.
// La cola FIFO no cambia.
//
// Por regional se agrega uno, el equivalente para quien está limitado a una
// regional: (regional_id, estado_gestion, created_at) solo de las solicitudes
// abiertas. De él salen lo pendiente, en gestión y por retomar de una regional
// y su pendiente más antigua. Es parcial para que se mantenga pequeño y no le
// pese a la cola: una solicitud cerrada sale de él.
//
// Los filtros por rango de fechas (lo creado o lo gestionado en el periodo,
// dentro de una entidad o de una regional) se resuelven con los índices por
// fecha que ya existían. Se probaron índices compuestos (operacion_id,
// created_at) y (regional_id, created_at) con un volumen realista y la base no
// los elegía: habrían sido solo costo de escritura sobre la tabla de la cola.
// La prueba TestLaColaYLosFiltrosPorAlcanceUsanIndices lo comprueba.
var ScopeIndexes = Step{
	Name: "índice de solicitudes abiertas por regional",
	SQL: `DO $$
BEGIN
  PERFORM pg_advisory_xact_lock(hashtextextended('tipificador:schema', 0));
  PERFORM set_config('lock_timeout', '5s', true);
  CREATE INDEX IF NOT EXISTS solicitudes_abiertas_regional_idx
    ON solicitudes_cancelacion (regional_id, estado_gestion, created_at)
    WHERE estado_gestion <> 'GESTIONADO';
END
$$`,
	Done: `SELECT to_regclass('solicitudes_abiertas_regional_idx') IS NOT NULL`,
}

// DropUnusedNameIndex retira solicitudes_nombre_idx (nombre_cliente
// text_pattern_ops). Solo servía para buscar por el comienzo exacto del nombre
// y la búsqueda es por cualquier parte del nombre, que resuelve el índice de
// trigramas. Medido con 200 000 solicitudes: 13 MB que nunca se usaron y una
// escritura de más en cada registro, toma y cierre.
//
// Ninguna versión lo consulta, así que se retira sin esperar al despliegue.
var DropUnusedNameIndex = Step{
	Name: "retiro del índice de nombre sin uso",
	SQL: `DO $$
BEGIN
  PERFORM pg_advisory_xact_lock(hashtextextended('tipificador:schema', 0));
  PERFORM set_config('lock_timeout', '5s', true);
  DROP INDEX IF EXISTS solicitudes_nombre_idx;
END
$$`,
	Done: `SELECT to_regclass('solicitudes_nombre_idx') IS NULL`,
}

// TwoStepVerification crea lo que necesita la verificación en dos pasos con
// una app autenticadora (TOTP):
//
//   - En users: el secreto TOTP cifrado (enc:v1:..., con DATA_ENCRYPTION_KEY),
//     cuándo se enroló, el último paso de 30 segundos usado (para que un
//     código no sirva dos veces) y los códigos errados seguidos.
//   - mfa_role_settings: si cada rol la exige. Al inicio, obligatoria para el
//     Administrador y el Líder. La del Administrador no se puede apagar, ni
//     siquiera desde SQL.
//   - mfa_exclusions: usuarios a quienes no se les pide aunque su rol la exija.
//   - mfa_backup_codes: códigos de respaldo de un solo uso, guardados como
//     huella (HMAC), nunca en claro.
//   - mfa_audit: quién hizo qué y cuándo.
//
// Solo la usa gateway-auth-service.
var TwoStepVerification = Step{
	Name: "verificación en dos pasos",
	SQL: `DO $$
BEGIN
  PERFORM pg_advisory_xact_lock(hashtextextended('tipificador:schema', 0));
  PERFORM set_config('lock_timeout', '5s', true);
  ALTER TABLE users
    ADD COLUMN IF NOT EXISTS mfa_secret          TEXT,
    ADD COLUMN IF NOT EXISTS mfa_enrolled_at     TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS mfa_last_step       BIGINT,
    ADD COLUMN IF NOT EXISTS mfa_failed_attempts INTEGER NOT NULL DEFAULT 0;
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conname = 'users_mfa_secret_chk' AND conrelid = to_regclass('users')) THEN
    ALTER TABLE users ADD CONSTRAINT users_mfa_secret_chk CHECK (
      mfa_secret IS NULL OR mfa_secret ~ '^enc:v1:[A-Za-z0-9_-]{24,}$');
  END IF;
  CREATE TABLE IF NOT EXISTS mfa_role_settings (
    role               TEXT        NOT NULL,
    required           BOOLEAN     NOT NULL,
    updated_by_user_id BIGINT      REFERENCES users (id),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT mfa_role_settings_pkey PRIMARY KEY (role),
    CONSTRAINT mfa_role_settings_role_chk CHECK (role IN (
      'ADMINISTRADOR', 'LIDER', 'SUPERVISOR_CALL', 'SUPERVISOR_TIENDA',
      'ASESOR_CALL', 'ASESOR_TIENDA')),
    CONSTRAINT mfa_role_settings_admin_chk CHECK (role <> 'ADMINISTRADOR' OR required)
  );
  CREATE TABLE IF NOT EXISTS mfa_exclusions (
    user_id          BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    added_by_user_id BIGINT      NOT NULL REFERENCES users (id),
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT mfa_exclusions_pkey PRIMARY KEY (user_id)
  );
  CREATE TABLE IF NOT EXISTS mfa_backup_codes (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id    BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    code_hash  TEXT        NOT NULL,
    used_at    TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT mfa_backup_codes_user_hash_key UNIQUE (user_id, code_hash)
  );
  CREATE TABLE IF NOT EXISTS mfa_audit (
    id             BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    actor_user_id  BIGINT      NOT NULL REFERENCES users (id),
    target_user_id BIGINT      REFERENCES users (id),
    role           TEXT,
    accion         TEXT        NOT NULL,
    detalle        TEXT,
    ip             TEXT,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT mfa_audit_accion_chk CHECK (accion IN (
      'ROL_ACTIVADO', 'ROL_DESACTIVADO', 'EXCLUSION_AGREGADA', 'EXCLUSION_QUITADA',
      'REINICIO', 'ENROLAMIENTO', 'CODIGO_RESPALDO'))
  );
  CREATE INDEX IF NOT EXISTS mfa_audit_created_idx
    ON mfa_audit (created_at DESC, id DESC);
  CREATE INDEX IF NOT EXISTS mfa_audit_target_idx
    ON mfa_audit (target_user_id, created_at DESC) WHERE target_user_id IS NOT NULL;
  ALTER TABLE mfa_role_settings ENABLE ROW LEVEL SECURITY;
  ALTER TABLE mfa_exclusions    ENABLE ROW LEVEL SECURITY;
  ALTER TABLE mfa_backup_codes  ENABLE ROW LEVEL SECURITY;
  ALTER TABLE mfa_audit         ENABLE ROW LEVEL SECURITY;
  INSERT INTO mfa_role_settings (role, required) VALUES
    ('ADMINISTRADOR', TRUE), ('LIDER', TRUE), ('SUPERVISOR_CALL', FALSE),
    ('SUPERVISOR_TIENDA', FALSE), ('ASESOR_CALL', FALSE), ('ASESOR_TIENDA', FALSE)
  ON CONFLICT (role) DO NOTHING;
END
$$`,
	Done: `SELECT to_regclass('mfa_role_settings') IS NOT NULL
	          AND to_regclass('mfa_exclusions') IS NOT NULL
	          AND to_regclass('mfa_backup_codes') IS NOT NULL
	          AND to_regclass('mfa_audit_target_idx') IS NOT NULL
	          AND EXISTS (
	                SELECT 1 FROM pg_constraint
	                 WHERE conname = 'users_mfa_secret_chk' AND conrelid = to_regclass('users'))`,
}

// RoleBack admite en la base el rol Back de Accesos (BACK), dedicado a crear y
// administrar usuarios: lo agrega a los roles válidos de un usuario y a los
// de la verificación en dos pasos, donde nace exigida para él, porque quien
// entrega los accesos de los demás debe entrar con el segundo paso.
//
// No toca role_permissions: los módulos del Back de Accesos son fijos (solo
// Usuarios) y, como los del Administrador, no se guardan en la matriz. Tampoco
// cambia las casillas de Usuarios de los supervisores, que desde esta versión
// son fijas en el código (auth.Locked): lo guardado se conserva tal cual, por
// si hay que volver a la versión anterior.
//
// Solo lo usa gateway-auth-service, y va después de "verificación en dos
// pasos", que crea la tabla mfa_role_settings.
var RoleBack = Step{
	Name: "rol Back de Accesos",
	SQL: `DO $$
BEGIN
  PERFORM pg_advisory_xact_lock(hashtextextended('tipificador:schema', 0));
  PERFORM set_config('lock_timeout', '5s', true);
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conname = 'users_role_chk' AND conrelid = to_regclass('users')
       AND pg_get_constraintdef(oid) LIKE '%BACK%') THEN
    ALTER TABLE users DROP CONSTRAINT IF EXISTS users_role_chk;
    ALTER TABLE users ADD CONSTRAINT users_role_chk CHECK (role IN (
      'ADMINISTRADOR', 'LIDER', 'BACK', 'SUPERVISOR_CALL', 'SUPERVISOR_TIENDA',
      'ASESOR_CALL', 'ASESOR_TIENDA'));
  END IF;
  IF to_regclass('mfa_role_settings') IS NOT NULL THEN
    IF NOT EXISTS (
      SELECT 1 FROM pg_constraint
       WHERE conname = 'mfa_role_settings_role_chk' AND conrelid = to_regclass('mfa_role_settings')
         AND pg_get_constraintdef(oid) LIKE '%BACK%') THEN
      ALTER TABLE mfa_role_settings DROP CONSTRAINT IF EXISTS mfa_role_settings_role_chk;
      ALTER TABLE mfa_role_settings ADD CONSTRAINT mfa_role_settings_role_chk CHECK (role IN (
        'ADMINISTRADOR', 'LIDER', 'BACK', 'SUPERVISOR_CALL', 'SUPERVISOR_TIENDA',
        'ASESOR_CALL', 'ASESOR_TIENDA'));
    END IF;
    INSERT INTO mfa_role_settings (role, required) VALUES ('BACK', TRUE)
    ON CONFLICT (role) DO NOTHING;
  END IF;
END
$$`,
	Done: `SELECT EXISTS (
		SELECT 1 FROM pg_constraint
		 WHERE conname = 'users_role_chk' AND conrelid = to_regclass('users')
		   AND pg_get_constraintdef(oid) LIKE '%BACK%')
	   AND (to_regclass('mfa_role_settings') IS NULL OR EXISTS (
		SELECT 1 FROM pg_constraint
		 WHERE conname = 'mfa_role_settings_role_chk' AND conrelid = to_regclass('mfa_role_settings')
		   AND pg_get_constraintdef(oid) LIKE '%BACK%'))`,
}

// Common son los ajustes que necesitan todos los servicios: los permisos por
// rol se validan en cada uno, y la entidad, el cifrado y los índices por
// alcance los usan los que leen o escriben solicitudes. Cada servicio los
// aplica al arrancar; el candado común evita que se pisen.
//
// El cambio de nombre del rol Líder va primero: los permisos ya se siembran con
// el nombre nuevo.
func Common() []Step {
	return []Step{RoleLider, RolePermissions, UserEntity, EncryptedData, SupervisorTiendaUsers, ScopeIndexes,
		DropUnusedNameIndex}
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

// Prepare aplica los pasos al arrancar un servicio y deja reintentando en
// segundo plano los que queden pendientes. Si queda pendiente alguno de los
// indispensables devuelve un error: el servicio no puede atender sin ellos y es
// mejor que no arranque (en un despliegue la versión anterior sigue
// atendiendo) a que arranque fallando en cada petición.
func Prepare(ctx context.Context, pool *pgxpool.Pool, steps []Step, required []string, started time.Time, retryEvery time.Duration) error {
	pending := Apply(ctx, pool, steps, time.Since(started))
	var missing []string
	for _, st := range pending {
		if slices.Contains(required, st.Name) {
			missing = append(missing, st.Name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("la base de datos no está lista para esta versión (falta: %s): revisa el error anterior "+
			"(¿se ejecutó database/schema.sql? ¿el usuario de DATABASE_URL es el dueño de las tablas?)",
			strings.Join(missing, ", "))
	}
	go Maintain(ctx, pool, pending, started, retryEvery)
	return nil
}
