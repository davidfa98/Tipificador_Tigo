-- =============================================================================
-- Plataforma Operativa de Gestión de Cancelaciones — Esquema PostgreSQL
-- Compatible con PostgreSQL 15 o superior (probado con la versión 16).
-- El script es idempotente: se puede ejecutar varias veces sin dañar datos.
-- =============================================================================

CREATE EXTENSION IF NOT EXISTS pg_trgm;

-- Mantiene updated_at aunque el cambio se haga a mano desde SQL.
CREATE OR REPLACE FUNCTION set_updated_at() RETURNS trigger
LANGUAGE plpgsql
SET search_path = ''
AS $$
BEGIN
  NEW.updated_at := now();
  RETURN NEW;
END;
$$;

-- -----------------------------------------------------------------------------
-- 1. Catálogos dinámicos (tabla maestra tipada)
-- -----------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS catalog_items (
  id                 BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  catalog_type       TEXT        NOT NULL,
  code               TEXT        NOT NULL,
  label              TEXT        NOT NULL,
  -- TIENDA -> REGIONAL a la que pertenece.
  parent_id          BIGINT      REFERENCES catalog_items (id),
  -- TIPO_DOCUMENTO: expresión regular que debe cumplir el número de documento.
  validation_pattern TEXT,
  -- RESULTADO_GESTION: estado en que queda la solicitud al registrar el resultado.
  estado_resultante  TEXT,
  is_active          BOOLEAN     NOT NULL DEFAULT TRUE,
  sort_order         INTEGER     NOT NULL DEFAULT 0,
  created_by_user_id BIGINT,
  created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT catalog_items_type_chk CHECK (catalog_type IN (
    'REGIONAL', 'TIENDA', 'OPERACION', 'PRODUCTO', 'TIPO_DOCUMENTO',
    'RESULTADO_GESTION', 'MOTIVO_CANCELACION', 'MOTIVO_ESCALAMIENTO', 'ENTIDAD')),
  CONSTRAINT catalog_items_code_chk CHECK (code ~ '^[A-Z0-9_]{1,40}$'),
  CONSTRAINT catalog_items_label_chk CHECK (label = btrim(label) AND length(label) BETWEEN 1 AND 80),
  CONSTRAINT catalog_items_estado_chk CHECK (
    estado_resultante IS NULL OR estado_resultante IN ('GESTIONADO', 'RETOMAR')),
  CONSTRAINT catalog_items_type_code_key UNIQUE (catalog_type, code)
);

CREATE INDEX IF NOT EXISTS catalog_items_type_active_order_idx
  ON catalog_items (catalog_type, is_active, sort_order);
CREATE INDEX IF NOT EXISTS catalog_items_parent_idx
  ON catalog_items (parent_id) WHERE parent_id IS NOT NULL;

DROP TRIGGER IF EXISTS catalog_items_set_updated_at ON catalog_items;
CREATE TRIGGER catalog_items_set_updated_at BEFORE UPDATE ON catalog_items
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- -----------------------------------------------------------------------------
-- 2. Usuarios y sesiones
-- -----------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS users (
  id                   BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  -- Usuario de ingreso: la cédula del empleado, solo dígitos.
  username             TEXT        NOT NULL,
  password_hash        TEXT        NOT NULL,
  full_name            TEXT        NOT NULL,
  role                 TEXT        NOT NULL,
  -- Tienda asignada (obligatoria para ASESOR_TIENDA y SUPERVISOR_TIENDA).
  tienda_id            BIGINT      REFERENCES catalog_items (id),
  -- Entidad: la operación (Tigo, Coltel...) a la que queda limitado un usuario
  -- de Call Center en la cola, la búsqueda, los informes y los usuarios que
  -- administra. NULL es Mixto (todas), que está desactivado: sin entidad no
  -- alcanza nada hasta que le asignen una (ENTIDAD_MIXTO_ENABLED lo reactiva).
  entidad_id           BIGINT      REFERENCES catalog_items (id),
  is_active            BOOLEAN     NOT NULL DEFAULT TRUE,
  must_change_password BOOLEAN     NOT NULL DEFAULT TRUE,
  failed_attempts      INTEGER     NOT NULL DEFAULT 0,
  locked_until         TIMESTAMPTZ,
  password_changed_at  TIMESTAMPTZ,
  last_login_at        TIMESTAMPTZ,
  created_by_user_id   BIGINT      REFERENCES users (id),
  created_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT users_username_chk CHECK (username ~ '^[0-9]{5,12}$'),
  CONSTRAINT users_role_chk CHECK (role IN (
    'ADMINISTRADOR', 'LIDER', 'BACK', 'SUPERVISOR_CALL', 'SUPERVISOR_TIENDA',
    'ASESOR_CALL', 'ASESOR_TIENDA')),
  CONSTRAINT users_tienda_chk CHECK (
    role NOT IN ('ASESOR_TIENDA', 'SUPERVISOR_TIENDA') OR tienda_id IS NOT NULL)
);

