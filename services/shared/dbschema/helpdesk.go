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
