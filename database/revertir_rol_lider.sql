-- =============================================================================
-- REVERTIR EL ROL LÍDER A COORDINADOR (SOLO SI SE VUELVE A LA VERSIÓN ANTERIOR)
--
-- La versión con verificación en dos pasos cambia, al arrancar, el rol
-- COORDINADOR por LIDER en los usuarios, sus permisos y el historial de
-- permisos. La versión anterior no conoce LIDER: con la base en LIDER, los
-- Líderes no pueden entrar.
--
-- Úsalo solo para volver a la versión anterior, en este orden:
--   1. En DigitalOcean, vuelve a desplegar la versión anterior (Activity >
--      el despliegue anterior > Rollback) y espera a que termine.
--   2. Ejecuta este script en la base de producción, conectado directo a la
--      base (no al pool), con DBeaver o psql.
-- Si lo ejecutas mientras la versión nueva sigue corriendo, una copia que se
-- reinicie vuelve a cambiar el rol a LIDER.
--
-- Es una sola instrucción: se aplica completa o no se aplica. Se puede
-- ejecutar más de una vez. No borra nada: los secretos, códigos de respaldo e
-- historial de la verificación en dos pasos quedan en sus tablas y la versión
-- anterior los ignora. Si después se vuelve a desplegar la versión nueva, el
-- rol pasa otra vez a LIDER solo y cada usuario conserva su celular enrolado.
-- =============================================================================

DO $$
BEGIN
  SET LOCAL lock_timeout = '5s';

  ALTER TABLE users DROP CONSTRAINT IF EXISTS users_role_chk;
  UPDATE users SET role = 'COORDINADOR' WHERE role = 'LIDER';
  ALTER TABLE users ADD CONSTRAINT users_role_chk CHECK (role IN (
    'ADMINISTRADOR', 'COORDINADOR', 'SUPERVISOR_CALL', 'SUPERVISOR_TIENDA',
    'ASESOR_CALL', 'ASESOR_TIENDA'));

  ALTER TABLE role_permissions DROP CONSTRAINT IF EXISTS role_permissions_role_chk;
  UPDATE role_permissions SET role = 'COORDINADOR' WHERE role = 'LIDER';
  ALTER TABLE role_permissions ADD CONSTRAINT role_permissions_role_chk CHECK (role IN (
    'COORDINADOR', 'SUPERVISOR_CALL', 'SUPERVISOR_TIENDA', 'ASESOR_CALL', 'ASESOR_TIENDA'));

  UPDATE permission_audit SET role = 'COORDINADOR' WHERE role = 'LIDER';
END
$$;

-- Comprobación: debe mostrar COORDINADOR y ninguna fila con LIDER.
SELECT 'users' AS tabla, role, count(*) FROM users
 WHERE role IN ('COORDINADOR', 'LIDER') GROUP BY role
UNION ALL
SELECT 'role_permissions', role, count(*) FROM role_permissions
 WHERE role IN ('COORDINADOR', 'LIDER') GROUP BY role;