CREATE UNIQUE INDEX IF NOT EXISTS users_username_key ON users (username);
CREATE INDEX IF NOT EXISTS users_role_idx ON users (role);
CREATE INDEX IF NOT EXISTS users_is_active_idx ON users (is_active);
CREATE INDEX IF NOT EXISTS users_tienda_idx ON users (tienda_id) WHERE tienda_id IS NOT NULL;

DROP TRIGGER IF EXISTS users_set_updated_at ON users;
CREATE TRIGGER users_set_updated_at BEFORE UPDATE ON users
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- Sesiones: permiten expiración por inactividad, tope absoluto y revocación.
CREATE TABLE IF NOT EXISTS user_sessions (
  id                 UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id            BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  refresh_token_hash TEXT        NOT NULL,
  ip                 TEXT,
  user_agent         TEXT,
  created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
  last_seen_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
  expires_at         TIMESTAMPTZ NOT NULL,
  revoked_at         TIMESTAMPTZ
);

CREATE UNIQUE INDEX IF NOT EXISTS user_sessions_token_key ON user_sessions (refresh_token_hash);
CREATE INDEX IF NOT EXISTS user_sessions_user_idx ON user_sessions (user_id);
CREATE INDEX IF NOT EXISTS user_sessions_expires_idx ON user_sessions (expires_at);

-- -----------------------------------------------------------------------------
-- 3. Solicitudes de cancelación (leads)
-- -----------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS solicitudes_cancelacion (
  id                      BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  regional_id             BIGINT      NOT NULL REFERENCES catalog_items (id),
  tienda_id               BIGINT      NOT NULL REFERENCES catalog_items (id),
  operacion_id            BIGINT      NOT NULL REFERENCES catalog_items (id),
  producto_id             BIGINT      NOT NULL REFERENCES catalog_items (id),
  nombre_cliente          TEXT        NOT NULL,
  tipo_documento_id       BIGINT      NOT NULL REFERENCES catalog_items (id),
  -- Documento y teléfonos se guardan CIFRADOS por la aplicación (enc:v1:...).
  -- Cada uno tiene una columna hermana con su huella (HMAC), que es por la que
  -- se busca y se detectan duplicados sin descifrar. La base nunca recibe la
  -- llave. Una fila insertada a mano en claro la cifra leads-queue-service.
  numero_documento        TEXT        NOT NULL,
  numero_documento_hash   TEXT,
  numero_contacto_1       TEXT        NOT NULL,
  numero_contacto_1_hash  TEXT,
  numero_contacto_2       TEXT,
  numero_contacto_2_hash  TEXT,
  numero_qr               TEXT        NOT NULL,
  numero_qr_hash          TEXT,
  estado_gestion          TEXT        NOT NULL DEFAULT 'PENDIENTE',
  -- Estado desde el que se tomó; permite devolverla a su lugar si se abandona.
  prev_estado             TEXT,
  assigned_agent_id       BIGINT      REFERENCES users (id),
  assigned_at             TIMESTAMPTZ,
  last_activity_at        TIMESTAMPTZ,
  managed_at              TIMESTAMPTZ,
  resultado_id            BIGINT      REFERENCES catalog_items (id),
  motivo_id               BIGINT      REFERENCES catalog_items (id),
  observaciones_gestion   TEXT,
  created_by_user_id      BIGINT      NOT NULL REFERENCES users (id),
  created_at              TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at              TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT solicitudes_estado_chk CHECK (
    estado_gestion IN ('PENDIENTE', 'EN_GESTION', 'GESTIONADO', 'RETOMAR')),
  CONSTRAINT solicitudes_prev_estado_chk CHECK (
    prev_estado IS NULL OR prev_estado IN ('PENDIENTE', 'RETOMAR')),
  CONSTRAINT solicitudes_nombre_chk CHECK (
    nombre_cliente = btrim(nombre_cliente) AND length(nombre_cliente) BETWEEN 3 AND 120),
  CONSTRAINT solicitudes_documento_chk CHECK (
    numero_documento ~ '^[A-Z0-9]{4,20}$' OR numero_documento ~ '^enc:v1:[A-Za-z0-9_-]{24,}$'),
  CONSTRAINT solicitudes_contacto_1_chk CHECK (
    numero_contacto_1 ~ '^[0-9]{10}$' OR numero_contacto_1 ~ '^enc:v1:[A-Za-z0-9_-]{24,}$'),
  CONSTRAINT solicitudes_contacto_2_chk CHECK (
    numero_contacto_2 IS NULL OR numero_contacto_2 ~ '^[0-9]{10}$'
    OR numero_contacto_2 ~ '^enc:v1:[A-Za-z0-9_-]{24,}$'),
  CONSTRAINT solicitudes_qr_chk CHECK (
    numero_qr ~ '^[0-9]{10}$' OR numero_qr ~ '^enc:v1:[A-Za-z0-9_-]{24,}$'),
  CONSTRAINT solicitudes_en_gestion_chk CHECK (
    estado_gestion <> 'EN_GESTION' OR assigned_agent_id IS NOT NULL)
);

