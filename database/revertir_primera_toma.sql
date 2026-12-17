-- =============================================================================
-- REVERTIR LA PRIMERA TOMA DE LA SOLICITUD (SOLO SI SE VUELVE A LA VERSIÓN
-- ANTERIOR Y SE QUIERE LA BASE COMO ESTABA)
--
-- Volver a la versión anterior NO exige ejecutar este script: esa versión
-- funciona con la columna nueva, simplemente la ignora y sigue calculando los
-- informes desde el historial. Con solo el Rollback del despliegue la
-- operación sigue y no se pierde nada.
--
-- Este script es para deshacer también el cambio de la base: quita la columna
-- primera_toma_at de las solicitudes y el disparador que la mantiene. No se
-- pierde información: esa fecha es una copia de la primera toma que ya está
-- en el historial (gestion_historial), que no se toca.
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
-- la columna y el disparador se crean otra vez solos al arrancar y la columna
-- se vuelve a llenar desde el historial.
-- =============================================================================

DO $$
BEGIN
  SET LOCAL lock_timeout = '5s';

  DROP TRIGGER IF EXISTS gestion_historial_primera_toma ON gestion_historial;
  DROP FUNCTION IF EXISTS set_solicitud_primera_toma();
  ALTER TABLE solicitudes_cancelacion DROP COLUMN IF EXISTS primera_toma_at;

  -- La marca del llenado de una sola vez: si la versión nueva vuelve, lo repite.
  IF to_regclass('schema_marks') IS NOT NULL THEN
    DELETE FROM schema_marks WHERE name = 'primera_toma';
  END IF;
END
$$;

-- Comprobación: las tres filas deben decir 0.
SELECT 'columna primera_toma_at' AS que, count(*) AS quedan
  FROM information_schema.columns
 WHERE table_schema = current_schema() AND table_name = 'solicitudes_cancelacion'
   AND column_name = 'primera_toma_at'
UNION ALL
SELECT 'disparador de la primera toma', count(*)
  FROM pg_trigger WHERE tgname = 'gestion_historial_primera_toma'
UNION ALL
SELECT 'función del disparador', count(*)
  FROM pg_proc WHERE proname = 'set_solicitud_primera_toma';
