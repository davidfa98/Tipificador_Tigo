package dbschema

import (
	"os"
	"strings"
	"testing"
)

// legacyTwoStep es el bloque con el que las versiones anteriores creaban la
// verificación en dos pasos, y legacyTwoStepBack lo que le agregaba el rol
// Back de Accesos. Ya no son pasos: se conservan aquí para armar una base
// "como venía" y comprobar que retirarla no pierde datos.
const legacyTwoStep = `DO $$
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
$$`

const legacyTwoStepBack = `DO $$
BEGIN
  ALTER TABLE mfa_role_settings DROP CONSTRAINT IF EXISTS mfa_role_settings_role_chk;
  ALTER TABLE mfa_role_settings ADD CONSTRAINT mfa_role_settings_role_chk CHECK (role IN (
    'ADMINISTRADOR', 'LIDER', 'BACK', 'SUPERVISOR_CALL', 'SUPERVISOR_TIENDA',
    'ASESOR_CALL', 'ASESOR_TIENDA'));
  INSERT INTO mfa_role_settings (role, required) VALUES ('BACK', TRUE)
  ON CONFLICT (role) DO NOTHING;
END
$$`

// database/schema.sql lleva el bloque del retiro tal cual, y una base nueva ya
// no crea nada de la verificación en dos pasos.
func TestSchemaFileHasTheTwoStepRetirementBlock(t *testing.T) {
	raw, err := os.ReadFile("../../../database/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	schema := string(raw)
	if !strings.Contains(schema, TwoStepRetired.SQL+";") {
		t.Errorf("database/schema.sql no tiene el bloque de %q tal como está en dospasos.go", TwoStepRetired.Name)
	}
	for _, viejo := range []string{"CREATE TABLE IF NOT EXISTS mfa_", "ADD COLUMN IF NOT EXISTS mfa_", "users_mfa_secret_chk"} {
		if strings.Contains(schema, viejo) {
			t.Errorf("database/schema.sql no debe crear nada de la verificación en dos pasos: %q", viejo)
		}
	}
}

// twoStepSnapshot es todo lo que una base guardaba de la verificación en dos
// pasos, fila por fila, junto con los usuarios.
const twoStepSnapshot = `
SELECT concat_ws(E'\n',
  (SELECT string_agg(concat_ws('|', id, username, role, mfa_secret, mfa_enrolled_at, mfa_last_step, mfa_failed_attempts), ';' ORDER BY id) FROM users),
  (SELECT string_agg(concat_ws('|', role, required, updated_by_user_id, updated_at), ';' ORDER BY role) FROM mfa_role_settings),
  (SELECT string_agg(concat_ws('|', user_id, added_by_user_id, created_at), ';' ORDER BY user_id) FROM mfa_exclusions),
  (SELECT string_agg(concat_ws('|', id, user_id, code_hash, used_at, created_at), ';' ORDER BY id) FROM mfa_backup_codes),
  (SELECT string_agg(concat_ws('|', id, actor_user_id, target_user_id, role, accion, detalle, ip, created_at), ';' ORDER BY id) FROM mfa_audit))`

// Retirar la verificación en dos pasos de una base que la usaba no borra ni
// cambia ningún dato: los usuarios, sus secretos, sus códigos de respaldo, la
// configuración por rol, las exclusiones y el historial quedan como estaban.
// Solo se anota en cada tabla y columna que quedó retirada.
func TestRetiroDeLaVerificacionEnDosPasosConservaLosDatos(t *testing.T) {
	pool, ctx := testPool(t)
	for _, sql := range previousRelease {
		mustExec(t, ctx, pool, sql)
	}
	if pending := Apply(ctx, pool, Common(), 0); len(pending) != 0 {
		t.Fatalf("no debía quedar nada pendiente: %s", names(pending))
	}
	// La base como la dejó la versión anterior, con la verificación en uso.
	for _, sql := range []string{
		legacyTwoStep, RoleBack.SQL, legacyTwoStepBack,
		`UPDATE users SET mfa_secret = 'enc:v1:' || repeat('A', 40), mfa_enrolled_at = now() - interval '20 days',
		        mfa_last_step = 58123456, mfa_failed_attempts = 2
		  WHERE username = '1000000001'`,
		`UPDATE mfa_role_settings SET required = TRUE, updated_by_user_id = 1 WHERE role = 'SUPERVISOR_CALL'`,
		`INSERT INTO mfa_exclusions (user_id, added_by_user_id) VALUES (2, 1)`,
		`INSERT INTO mfa_backup_codes (user_id, code_hash, used_at)
		 VALUES (1, 'h1', NULL), (1, 'h2', now() - interval '3 days'), (1, 'h3', NULL)`,
		`INSERT INTO mfa_audit (actor_user_id, target_user_id, role, accion, detalle, ip)
		 VALUES (1, 1, NULL, 'ENROLAMIENTO', NULL, '10.0.0.1'), (1, NULL, 'SUPERVISOR_CALL', 'ROL_ACTIVADO', 'Activada', '10.0.0.1'),
		        (1, 2, NULL, 'EXCLUSION_AGREGADA', NULL, '10.0.0.1')`,
	} {
		mustExec(t, ctx, pool, sql)
	}
	antes := query[string](t, ctx, pool, twoStepSnapshot)
	if query[bool](t, ctx, pool, TwoStepRetired.Done) {
		t.Fatal("con la verificación sin anotar, el retiro debía estar pendiente")
	}

	if pending := Apply(ctx, pool, []Step{RoleBack, TwoStepRetired}, 0); len(pending) != 0 {
		t.Fatalf("el retiro no debía quedar pendiente: %s", names(pending))
	}
	if despues := query[string](t, ctx, pool, twoStepSnapshot); despues != antes {
		t.Errorf("el retiro no debía cambiar ningún dato:\nantes:   %s\ndespués: %s", antes, despues)
	}
	const notas = `
		SELECT (SELECT count(*) FROM pg_class c
		         WHERE c.oid IN (to_regclass('mfa_role_settings'), to_regclass('mfa_exclusions'),
		                         to_regclass('mfa_backup_codes'), to_regclass('mfa_audit'))
		           AND obj_description(c.oid, 'pg_class') LIKE 'RETIRADA el 20%')
		     + (SELECT count(*) FROM pg_attribute a
		         WHERE a.attrelid = to_regclass('users') AND a.attname LIKE 'mfa\_%' AND NOT a.attisdropped
		           AND col_description(a.attrelid, a.attnum) LIKE 'RETIRADA el 20%')`
	if n := query[int](t, ctx, pool, notas); n != 8 {
		t.Errorf("debían quedar anotadas las 4 tablas y las 4 columnas: %d", n)
	}
	// Los usuarios siguen pudiendo crearse y cambiarse sin tocar esas columnas.
	mustExec(t, ctx, pool, `INSERT INTO users (username, role) VALUES ('1000000020', 'ASESOR_TIENDA')`)
	mustExec(t, ctx, pool, `DELETE FROM users WHERE username = '1000000020'`)

	// Aplicarlo otra vez no cambia nada: ni los datos ni la fecha de la nota.
	const nota = `SELECT obj_description(to_regclass('mfa_audit'), 'pg_class')`
	mustExec(t, ctx, pool, `COMMENT ON TABLE mfa_audit IS 'RETIRADA el 2020-01-01: nota anterior'`)
	mustExec(t, ctx, pool, TwoStepRetired.SQL)
	if got := query[string](t, ctx, pool, nota); got != "RETIRADA el 2020-01-01: nota anterior" {
		t.Errorf("volver a aplicar no debía reescribir la nota: %s", got)
	}
	if despues := query[string](t, ctx, pool, twoStepSnapshot); despues != antes {
		t.Error("volver a aplicar no debía cambiar ningún dato")
	}
	if pending := Apply(ctx, pool, []Step{TwoStepRetired}, 0); len(pending) != 0 {
		t.Fatalf("aplicado dos veces no debía quedar pendiente: %s", names(pending))
	}
}

// En una base que nunca tuvo la verificación en dos pasos no hay nada que
// anotar: el paso nace aplicado y no crea tablas ni columnas.
func TestRetiroDeLaVerificacionEnUnaBaseSinElla(t *testing.T) {
	pool, ctx := testPool(t)
	for _, sql := range previousRelease {
		mustExec(t, ctx, pool, sql)
	}
	if pending := Apply(ctx, pool, Common(), 0); len(pending) != 0 {
		t.Fatalf("no debía quedar nada pendiente: %s", names(pending))
	}
	if !query[bool](t, ctx, pool, TwoStepRetired.Done) {
		t.Fatal("sin tablas ni columnas de la verificación, el retiro debía nacer aplicado")
	}
	mustExec(t, ctx, pool, TwoStepRetired.SQL)
	if pending := Apply(ctx, pool, []Step{RoleBack, TwoStepRetired}, 0); len(pending) != 0 {
		t.Fatalf("no debía quedar nada pendiente: %s", names(pending))
	}
	const sobras = `
		SELECT (SELECT count(*) FROM pg_class c
		         WHERE c.oid IN (to_regclass('mfa_role_settings'), to_regclass('mfa_exclusions'),
		                         to_regclass('mfa_backup_codes'), to_regclass('mfa_audit')))
		     + (SELECT count(*) FROM pg_attribute a
		         WHERE a.attrelid = to_regclass('users') AND a.attname LIKE 'mfa\_%' AND NOT a.attisdropped)`
	if n := query[int](t, ctx, pool, sobras); n != 0 {
		t.Errorf("el retiro no debía crear nada de la verificación en dos pasos: %d", n)
	}
}