-- Cola FIFO: el lead pendiente más antiguo primero.
CREATE INDEX IF NOT EXISTS solicitudes_cola_fifo_idx
  ON solicitudes_cancelacion (estado_gestion, created_at ASC, id ASC);
CREATE INDEX IF NOT EXISTS solicitudes_cola_agente_idx
  ON solicitudes_cancelacion (estado_gestion, assigned_agent_id, created_at ASC);

-- Búsqueda rápida. El documento y los teléfonos están cifrados: se buscan por
-- su huella, con los índices solicitudes_*_hash_idx de la sección 5.7 (que
-- también crea el índice de la cola por entidad). El nombre se busca en claro,
-- por cualquier parte del nombre, con el índice de trigramas.
CREATE INDEX IF NOT EXISTS solicitudes_nombre_trgm_idx
  ON solicitudes_cancelacion USING gin (nombre_cliente gin_trgm_ops);

-- Reportes y supervisión.
CREATE INDEX IF NOT EXISTS solicitudes_agente_idx
  ON solicitudes_cancelacion (assigned_agent_id) WHERE assigned_agent_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS solicitudes_creador_idx
  ON solicitudes_cancelacion (created_by_user_id, created_at);
-- Los índices por fecha de registro y de cierre que usan los informes se
-- crean en la sección 9 (solicitudes_registro_informes_idx y
-- solicitudes_cierre_informes_idx), junto con los de la cola pendiente y la
-- gestión en curso.
CREATE INDEX IF NOT EXISTS solicitudes_tienda_created_idx
  ON solicitudes_cancelacion (tienda_id, created_at);

-- Un asesor solo puede tener una solicitud EN_GESTION a la vez.
CREATE UNIQUE INDEX IF NOT EXISTS solicitudes_una_en_gestion_key
  ON solicitudes_cancelacion (assigned_agent_id) WHERE estado_gestion = 'EN_GESTION';

-- Bloqueo de duplicados: un cliente solo puede tener una solicitud abierta a
-- la vez. Lo garantiza el índice único solicitudes_cliente_abierta_hash_key
-- (sección 5.7), sobre la huella del documento. El índice anterior,
-- solicitudes_cliente_abierta_key (sección 5.3), compara el dato tal como está
-- guardado y sigue cubriendo las filas que todavía no se han cifrado.

DROP TRIGGER IF EXISTS solicitudes_set_updated_at ON solicitudes_cancelacion;
CREATE TRIGGER solicitudes_set_updated_at BEFORE UPDATE ON solicitudes_cancelacion
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- -----------------------------------------------------------------------------
-- 4. Historial de gestión (auditoría)
-- -----------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS gestion_historial (
  id              BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  solicitud_id    BIGINT      NOT NULL REFERENCES solicitudes_cancelacion (id) ON DELETE CASCADE,
  -- NULL cuando la acción la ejecuta el sistema.
  agent_id        BIGINT      REFERENCES users (id),
  accion          TEXT        NOT NULL,
  estado_anterior TEXT,
  estado_nuevo    TEXT        NOT NULL,
  resultado_id    BIGINT      REFERENCES catalog_items (id),
  motivo_id       BIGINT      REFERENCES catalog_items (id),
  observacion     TEXT,
  created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT gestion_historial_accion_chk CHECK (accion IN (
    'CREACION', 'TOMA_MANUAL', 'TOMA_AUTOMATICA', 'RETOMA', 'ACTUALIZACION',
    'SEGUIMIENTO', 'CIERRE', 'REAPERTURA', 'LIBERACION_AUTOMATICA', 'DEVOLUCION'))
);

CREATE INDEX IF NOT EXISTS gestion_historial_solicitud_idx
  ON gestion_historial (solicitud_id, created_at DESC);
CREATE INDEX IF NOT EXISTS gestion_historial_agente_idx
  ON gestion_historial (agent_id, created_at DESC);
CREATE INDEX IF NOT EXISTS gestion_historial_created_at_idx
  ON gestion_historial (created_at);

