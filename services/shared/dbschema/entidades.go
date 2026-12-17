package dbschema

// Entities son los pasos del motivo de escalamiento y de las entidades de
// Call Center. Los aplican, después de Common, todos los servicios: unos
// escriben o leen las columnas nuevas de la solicitud y otros administran los
// catálogos nuevos. Van en orden: el segundo usa el tipo de catálogo que
// habilita el primero.
func Entities() []Step {
	return []Step{EscalationReason, CallEntities}
}

// EscalationReason agrega el motivo de escalamiento que la tienda registra en
// el formulario:
//
//   - El catálogo MOTIVO_ESCALAMIENTO, con sus valores iniciales. El de código
//     OTRO_MOTIVO es el que exige escribir cuál. De paso el catálogo acepta el
//     tipo ENTIDAD, que usa el paso CallEntities.
//   - solicitudes_cancelacion gana el motivo y el texto de «otro motivo»
//     (hasta 200 caracteres, solo junto a un motivo). Las solicitudes
//     anteriores no lo tienen: por eso la columna admite NULL y quien lo exige
//     es el servicio al crear.
//   - Un índice por motivo y fecha, del que salen la distribución por motivo y
//     su filtro en Informes.
//
// Se revierte con database/revertir_motivo_autogestion_entidades.sql.
var EscalationReason = Step{
	Name: "motivo de escalamiento",
	SQL: `DO $$
BEGIN
  PERFORM pg_advisory_xact_lock(hashtextextended('tipificador:schema', 0));
  PERFORM set_config('lock_timeout', '5s', true);
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conname = 'catalog_items_type_chk'
       AND conrelid = 'catalog_items'::regclass
       AND pg_get_constraintdef(oid) LIKE '%MOTIVO_ESCALAMIENTO%') THEN
    ALTER TABLE catalog_items DROP CONSTRAINT IF EXISTS catalog_items_type_chk;
    ALTER TABLE catalog_items ADD CONSTRAINT catalog_items_type_chk CHECK (catalog_type IN (
      'REGIONAL', 'TIENDA', 'OPERACION', 'PRODUCTO', 'TIPO_DOCUMENTO',
      'RESULTADO_GESTION', 'MOTIVO_CANCELACION', 'MOTIVO_ESCALAMIENTO', 'ENTIDAD'));
  END IF;
  INSERT INTO catalog_items (catalog_type, code, label, sort_order) VALUES
    ('MOTIVO_ESCALAMIENTO', 'CORTE_ANTES_DE_OPCION',   'La llamada se corta antes de elegir una opción', 10),
    ('MOTIVO_ESCALAMIENTO', 'OPCION_NO_RECONOCIDA',    'El sistema no reconoce la opción marcada', 20),
    ('MOTIVO_ESCALAMIENTO', 'CORTE_AL_PASAR_A_ASESOR', 'La llamada se corta al pasar con el asesor', 30),
    ('MOTIVO_ESCALAMIENTO', 'CORTE_DESPUES_DE_ASESOR', 'La llamada se corta después de hablar con el asesor', 40),
    ('MOTIVO_ESCALAMIENTO', 'ASESOR_NO_ESCUCHA',       'El asesor no escucha al cliente', 50),
    ('MOTIVO_ESCALAMIENTO', 'CORTE_DURANTE_ASESOR',    'La llamada se corta durante la conversación con el asesor', 60),
    ('MOTIVO_ESCALAMIENTO', 'OTRO_MOTIVO',             'Otro motivo', 70)
  ON CONFLICT (catalog_type, code) DO NOTHING;
  ALTER TABLE solicitudes_cancelacion
    ADD COLUMN IF NOT EXISTS motivo_escalamiento_id   BIGINT REFERENCES catalog_items (id),
    ADD COLUMN IF NOT EXISTS motivo_escalamiento_otro TEXT;
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conname = 'solicitudes_motivo_escalamiento_otro_chk'
       AND conrelid = 'solicitudes_cancelacion'::regclass) THEN
    ALTER TABLE solicitudes_cancelacion ADD CONSTRAINT solicitudes_motivo_escalamiento_otro_chk CHECK (
      motivo_escalamiento_otro IS NULL
      OR (motivo_escalamiento_id IS NOT NULL
          AND motivo_escalamiento_otro = btrim(motivo_escalamiento_otro)
          AND length(motivo_escalamiento_otro) BETWEEN 1 AND 200));
  END IF;
  CREATE INDEX IF NOT EXISTS solicitudes_motivo_escalamiento_idx
    ON solicitudes_cancelacion (motivo_escalamiento_id, created_at)
    WHERE motivo_escalamiento_id IS NOT NULL;
END
$$`,
	Done: `SELECT to_regclass('solicitudes_motivo_escalamiento_idx') IS NOT NULL
	          AND EXISTS (
	                SELECT 1 FROM pg_constraint
	                 WHERE conname = 'solicitudes_motivo_escalamiento_otro_chk'
	                   AND conrelid = 'solicitudes_cancelacion'::regclass)
	          AND EXISTS (
	                SELECT 1 FROM pg_constraint
	                 WHERE conname = 'catalog_items_type_chk'
	                   AND conrelid = 'catalog_items'::regclass
	                   AND pg_get_constraintdef(oid) LIKE '%MOTIVO_ESCALAMIENTO%')`,
}

