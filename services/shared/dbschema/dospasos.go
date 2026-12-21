package dbschema

// TwoStepRetired acompaña el retiro de la verificación en dos pasos (2FA) sin
// borrar nada. La aplicación ya no la pide, no la ofrece y no lee ni escribe
// sus datos; una base nueva (database/schema.sql) ya no crea sus tablas ni sus
// columnas.
//
// En una base que viene de una versión anterior, lo que existía se conserva
// tal cual, como archivo:
//
//   - Las columnas de users (mfa_secret, mfa_enrolled_at, mfa_last_step y
//     mfa_failed_attempts), con sus valores.
//   - Las tablas mfa_role_settings, mfa_exclusions, mfa_backup_codes y
//     mfa_audit, con todas sus filas.
//
// Lo único que hace el paso es dejarles una nota (COMMENT) que dice que están
// retiradas y desde cuándo, para que quien administre la base sepa que nada
// las usa. No borra, no vacía y no cambia ningún dato: los usuarios, sus
// contraseñas y sus sesiones quedan intactos, y si hay que volver a la versión
// anterior la verificación sigue como estaba.
//
// Borrar ese archivo es una decisión aparte y manual, cuando ya no se vaya a
// volver atrás: database/eliminar_datos_dos_pasos.sql.
//
// Solo lo usa gateway-auth-service. En una base nueva no hay nada que anotar y
// el paso nace aplicado.
var TwoStepRetired = Step{
	Name: "retiro de la verificación en dos pasos",
	SQL: `DO $$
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
$$`,
	Done: `SELECT NOT EXISTS (
	                SELECT 1 FROM pg_class c
	                 WHERE c.oid IN (to_regclass('mfa_role_settings'), to_regclass('mfa_exclusions'),
	                                 to_regclass('mfa_backup_codes'), to_regclass('mfa_audit'))
	                   AND coalesce(obj_description(c.oid, 'pg_class'), '') NOT LIKE 'RETIRADA%')
	          AND NOT EXISTS (
	                SELECT 1 FROM pg_attribute a
	                 WHERE a.attrelid = to_regclass('users') AND NOT a.attisdropped
	                   AND a.attname IN ('mfa_secret', 'mfa_enrolled_at', 'mfa_last_step', 'mfa_failed_attempts')
	                   AND coalesce(col_description(a.attrelid, a.attnum), '') NOT LIKE 'RETIRADA%')`,
}