-- -----------------------------------------------------------------------------
-- 5. Reglas que también actualizan una base creada con una versión anterior
-- En una base nueva solo crean el índice de duplicados; en una base anterior
-- la dejan igual a una nueva. Cada bloque se puede ejecutar varias veces.
--
-- Los microservicios aplican estos mismos bloques por su cuenta al arrancar
-- (services/shared/dbschema), así que al actualizar la plataforma normalmente
-- no hace falta correr este archivo a mano.
-- -----------------------------------------------------------------------------

-- 5.0 El rol Coordinador ahora se llama Líder: el valor COORDINADOR pasa a
-- LIDER en los usuarios, en sus permisos y en el historial de permisos, en una
-- sola transacción. Los usuarios conservan todo lo demás (contraseña, tienda,
-- entidad, sesiones e historial) y los permisos, los valores que tenían. Va
-- primero porque la sección 5.5 ya siembra los permisos con LIDER.
DO $$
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
$$;

-- 5.1 El historial acepta la acción DEVOLUCION (devolver una gestión a la cola).
DO $$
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
$$;

-- 5.2 Se retiró el tratamiento de datos personales: sobran las dos columnas de
-- la solicitud y la tabla de avisos legales de las bases anteriores.
DO $$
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
$$;

-- 5.3 Un cliente, una solicitud abierta: el mismo tipo y número de documento no
-- puede tener dos solicitudes en PENDIENTE, EN_GESTION o RETOMAR. Con todas en
-- GESTIONADO se puede registrar una nueva. Reemplaza la regla anterior, que
-- también miraba el producto y la operación.
DO $$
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
$$;

-- 5.4 El usuario de ingreso es la cédula, solo dígitos.
DO $$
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
$$;

-- 5.5 Permisos por rol: qué módulos usa cada rol, configurable por el
-- Administrador desde Usuarios > Roles y permisos, y el historial de cada
-- cambio (quién, cuándo y qué cambió). El Administrador no tiene filas: siempre
-- conserva acceso total. Matriz inicial: administran usuarios el Administrador,
-- el Líder y los dos supervisores, cada uno dentro de su alcance.
DO $$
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
$$;

-- 5.6 Entidad por usuario: la operación (Tigo, Coltel...) cuyas solicitudes
-- atiende en Gestión. NULL es Mixto. Los usuarios que ya existían quedaron en
-- Mixto; database/usuarios_en_mixto.sql los lista para reasignarlos.
DO $$
BEGIN
  PERFORM pg_advisory_xact_lock(hashtextextended('tipificador:schema', 0));
  PERFORM set_config('lock_timeout', '5s', true);
  ALTER TABLE users ADD COLUMN IF NOT EXISTS entidad_id BIGINT REFERENCES catalog_items (id);
  CREATE INDEX IF NOT EXISTS users_entidad_idx ON users (entidad_id) WHERE entidad_id IS NOT NULL;
END
$$;

-- 5.7 Documento y teléfonos cifrados: columnas de huella, reglas de formato que
-- aceptan el dato cifrado e índices de búsqueda por huella. También crea el
-- índice de la cola por entidad. Las filas que ya existían las cifra
-- leads-queue-service al arrancar, que es quien tiene la llave.
DO $$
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
$$;

-- 5.8 El Supervisor Tienda crea y administra a los asesores de tienda de su
-- regional: recupera el módulo Usuarios, que la matriz inicial de la versión
-- anterior le había quitado. Se aplica una sola vez (queda anotado en
-- schema_marks) y solo si el Administrador nunca cambió esa casilla.
DO $$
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
$$;

-- 5.9 Índices de los filtros por alcance. Por entidad ya existe
-- solicitudes_cola_entidad_idx (5.7), del que salen la cola, la toma y lo
-- abierto de una entidad; la cola FIFO no cambia. Por regional se agrega el
-- equivalente para quien está limitado a una regional: lo abierto de la
-- regional y su pendiente más antigua. Es parcial (solo solicitudes abiertas)
-- para que se mantenga pequeño. Los filtros por rango de fechas dentro de una
-- entidad o una regional usan los índices por fecha de la sección 3.
DO $$
BEGIN
  PERFORM pg_advisory_xact_lock(hashtextextended('tipificador:schema', 0));
  PERFORM set_config('lock_timeout', '5s', true);
  CREATE INDEX IF NOT EXISTS solicitudes_abiertas_regional_idx
    ON solicitudes_cancelacion (regional_id, estado_gestion, created_at)
    WHERE estado_gestion <> 'GESTIONADO';
END
$$;