// CallEntities agrega las entidades de Call Center: la empresa a la que
// pertenece cada Asesor Call y Supervisor Call (ABAI, Emtelco, Tigo). No
// reemplaza a la operación (Tigo, Coltel), que sigue decidiendo qué
// solicitudes le caen a cada usuario: la cola es compartida entre entidades.
//
//   - El catálogo ENTIDAD, con sus tres valores. alcance_general marca a la
//     entidad que ve a todas las demás (Tigo); las otras son aliados y solo
//     ven lo suyo. Las entidades nuevas nacen como aliados.
//   - users.entidad_call_id: la entidad del usuario de Call Center.
//   - solicitudes_cancelacion.entidad_call_id: la entidad del asesor que tiene
//     o cerró la gestión. Una solicitud sin tomar no tiene entidad: está en la
//     cola compartida. La mantiene un disparador a partir del asesor asignado,
//     así ningún camino (ni una versión anterior del servicio durante un
//     despliegue) puede dejarla desalineada.
//   - Los índices de los filtros por entidad en usuarios, informes y búsqueda.
//   - Una sola vez (queda anotado en schema_marks): los usuarios de Call Center
//     que ya existían pasan a ABAI para no cortar la operación (el
//     Administrador mueve a Emtelco a quien corresponda), las gestiones que ya
//     tenían asesor toman la entidad de ese asesor y el Supervisor Call recibe
//     el módulo Usuarios, con el que administra a los asesores de su entidad.
//
// Se revierte con database/revertir_motivo_autogestion_entidades.sql.
var CallEntities = Step{
	Name: "entidades de Call Center",
	SQL: `DO $$
BEGIN
  PERFORM pg_advisory_xact_lock(hashtextextended('tipificador:schema', 0));
  PERFORM set_config('lock_timeout', '5s', true);
  ALTER TABLE catalog_items ADD COLUMN IF NOT EXISTS alcance_general BOOLEAN NOT NULL DEFAULT FALSE;
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conname = 'catalog_items_alcance_general_chk'
       AND conrelid = 'catalog_items'::regclass) THEN
    ALTER TABLE catalog_items ADD CONSTRAINT catalog_items_alcance_general_chk CHECK (
      NOT alcance_general OR catalog_type = 'ENTIDAD');
  END IF;
  INSERT INTO catalog_items (catalog_type, code, label, sort_order, alcance_general) VALUES
    ('ENTIDAD', 'ABAI',    'ABAI',    10, FALSE),
    ('ENTIDAD', 'EMTELCO', 'Emtelco', 20, FALSE),
    ('ENTIDAD', 'TIGO',    'Tigo',    30, TRUE)
  ON CONFLICT (catalog_type, code) DO NOTHING;
  ALTER TABLE users ADD COLUMN IF NOT EXISTS entidad_call_id BIGINT REFERENCES catalog_items (id);
  CREATE INDEX IF NOT EXISTS users_entidad_call_idx
    ON users (entidad_call_id) WHERE entidad_call_id IS NOT NULL;
  ALTER TABLE solicitudes_cancelacion
    ADD COLUMN IF NOT EXISTS entidad_call_id BIGINT REFERENCES catalog_items (id);
  CREATE INDEX IF NOT EXISTS solicitudes_entidad_call_idx
    ON solicitudes_cancelacion (entidad_call_id, created_at)
    WHERE entidad_call_id IS NOT NULL;
  CREATE OR REPLACE FUNCTION set_solicitud_entidad_call() RETURNS trigger
  LANGUAGE plpgsql
  AS $f$
  BEGIN
    IF NEW.assigned_agent_id IS NULL THEN
      NEW.entidad_call_id := NULL;
    ELSE
      NEW.entidad_call_id := (SELECT u.entidad_call_id FROM users u WHERE u.id = NEW.assigned_agent_id);
    END IF;
    RETURN NEW;
  END;
  $f$;
  DROP TRIGGER IF EXISTS solicitudes_set_entidad_call ON solicitudes_cancelacion;
  CREATE TRIGGER solicitudes_set_entidad_call
    BEFORE INSERT OR UPDATE OF assigned_agent_id ON solicitudes_cancelacion
    FOR EACH ROW EXECUTE FUNCTION set_solicitud_entidad_call();
  CREATE TABLE IF NOT EXISTS schema_marks (
    name       TEXT        NOT NULL,
    applied_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT schema_marks_pkey PRIMARY KEY (name)
  );
  ALTER TABLE schema_marks ENABLE ROW LEVEL SECURITY;
  IF NOT EXISTS (SELECT 1 FROM schema_marks WHERE name = 'entidades_call') THEN
    UPDATE users
       SET entidad_call_id = (SELECT id FROM catalog_items WHERE catalog_type = 'ENTIDAD' AND code = 'ABAI')
     WHERE role IN ('SUPERVISOR_CALL', 'ASESOR_CALL') AND entidad_call_id IS NULL;
    UPDATE solicitudes_cancelacion s
       SET entidad_call_id = u.entidad_call_id
      FROM users u
     WHERE u.id = s.assigned_agent_id AND u.entidad_call_id IS NOT NULL
       AND s.entidad_call_id IS NULL;
    IF to_regclass('role_permissions') IS NOT NULL THEN
      INSERT INTO role_permissions (role, module, allowed) VALUES ('SUPERVISOR_CALL', 'USUARIOS', TRUE)
      ON CONFLICT (role, module) DO UPDATE SET allowed = TRUE, updated_at = now();
    END IF;
    INSERT INTO schema_marks (name) VALUES ('entidades_call');
  END IF;
END
$$`,
	Done: `SELECT to_regclass('users_entidad_call_idx') IS NOT NULL
	          AND to_regclass('solicitudes_entidad_call_idx') IS NOT NULL
	          AND EXISTS (
	                SELECT 1 FROM pg_trigger
	                 WHERE tgname = 'solicitudes_set_entidad_call'
	                   AND tgrelid = 'solicitudes_cancelacion'::regclass)
	          AND EXISTS (
	                SELECT 1 FROM pg_constraint
	                 WHERE conname = 'catalog_items_alcance_general_chk'
	                   AND conrelid = 'catalog_items'::regclass)`,
}

