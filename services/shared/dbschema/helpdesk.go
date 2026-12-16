package dbschema

// HelpDesk crea la tabla de los casos de la mesa de ayuda: lo que escribe una
// persona, sin haber iniciado sesión, desde el botón "Mesa de ayuda" de la
// pantalla de ingreso.
//
// Los datos de un caso no están verificados: los escribe cualquiera que abra
// la pantalla de ingreso. Por eso la cédula no se enlaza con la tabla de
// usuarios al guardar (la respuesta no puede depender de si la cuenta existe)
// y quien atienda el caso debe confirmar la identidad de la persona antes de
// tocar su cuenta.
//
//   - motivo: el código de la causa. La lista vigente vive en
//     gateway-auth-service (mesa_ayuda.go); aquí solo se exige el formato, para
//     que agregar una causa no pida cambiar la base.
//   - estado: ABIERTO al llegar. EN_PROCESO, RESUELTO y DESCARTADO los pone
//     la bandeja de Usuarios (gateway-auth-service, mesa_ayuda_bandeja.go),
//     junto con quién lo atendió, cuándo y su nota.
//   - Un caso abierto por persona y motivo (mesa_ayuda_casos_abierto_key): si
//     insiste, no se crea otro; se cuenta en reintentos y ultimo_intento_at.
//     Los datos de contacto del caso no se reemplazan.
//
// Solo la usa gateway-auth-service.
var HelpDesk = Step{
	Name: "mesa de ayuda",
	SQL: `DO $$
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
$$`,
	Done: `SELECT to_regclass('mesa_ayuda_casos_abierto_key') IS NOT NULL
	          AND to_regclass('mesa_ayuda_casos_cola_idx') IS NOT NULL
	          AND to_regclass('mesa_ayuda_casos_created_idx') IS NOT NULL`,
}

// HelpDeskMail prepara los avisos por correo de la mesa de ayuda:
//
//   - mesa_ayuda_casos gana el correo de la persona, cifrado (enc:v1:...,
//     con DATA_ENCRYPTION_KEY), y su huella, con la que se cuentan los envíos
//     a una misma dirección sin descifrarla. El celular también pasa a
//     guardarse cifrado; los casos anteriores lo conservan en claro.
//   - mesa_ayuda_correos es la cola de avisos: uno de RECIBIDO y uno de
//     CERRADO por caso, como máximo. gateway-auth-service los envía en
//     segundo plano (PENDIENTE a ENVIADO) y reintenta si el proveedor falla.
//     FALLIDO es que se rindió; OMITIDO, que no se debía enviar (tope por
//     dirección, o se venció esperando).
//
// Solo la usa gateway-auth-service.
var HelpDeskMail = Step{
	Name: "avisos por correo de la mesa de ayuda",
	SQL: `DO $$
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
$$`,
	Done: `SELECT to_regclass('mesa_ayuda_correos_caso_tipo_key') IS NOT NULL
	          AND to_regclass('mesa_ayuda_correos_pendientes_idx') IS NOT NULL
	          AND to_regclass('mesa_ayuda_casos_correo_idx') IS NOT NULL
	          AND EXISTS (
	                SELECT 1 FROM pg_constraint
	                 WHERE conname = 'mesa_ayuda_casos_telefono_chk'
	                   AND conrelid = 'mesa_ayuda_casos'::regclass
	                   AND pg_get_constraintdef(oid) LIKE '%enc:v1:%')
	          AND EXISTS (
	                SELECT 1 FROM pg_constraint
	                 WHERE conname = 'mesa_ayuda_casos_correo_chk'
	                   AND conrelid = 'mesa_ayuda_casos'::regclass)`,
}