-- 5.10 Se retiró la verificación en dos pasos (2FA). La aplicación ya no la
-- pide ni lee sus datos, y una base nueva no crea sus tablas ni sus columnas.
-- En una base que viene de una versión anterior no se borra nada: las columnas
-- mfa_* de users y las tablas mfa_role_settings, mfa_exclusions,
-- mfa_backup_codes y mfa_audit se conservan con todos sus datos, como archivo,
-- y solo se les deja una nota (COMMENT) que dice que están retiradas. Así se
-- puede volver a la versión anterior sin perder nada. Borrarlas es una
-- decisión aparte y manual: database/eliminar_datos_dos_pasos.sql.
DO $$
DECLARE
  nota TEXT := 'RETIRADA el ' || to_char(now(), 'YYYY-MM-DD')
            || ': la verificación en dos pasos ya no se usa. Se conserva como archivo; '
            || 'para eliminarla, database/eliminar_datos_dos_pasos.sql';
  obj  TEXT;
BEGIN
  PERFORM pg_advisory_xact_lock(hashtextextended('tipificador:schema', 0));
  PERFORM set_config('lock_timeout', '5s', true);
  FOREACH obj IN ARRAY ARRAY['mfa_role_settings', 'mfa_exclusions', 'mfa_backup_codes', 'mfa_audit'] LOOP
    IF to_regclass(obj) IS NOT NULL
       AND coalesce(obj_description(to_regclass(obj), 'pg_class'), '') NOT LIKE 'RETIRADA%' THEN
      EXECUTE format('COMMENT ON TABLE %I IS %L', obj, nota);
    END IF;
  END LOOP;
  FOR obj IN
    SELECT a.attname FROM pg_attribute a
     WHERE a.attrelid = to_regclass('users') AND NOT a.attisdropped
       AND a.attname IN ('mfa_secret', 'mfa_enrolled_at', 'mfa_last_step', 'mfa_failed_attempts')
       AND coalesce(col_description(a.attrelid, a.attnum), '') NOT LIKE 'RETIRADA%'
  LOOP
    EXECUTE format('COMMENT ON COLUMN users.%I IS %L', obj, nota);
  END LOOP;
END
$$;

-- 5.11 Se retira solicitudes_nombre_idx (nombre_cliente text_pattern_ops). Solo
-- servía para buscar por el comienzo exacto del nombre y la búsqueda es por
-- cualquier parte del nombre, que resuelve solicitudes_nombre_trgm_idx. Con el
-- volumen simulado (200 000 solicitudes) ocupaba 13 MB sin haberse usado nunca,
-- y cada registro, toma y cierre tenía que escribir en él.
DO $$
BEGIN
  PERFORM pg_advisory_xact_lock(hashtextextended('tipificador:schema', 0));
  PERFORM set_config('lock_timeout', '5s', true);
  DROP INDEX IF EXISTS solicitudes_nombre_idx;
END
$$;

-- 5.12 Rol Back de Accesos (BACK): un rol dedicado a crear y administrar
-- usuarios. El control de accesos queda centralizado en el Administrador, el
-- Líder y el Back de Accesos; los supervisores ya no administran usuarios. Se
-- agrega a los roles válidos de un usuario. No tiene filas en
-- role_permissions: sus módulos son fijos (solo Usuarios). Las casillas de
-- Usuarios de los supervisores se conservan como estaban, pero ya no deciden
-- nada: son fijas en la aplicación.
DO $$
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
END
$$;

-- -----------------------------------------------------------------------------
-- 6. Seguridad por filas (RLS)
-- Con RLS activo y sin políticas, un rol que no sea el dueño de las tablas no
-- puede leer ni escribir nada, aunque reciba permisos sobre ellas por error.
-- Los microservicios se conectan con el rol dueño de las tablas, que no queda
-- sujeto a RLS. En Supabase esto además cierra su API pública de datos.
-- -----------------------------------------------------------------------------
ALTER TABLE catalog_items           ENABLE ROW LEVEL SECURITY;
ALTER TABLE users                   ENABLE ROW LEVEL SECURITY;
ALTER TABLE user_sessions           ENABLE ROW LEVEL SECURITY;
ALTER TABLE solicitudes_cancelacion ENABLE ROW LEVEL SECURITY;
ALTER TABLE gestion_historial       ENABLE ROW LEVEL SECURITY;
-- role_permissions y permission_audit activan RLS en la sección 5.5,
-- y schema_marks en la 5.8.

