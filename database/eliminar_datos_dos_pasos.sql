-- =============================================================================
-- ELIMINAR EL ARCHIVO DE LA VERIFICACIÓN EN DOS PASOS (OPCIONAL, MANUAL Y SIN
-- VUELTA ATRÁS)
--
-- La verificación en dos pasos (2FA) se retiró de la plataforma. Al retirarla
-- no se borró nada: en una base que la usaba quedaron, como archivo, las
-- columnas mfa_* de users y las tablas mfa_role_settings, mfa_exclusions,
-- mfa_backup_codes y mfa_audit. La aplicación ya no las lee ni las escribe.
--
-- Ningún despliegue ejecuta este script. Sirve para borrar ese archivo cuando
-- ya se decidió que no se va a volver a la versión anterior. Es recomendable
-- hacerlo (por ejemplo, un mes después del retiro): conservar secretos y
-- huellas de códigos que nadie usa es guardar datos sin finalidad.
--
-- Qué borra, y solo eso:
--   - Los secretos de las apps autenticadoras (cifrados) y su estado, en users.
--   - Las huellas de los códigos de respaldo.
--   - La configuración por rol, las exclusiones y el historial de la
--     verificación.
-- No toca los usuarios, sus contraseñas, sus sesiones ni ningún otro dato.
--
-- Antes de ejecutarlo:
--   1. Confirma que la versión sin verificación en dos pasos lleva días en
--      producción sin novedades.
--   2. Si quieres conservar el historial, expórtalo primero:
--        \copy mfa_audit TO 'mfa_audit.csv' CSV HEADER
--   3. Conéctate directo a la base (no al pool), con DBeaver o psql.
--
-- Si después de ejecutarlo se vuelve a desplegar una versión anterior, esa
-- versión vuelve a crear las tablas vacías al arrancar y le pide a cada
-- Administrador, Líder y Back de Accesos enrolar su celular de nuevo.
--
-- Es una sola instrucción: se aplica completa o no se aplica. Se puede
-- ejecutar más de una vez.
-- =============================================================================

DO $$
BEGIN
  SET LOCAL lock_timeout = '5s';

  DROP TABLE IF EXISTS mfa_backup_codes;
  DROP TABLE IF EXISTS mfa_exclusions;
  DROP TABLE IF EXISTS mfa_audit;
  DROP TABLE IF EXISTS mfa_role_settings;

  ALTER TABLE users DROP CONSTRAINT IF EXISTS users_mfa_secret_chk;
  ALTER TABLE users
    DROP COLUMN IF EXISTS mfa_secret,
    DROP COLUMN IF EXISTS mfa_enrolled_at,
    DROP COLUMN IF EXISTS mfa_last_step,
    DROP COLUMN IF EXISTS mfa_failed_attempts;
END
$$;