// PasswordReset prepara la autogestión de contraseña desde el ingreso:
//
//   - password_resets guarda cada enlace enviado. Del token solo queda su
//     huella (SHA-256): quien lea la base no puede usar un enlace. Un enlace
//     sirve una vez (used_at), vence (expires_at) y se anula al pedir otro
//     (revoked_at): por usuario hay, como máximo, uno vigente.
//   - password_reset_audit es la auditoría: cada solicitud (exista o no la
//     cédula), cada enlace enviado, cada intento con un enlace inválido y
//     cada cambio de contraseña. La cédula va como huella, no en claro. De
//     aquí sale también el límite de solicitudes por cédula y por IP, que así
//     vale para todas las copias del servicio.
//
// Solo la usa gateway-auth-service. Se revierte con
// database/revertir_motivo_autogestion_entidades.sql.
var PasswordReset = Step{
	Name: "autogestión de contraseña",
	SQL: `DO $$
BEGIN
  PERFORM pg_advisory_xact_lock(hashtextextended('tipificador:schema', 0));
  PERFORM set_config('lock_timeout', '5s', true);
  CREATE TABLE IF NOT EXISTS password_resets (
    id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id     BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    token_hash  TEXT        NOT NULL,
    intentos    INTEGER     NOT NULL DEFAULT 0,
    ip          TEXT,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at  TIMESTAMPTZ NOT NULL,
    used_at     TIMESTAMPTZ,
    revoked_at  TIMESTAMPTZ,
    CONSTRAINT password_resets_token_chk CHECK (token_hash ~ '^[0-9a-f]{64}$'),
    CONSTRAINT password_resets_vence_chk CHECK (expires_at > created_at),
    CONSTRAINT password_resets_ip_chk CHECK (ip IS NULL OR length(ip) <= 64)
  );
  CREATE UNIQUE INDEX IF NOT EXISTS password_resets_token_key
    ON password_resets (token_hash);
  CREATE UNIQUE INDEX IF NOT EXISTS password_resets_vigente_key
    ON password_resets (user_id) WHERE used_at IS NULL AND revoked_at IS NULL;
  CREATE INDEX IF NOT EXISTS password_resets_created_idx
    ON password_resets (created_at);
  ALTER TABLE password_resets ENABLE ROW LEVEL SECURITY;
  CREATE TABLE IF NOT EXISTS password_reset_audit (
    id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id     BIGINT      REFERENCES users (id) ON DELETE SET NULL,
    cedula_hash TEXT,
    accion      TEXT        NOT NULL,
    detalle     TEXT,
    ip          TEXT,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT password_reset_audit_accion_chk CHECK (accion IN (
      'SOLICITUD', 'SOLICITUD_LIMITE', 'ENLACE_ENVIADO', 'ENVIO_FALLIDO', 'SIN_CORREO',
      'SIN_USUARIO', 'USUARIO_INACTIVO', 'ENLACE_INVALIDO', 'VERIFICACION_FALLIDA',
      'CONTRASENA_CAMBIADA', 'CUENTA_DESBLOQUEADA')),
    CONSTRAINT password_reset_audit_cedula_chk CHECK (
      cedula_hash IS NULL OR cedula_hash ~ '^[0-9a-f]{32}$'),
    CONSTRAINT password_reset_audit_detalle_chk CHECK (detalle IS NULL OR length(detalle) <= 300),
    CONSTRAINT password_reset_audit_ip_chk CHECK (ip IS NULL OR length(ip) <= 64)
  );
  CREATE INDEX IF NOT EXISTS password_reset_audit_cedula_idx
    ON password_reset_audit (cedula_hash, created_at) WHERE accion = 'SOLICITUD';
  CREATE INDEX IF NOT EXISTS password_reset_audit_ip_idx
    ON password_reset_audit (ip, created_at) WHERE accion = 'SOLICITUD';
  CREATE INDEX IF NOT EXISTS password_reset_audit_user_idx
    ON password_reset_audit (user_id, created_at DESC) WHERE user_id IS NOT NULL;
  CREATE INDEX IF NOT EXISTS password_reset_audit_created_idx
    ON password_reset_audit (created_at);
  ALTER TABLE password_reset_audit ENABLE ROW LEVEL SECURITY;
END
$$`,
	Done: `SELECT to_regclass('password_resets_token_key') IS NOT NULL
	          AND to_regclass('password_resets_vigente_key') IS NOT NULL
	          AND to_regclass('password_resets_created_idx') IS NOT NULL
	          AND to_regclass('password_reset_audit_cedula_idx') IS NOT NULL
	          AND to_regclass('password_reset_audit_ip_idx') IS NOT NULL
	          AND to_regclass('password_reset_audit_user_idx') IS NOT NULL
	          AND to_regclass('password_reset_audit_created_idx') IS NOT NULL`,
}