-- -----------------------------------------------------------------------------
-- 7. Mesa de ayuda
-- Casos que escribe una persona, sin haber iniciado sesión, desde el botón
-- "Mesa de ayuda" de la pantalla de ingreso. Sus datos no están verificados:
-- quien atienda un caso debe confirmar la identidad de la persona antes de
-- tocar su cuenta. Solo puede haber un caso abierto por persona y motivo; si
-- insiste, se cuenta en reintentos. La tabla activa RLS aquí mismo.
--
-- gateway-auth-service aplica este mismo bloque al arrancar
-- (services/shared/dbschema/helpdesk.go).
-- -----------------------------------------------------------------------------
DO $$
BEGIN
  PERFORM pg_advisory_xact_lock(hashtextextended('tipificador:schema', 0));
  PERFORM set_config('lock_timeout', '5s', true);
  CREATE TABLE IF NOT EXISTS mesa_ayuda_casos (
    id                   BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    motivo               TEXT        NOT NULL,
    cedula               TEXT        NOT NULL,
    nombre               TEXT        NOT NULL,
    telefono_contacto    TEXT        NOT NULL,
    detalle              TEXT,
    estado               TEXT        NOT NULL DEFAULT 'ABIERTO',
    reintentos           INTEGER     NOT NULL DEFAULT 0,
    ultimo_intento_at    TIMESTAMPTZ,
    ip                   TEXT,
    user_agent           TEXT,
    atendido_por_user_id BIGINT      REFERENCES users (id) ON DELETE SET NULL,
    atendido_at          TIMESTAMPTZ,
    nota_atencion        TEXT,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT mesa_ayuda_casos_motivo_chk CHECK (motivo ~ '^[A-Z0-9_]{1,40}$'),
    CONSTRAINT mesa_ayuda_casos_cedula_chk CHECK (cedula ~ '^[0-9]{5,12}$'),
    CONSTRAINT mesa_ayuda_casos_nombre_chk CHECK (
      nombre = btrim(nombre) AND length(nombre) BETWEEN 3 AND 80),
    CONSTRAINT mesa_ayuda_casos_telefono_chk CHECK (telefono_contacto ~ '^[0-9]{10}$'),
    CONSTRAINT mesa_ayuda_casos_detalle_chk CHECK (
      detalle IS NULL OR length(detalle) BETWEEN 1 AND 500),
    CONSTRAINT mesa_ayuda_casos_estado_chk CHECK (estado IN (
      'ABIERTO', 'EN_PROCESO', 'RESUELTO', 'DESCARTADO')),
    CONSTRAINT mesa_ayuda_casos_nota_chk CHECK (
      nota_atencion IS NULL OR length(nota_atencion) <= 2000)
  );
  CREATE UNIQUE INDEX IF NOT EXISTS mesa_ayuda_casos_abierto_key
    ON mesa_ayuda_casos (cedula, motivo) WHERE estado IN ('ABIERTO', 'EN_PROCESO');
  CREATE INDEX IF NOT EXISTS mesa_ayuda_casos_cola_idx
    ON mesa_ayuda_casos (estado, created_at ASC, id ASC);
  CREATE INDEX IF NOT EXISTS mesa_ayuda_casos_created_idx
    ON mesa_ayuda_casos (created_at);
  ALTER TABLE mesa_ayuda_casos ENABLE ROW LEVEL SECURITY;
END
$$;

