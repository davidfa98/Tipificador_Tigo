-- =============================================================================
-- REVERTIR MOTIVO DE ESCALAMIENTO, AUTOGESTIÓN DE CONTRASEÑA Y ENTIDADES DE
-- CALL CENTER (SOLO SI SE VUELVE A LA VERSIÓN ANTERIOR Y SE QUIERE LA BASE
-- COMO ESTABA)
--
-- Volver a la versión anterior NO exige ejecutar este script: esa versión
-- funciona con las columnas y tablas nuevas, simplemente las ignora. Con solo
-- el Rollback del despliegue la operación sigue y no se pierde nada.
--
-- Este script es para deshacer también los cambios de la base. BORRA DATOS:
--   - el motivo de escalamiento de las solicitudes registradas con la versión
--     nueva y el catálogo de motivos;
--   - la entidad de Call Center de cada usuario y de cada gestión, y el
--     catálogo de entidades (ABAI, Emtelco, Tigo y las que se hayan creado);
--   - los enlaces de contraseña y su auditoría.
-- Antes de ejecutarlo, saca una copia de la base.
--
-- Orden:
--   1. En DigitalOcean, vuelve a desplegar la versión anterior (Activity >
--      el despliegue anterior > Rollback) y espera a que termine.
--   2. Ejecuta este script en la base, conectado directo (no al pool), con
--      DBeaver o psql.
-- Si lo ejecutas mientras la versión nueva sigue corriendo, una copia que se
-- reinicie vuelve a crear todo.
--
-- Es una sola instrucción: se aplica completa o no se aplica. Se puede
-- ejecutar más de una vez. Si después se vuelve a desplegar la versión nueva,
-- las tablas, columnas, índices y catálogos se crean otra vez solos al
-- arrancar y los usuarios de Call Center vuelven a quedar en ABAI.
-- =============================================================================

DO $$
BEGIN
  SET LOCAL lock_timeout = '5s';

  -- 1. Autogestión de contraseña.
  DROP TABLE IF EXISTS password_resets;
  DROP TABLE IF EXISTS password_reset_audit;

  -- 2. Entidades de Call Center. Los índices se van con sus columnas.
  DROP TRIGGER IF EXISTS solicitudes_set_entidad_call ON solicitudes_cancelacion;
  DROP FUNCTION IF EXISTS set_solicitud_entidad_call();
  ALTER TABLE solicitudes_cancelacion DROP COLUMN IF EXISTS entidad_call_id;
  ALTER TABLE users DROP COLUMN IF EXISTS entidad_call_id;

  -- 3. Motivo de escalamiento.
  ALTER TABLE solicitudes_cancelacion
    DROP CONSTRAINT IF EXISTS solicitudes_motivo_escalamiento_otro_chk,
    DROP COLUMN IF EXISTS motivo_escalamiento_id,
    DROP COLUMN IF EXISTS motivo_escalamiento_otro;

  -- 4. Los dos catálogos nuevos y lo que se les agregó a los catálogos.
  DELETE FROM catalog_items WHERE catalog_type IN ('MOTIVO_ESCALAMIENTO', 'ENTIDAD');
  ALTER TABLE catalog_items
    DROP CONSTRAINT IF EXISTS catalog_items_alcance_general_chk,
    DROP COLUMN IF EXISTS alcance_general;
  ALTER TABLE catalog_items DROP CONSTRAINT IF EXISTS catalog_items_type_chk;
  ALTER TABLE catalog_items ADD CONSTRAINT catalog_items_type_chk CHECK (catalog_type IN (
    'REGIONAL', 'TIENDA', 'OPERACION', 'PRODUCTO', 'TIPO_DOCUMENTO',
    'RESULTADO_GESTION', 'MOTIVO_CANCELACION'));

  -- 5. El Supervisor Call vuelve a quedar sin el módulo Usuarios, como antes.
  IF to_regclass('role_permissions') IS NOT NULL THEN
    UPDATE role_permissions SET allowed = FALSE, updated_at = now()
     WHERE role = 'SUPERVISOR_CALL' AND module = 'USUARIOS' AND allowed;
  END IF;

  -- 6. La marca de la migración de una sola vez: si la versión nueva vuelve,
  --    la repite.
  IF to_regclass('schema_marks') IS NOT NULL THEN
    DELETE FROM schema_marks WHERE name = 'entidades_call';
  END IF;
END
$$;

-- Comprobación: las cuatro filas deben decir 0.
SELECT 'tablas de autogestión' AS que, count(*) AS quedan
  FROM pg_class WHERE relname IN ('password_resets', 'password_reset_audit') AND relkind = 'r'
UNION ALL
SELECT 'columnas nuevas', count(*)
  FROM information_schema.columns
 WHERE table_schema = current_schema()
   AND (table_name, column_name) IN (
         ('solicitudes_cancelacion', 'motivo_escalamiento_id'), ('solicitudes_cancelacion', 'motivo_escalamiento_otro'),
         ('solicitudes_cancelacion', 'entidad_call_id'), ('users', 'entidad_call_id'),
         ('catalog_items', 'alcance_general'))
UNION ALL
SELECT 'valores de los catálogos nuevos', count(*)
  FROM catalog_items WHERE catalog_type IN ('MOTIVO_ESCALAMIENTO', 'ENTIDAD')
UNION ALL
SELECT 'disparador de entidad', count(*)
  FROM pg_trigger WHERE tgname = 'solicitudes_set_entidad_call';
