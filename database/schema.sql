-- =============================================================================
-- Plataforma Operativa de Gestión de Cancelaciones — Esquema PostgreSQL
-- Compatible con PostgreSQL 15+ y Supabase Postgres.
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
    'RESULTADO_GESTION', 'MOTIVO_CANCELACION')),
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
  -- Usuario de ingreso: la cédula del empleado (solo dígitos). El formato
  -- admite letras para no bloquear a los usuarios creados antes de ese cambio;
  -- la aplicación exige cédula al crear o corregir un usuario.
  username             TEXT        NOT NULL,
  password_hash        TEXT        NOT NULL,
  full_name            TEXT        NOT NULL,
  role                 TEXT        NOT NULL,
  -- Tienda asignada (obligatoria para ASESOR_TIENDA y SUPERVISOR_TIENDA).
  tienda_id            BIGINT      REFERENCES catalog_items (id),
  is_active            BOOLEAN     NOT NULL DEFAULT TRUE,
  must_change_password BOOLEAN     NOT NULL DEFAULT TRUE,
  failed_attempts      INTEGER     NOT NULL DEFAULT 0,
  locked_until         TIMESTAMPTZ,
  password_changed_at  TIMESTAMPTZ,
  last_login_at        TIMESTAMPTZ,
  created_by_user_id   BIGINT      REFERENCES users (id),
  created_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT users_username_chk CHECK (username ~ '^[a-z0-9._-]{3,40}$'),
  CONSTRAINT users_role_chk CHECK (role IN (
    'ADMINISTRADOR', 'COORDINADOR', 'SUPERVISOR_CALL', 'SUPERVISOR_TIENDA',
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
-- 3. Avisos legales (tratamiento de datos personales, Ley 1581 de 2012)
-- -----------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS legal_notices (
  id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  code       TEXT        NOT NULL,
  version    TEXT        NOT NULL,
  title      TEXT        NOT NULL,
  body       TEXT        NOT NULL,
  is_active  BOOLEAN     NOT NULL DEFAULT TRUE,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT legal_notices_code_version_key UNIQUE (code, version)
);

-- Solo una versión vigente por tipo de aviso.
CREATE UNIQUE INDEX IF NOT EXISTS legal_notices_active_key
  ON legal_notices (code) WHERE is_active;

-- -----------------------------------------------------------------------------
-- 4. Solicitudes de cancelación (leads)
-- -----------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS solicitudes_cancelacion (
  id                      BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  regional_id             BIGINT      NOT NULL REFERENCES catalog_items (id),
  tienda_id               BIGINT      NOT NULL REFERENCES catalog_items (id),
  operacion_id            BIGINT      NOT NULL REFERENCES catalog_items (id),
  producto_id             BIGINT      NOT NULL REFERENCES catalog_items (id),
  nombre_cliente          TEXT        NOT NULL,
  tipo_documento_id       BIGINT      NOT NULL REFERENCES catalog_items (id),
  numero_documento        TEXT        NOT NULL,
  numero_contacto_1       TEXT        NOT NULL,
  numero_contacto_2       TEXT,
  numero_qr               TEXT        NOT NULL,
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
  habeas_data_notice_id   BIGINT      NOT NULL REFERENCES legal_notices (id),
  habeas_data_accepted_at TIMESTAMPTZ NOT NULL,
  created_by_user_id      BIGINT      NOT NULL REFERENCES users (id),
  created_at              TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at              TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT solicitudes_estado_chk CHECK (
    estado_gestion IN ('PENDIENTE', 'EN_GESTION', 'GESTIONADO', 'RETOMAR')),
  CONSTRAINT solicitudes_prev_estado_chk CHECK (
    prev_estado IS NULL OR prev_estado IN ('PENDIENTE', 'RETOMAR')),
  CONSTRAINT solicitudes_nombre_chk CHECK (
    nombre_cliente = btrim(nombre_cliente) AND length(nombre_cliente) BETWEEN 3 AND 120),
  CONSTRAINT solicitudes_documento_chk CHECK (numero_documento ~ '^[A-Z0-9]{4,20}$'),
  CONSTRAINT solicitudes_contacto_1_chk CHECK (numero_contacto_1 ~ '^[0-9]{10}$'),
  CONSTRAINT solicitudes_contacto_2_chk CHECK (
    numero_contacto_2 IS NULL OR numero_contacto_2 ~ '^[0-9]{10}$'),
  CONSTRAINT solicitudes_qr_chk CHECK (numero_qr ~ '^[0-9]{10}$'),
  CONSTRAINT solicitudes_en_gestion_chk CHECK (
    estado_gestion <> 'EN_GESTION' OR assigned_agent_id IS NOT NULL)
);

-- Cola FIFO: el lead pendiente más antiguo primero.
CREATE INDEX IF NOT EXISTS solicitudes_cola_fifo_idx
  ON solicitudes_cancelacion (estado_gestion, created_at ASC, id ASC);
CREATE INDEX IF NOT EXISTS solicitudes_cola_agente_idx
  ON solicitudes_cancelacion (estado_gestion, assigned_agent_id, created_at ASC);

-- Búsqueda rápida.
CREATE INDEX IF NOT EXISTS solicitudes_documento_idx
  ON solicitudes_cancelacion (numero_documento);
CREATE INDEX IF NOT EXISTS solicitudes_contacto_1_idx
  ON solicitudes_cancelacion (numero_contacto_1);
CREATE INDEX IF NOT EXISTS solicitudes_contacto_2_idx
  ON solicitudes_cancelacion (numero_contacto_2) WHERE numero_contacto_2 IS NOT NULL;
CREATE INDEX IF NOT EXISTS solicitudes_qr_idx
  ON solicitudes_cancelacion (numero_qr);
CREATE INDEX IF NOT EXISTS solicitudes_nombre_idx
  ON solicitudes_cancelacion (nombre_cliente text_pattern_ops);
CREATE INDEX IF NOT EXISTS solicitudes_nombre_trgm_idx
  ON solicitudes_cancelacion USING gin (nombre_cliente gin_trgm_ops);

-- Reportes y supervisión.
CREATE INDEX IF NOT EXISTS solicitudes_agente_idx
  ON solicitudes_cancelacion (assigned_agent_id) WHERE assigned_agent_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS solicitudes_creador_idx
  ON solicitudes_cancelacion (created_by_user_id, created_at);
CREATE INDEX IF NOT EXISTS solicitudes_created_at_idx
  ON solicitudes_cancelacion (created_at);
CREATE INDEX IF NOT EXISTS solicitudes_managed_at_idx
  ON solicitudes_cancelacion (managed_at) WHERE managed_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS solicitudes_tienda_created_idx
  ON solicitudes_cancelacion (tienda_id, created_at);

-- Un asesor solo puede tener una solicitud EN_GESTION a la vez.
CREATE UNIQUE INDEX IF NOT EXISTS solicitudes_una_en_gestion_key
  ON solicitudes_cancelacion (assigned_agent_id) WHERE estado_gestion = 'EN_GESTION';

-- Bloqueo de duplicados: mismo documento, producto y operación con solicitud abierta.
CREATE UNIQUE INDEX IF NOT EXISTS solicitudes_duplicada_abierta_key
  ON solicitudes_cancelacion (tipo_documento_id, numero_documento, producto_id, operacion_id)
  WHERE estado_gestion <> 'GESTIONADO';

DROP TRIGGER IF EXISTS solicitudes_set_updated_at ON solicitudes_cancelacion;
CREATE TRIGGER solicitudes_set_updated_at BEFORE UPDATE ON solicitudes_cancelacion
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- -----------------------------------------------------------------------------
-- 5. Historial de gestión (auditoría)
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

-- Bases creadas antes de la acción DEVOLUCION (devolver una gestión a la cola):
-- se actualiza la restricción. leads-queue-service ejecuta esta misma sentencia
-- al arrancar, así que normalmente no hace falta correrla a mano.
DO $$
BEGIN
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

CREATE INDEX IF NOT EXISTS gestion_historial_solicitud_idx
  ON gestion_historial (solicitud_id, created_at DESC);
CREATE INDEX IF NOT EXISTS gestion_historial_agente_idx
  ON gestion_historial (agent_id, created_at DESC);
CREATE INDEX IF NOT EXISTS gestion_historial_created_at_idx
  ON gestion_historial (created_at);

-- -----------------------------------------------------------------------------
-- 6. Seguridad en Supabase
-- Supabase expone el esquema public por su API de datos. Con RLS activo y sin
-- políticas, los roles anon y authenticated no pueden leer ni escribir nada.
-- Los microservicios se conectan con el rol dueño de las tablas, que no queda
-- sujeto a RLS.
-- -----------------------------------------------------------------------------
ALTER TABLE catalog_items           ENABLE ROW LEVEL SECURITY;
ALTER TABLE users                   ENABLE ROW LEVEL SECURITY;
ALTER TABLE user_sessions           ENABLE ROW LEVEL SECURITY;
ALTER TABLE legal_notices           ENABLE ROW LEVEL SECURITY;
ALTER TABLE solicitudes_cancelacion ENABLE ROW LEVEL SECURITY;
ALTER TABLE gestion_historial       ENABLE ROW LEVEL SECURITY;