-- -----------------------------------------------------------------------------
-- 7.1 Avisos por correo de la mesa de ayuda
-- El correo del caso es el que tenía registrado el usuario de esa cédula al
-- llegar el caso (ver 7.2); se guarda cifrado con DATA_ENCRYPTION_KEY, junto
-- con su huella para contar los envíos a una misma dirección. El celular
-- también se guarda cifrado. mesa_ayuda_correos es la cola de avisos
-- (recibido y cierre) que gateway-auth-service envía en segundo plano. La
-- tabla activa RLS aquí mismo.
--
-- gateway-auth-service aplica este mismo bloque al arrancar
-- (services/shared/dbschema/helpdesk.go).
-- -----------------------------------------------------------------------------
DO $$
BEGIN
  PERFORM pg_advisory_xact_lock(hashtextextended('tipificador:schema', 0));
  PERFORM set_config('lock_timeout', '5s', true);
  ALTER TABLE mesa_ayuda_casos
    ADD COLUMN IF NOT EXISTS correo      TEXT,
    ADD COLUMN IF NOT EXISTS correo_hash TEXT;
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conname = 'mesa_ayuda_casos_telefono_chk'
       AND conrelid = 'mesa_ayuda_casos'::regclass
       AND pg_get_constraintdef(oid) LIKE '%enc:v1:%') THEN
    ALTER TABLE mesa_ayuda_casos DROP CONSTRAINT IF EXISTS mesa_ayuda_casos_telefono_chk;
    ALTER TABLE mesa_ayuda_casos ADD CONSTRAINT mesa_ayuda_casos_telefono_chk CHECK (
      telefono_contacto ~ '^[0-9]{10}$' OR telefono_contacto ~ '^enc:v1:[A-Za-z0-9_-]{24,}$');
  END IF;
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conname = 'mesa_ayuda_casos_correo_chk'
       AND conrelid = 'mesa_ayuda_casos'::regclass) THEN
    ALTER TABLE mesa_ayuda_casos ADD CONSTRAINT mesa_ayuda_casos_correo_chk CHECK (
      (correo IS NULL AND correo_hash IS NULL)
      OR (correo IS NOT NULL AND correo_hash IS NOT NULL
          AND correo ~ '^enc:v1:[A-Za-z0-9_-]{24,}$' AND correo_hash ~ '^[0-9a-f]{32}$'));
  END IF;
  CREATE INDEX IF NOT EXISTS mesa_ayuda_casos_correo_idx
    ON mesa_ayuda_casos (correo_hash, created_at) WHERE correo_hash IS NOT NULL;
  CREATE TABLE IF NOT EXISTS mesa_ayuda_correos (
    id                 BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    caso_id            BIGINT      NOT NULL REFERENCES mesa_ayuda_casos (id) ON DELETE CASCADE,
    tipo               TEXT        NOT NULL,
    estado             TEXT        NOT NULL DEFAULT 'PENDIENTE',
    intentos           INTEGER     NOT NULL DEFAULT 0,
    proximo_intento_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    proveedor_id       TEXT,
    error              TEXT,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    enviado_at         TIMESTAMPTZ,
    CONSTRAINT mesa_ayuda_correos_tipo_chk CHECK (tipo IN ('RECIBIDO', 'CERRADO')),
    CONSTRAINT mesa_ayuda_correos_estado_chk CHECK (estado IN (
      'PENDIENTE', 'ENVIADO', 'FALLIDO', 'OMITIDO')),
    CONSTRAINT mesa_ayuda_correos_enviado_chk CHECK ((estado = 'ENVIADO') = (enviado_at IS NOT NULL)),
    CONSTRAINT mesa_ayuda_correos_error_chk CHECK (error IS NULL OR length(error) <= 500),
    CONSTRAINT mesa_ayuda_correos_proveedor_chk CHECK (
      proveedor_id IS NULL OR length(proveedor_id) <= 200)
  );
  CREATE UNIQUE INDEX IF NOT EXISTS mesa_ayuda_correos_caso_tipo_key
    ON mesa_ayuda_correos (caso_id, tipo);
  CREATE INDEX IF NOT EXISTS mesa_ayuda_correos_pendientes_idx
    ON mesa_ayuda_correos (proximo_intento_at, id) WHERE estado = 'PENDIENTE';
  ALTER TABLE mesa_ayuda_correos ENABLE ROW LEVEL SECURITY;
END
$$;

-- -----------------------------------------------------------------------------
-- 7.2 Correo de los usuarios
-- Lo registra quien administra al usuario, cifrado con DATA_ENCRYPTION_KEY y
-- con su huella. La mesa de ayuda solo le avisa a este correo: nadie puede
-- pedir que los avisos de una cédula lleguen a otra dirección. Un correo
-- pertenece a un solo usuario.
--
-- gateway-auth-service aplica este mismo bloque al arrancar
-- (services/shared/dbschema/useremail.go).
-- -----------------------------------------------------------------------------
DO $$
BEGIN
  PERFORM pg_advisory_xact_lock(hashtextextended('tipificador:schema', 0));
  PERFORM set_config('lock_timeout', '5s', true);
  ALTER TABLE users
    ADD COLUMN IF NOT EXISTS email      TEXT,
    ADD COLUMN IF NOT EXISTS email_hash TEXT;
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conname = 'users_email_chk' AND conrelid = 'users'::regclass) THEN
    ALTER TABLE users ADD CONSTRAINT users_email_chk CHECK (
      (email IS NULL AND email_hash IS NULL)
      OR (email IS NOT NULL AND email_hash IS NOT NULL
          AND email ~ '^enc:v1:[A-Za-z0-9_-]{24,}$' AND email_hash ~ '^[0-9a-f]{32}$'));
  END IF;
  CREATE UNIQUE INDEX IF NOT EXISTS users_email_hash_key
    ON users (email_hash) WHERE email_hash IS NOT NULL;
END
$$;

-- -----------------------------------------------------------------------------
-- 8. Motivo de escalamiento, entidades de Call Center y autogestión de contraseña
-- -----------------------------------------------------------------------------
-- Los tres bloques son, letra por letra, los de services/shared/dbschema/entidades.go
-- (una prueba lo verifica). Se revierten con
-- database/revertir_motivo_autogestion_entidades.sql.

-- 8.1 Motivo de escalamiento: el catálogo MOTIVO_ESCALAMIENTO (y el tipo
-- ENTIDAD del bloque siguiente), el motivo y el texto de «otro motivo» en la
-- solicitud, y el índice de la distribución por motivo de Informes.
DO $$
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
$$;

-- 8.2 Entidades de Call Center (ABAI, Emtelco, Tigo): la empresa de cada
-- Asesor Call y Supervisor Call. La operación (Tigo, Coltel) sigue decidiendo
-- qué solicitudes le caen a cada usuario; la entidad decide qué gestiones,
-- agentes e informes ve. La solicitud toma la entidad del asesor asignado con
-- un disparador; sin asesor está en la cola compartida.
DO $$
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
$$;

-- 8.3 Autogestión de contraseña: enlaces de un solo uso (solo se guarda la
-- huella del token) y su auditoría, de la que sale el límite de solicitudes.
DO $$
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
$$;

-- 8.4 Primera toma de cada solicitud. De ella salen la espera hasta la toma y
-- el nivel de servicio de Informes, sin recorrer el historial en cada informe.
-- La mantiene un disparador sobre el historial: la fecha de la primera toma
-- manual o automática, que no cambia si la solicitud vuelve a la cola.
DO $$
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
$$;

-- -----------------------------------------------------------------------------
-- 9. Rendimiento con volumen
-- Índices y ajustes que salieron de medir la plataforma con 1.480 usuarios, un
-- millón de solicitudes y cinco millones de registros de historial
-- (docs/INFORME_SEGURIDAD_RENDIMIENTO.md). No cambian datos ni resultados.
-- leads-queue-service y search-reporting-service aplican estos mismos bloques
-- al arrancar (dbschema.Performance). Crear un índice impide escribir en esa
-- tabla mientras se construye: con poco volumen es instantáneo; con millones
-- de filas, unos segundos por cada uno de los tres grandes.
-- -----------------------------------------------------------------------------

-- 9.1 Lo que está abierto. solicitudes_pendientes_idx lleva solo las
-- PENDIENTE, por entidad y antigüedad, con las columnas del alcance dentro del
-- índice: contar la cola de una entidad ya no visita la tabla. Con 15.000
-- pendientes por entidad pasó de 22 a 30 ms a 4 ms. solicitudes_en_curso_idx
-- lleva solo las EN_GESTION y RETOMAR, por entidad y asesor: de ahí salen "en
-- gestión" y "por retomar" de cada asesor. Son parciales: una solicitud
-- cerrada sale de ellos, así que no crecen con la tabla.
DO $$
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
$$;

-- 9.2 Las acciones del historial que cuentan el resumen de Gestión y el
-- informe por agente (cierres, seguimientos y tomas), por fecha y asesor, con
-- la solicitud dentro del índice.
DO $$
BEGIN
  PERFORM pg_advisory_xact_lock(hashtextextended('tipificador:schema', 0));
  PERFORM set_config('lock_timeout', '5s', true);
  CREATE INDEX IF NOT EXISTS gestion_historial_acciones_idx
    ON gestion_historial (created_at, agent_id) INCLUDE (accion, solicitud_id)
    WHERE accion IN ('CIERRE', 'SEGUIMIENTO', 'TOMA_MANUAL', 'TOMA_AUTOMATICA', 'RETOMA');
END
$$;

-- 9.3 Informes por fecha de registro: el índice lleva dentro las columnas que
-- leen los informes del periodo. Reemplaza a solicitudes_created_at_idx, que
-- se retira aquí mismo para no mantener los dos en cada registro.
DO $$
BEGIN
  PERFORM pg_advisory_xact_lock(hashtextextended('tipificador:schema', 0));
  PERFORM set_config('lock_timeout', '5s', true);
  CREATE INDEX IF NOT EXISTS solicitudes_registro_informes_idx
    ON solicitudes_cancelacion (created_at)
    INCLUDE (tienda_id, regional_id, operacion_id, producto_id, entidad_call_id, motivo_escalamiento_id,
             primera_toma_at, created_by_user_id, estado_gestion);
  DROP INDEX IF EXISTS solicitudes_created_at_idx;
END
$$;

-- 9.4 Informes por fecha de cierre: lo mismo para las gestionadas en el
-- rango. Reemplaza a solicitudes_managed_at_idx.
DO $$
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
$$;

-- 9.5 La limpieza automática pasa más seguido por las dos tablas que más se
-- escriben (2 % en lugar del 20 % de fábrica). Los índices de arriba se leen
-- sin visitar la tabla solo en las páginas que la limpieza ya marcó como
-- visibles; sin este ajuste una tabla de millones de filas pasa días sin
-- marcarse. No bloquea lecturas ni escrituras.
DO $$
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
$$;
