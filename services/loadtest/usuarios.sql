-- =============================================================================
-- USUARIOS PARA LA PRUEBA DE CARGA
--
-- NO EJECUTAR CON LA PLATAFORMA EN OPERACIÓN. Sirve en un entorno local o de
-- pruebas, y en el despliegue real solo ANTES de abrirlo a la operación.
--
-- Crea 1.000 asesores de tienda, 500 asesores de call y 100 supervisores, con
-- cédulas inventadas que empiezan por 771, 772 y 773. Se reparten entre las
-- tiendas, las operaciones y las entidades de Call Center activas del catálogo.
--
-- La contraseña la inventa la base cada vez que ejecutas este archivo y sale
-- al final, en la columna "contrasena_de_la_prueba": cópiala para la prueba.
-- Así no existe ninguna contraseña conocida de antemano. Si lo ejecutas de
-- nuevo, los usuarios quedan con la contraseña nueva.
--
-- Al terminar la prueba bórralos, junto con lo que registraron: limpiar.sql
-- =============================================================================

CREATE EXTENSION IF NOT EXISTS pgcrypto;

WITH clave AS MATERIALIZED (
  SELECT 'Carga-' || encode(gen_random_bytes(9), 'hex') AS texto
), cifrada AS MATERIALIZED (
  SELECT crypt(texto, gen_salt('bf', 12)) AS hash FROM clave
), tiendas AS (
  SELECT id, row_number() OVER (ORDER BY sort_order, id) - 1 AS n, count(*) OVER () AS total
    FROM catalog_items WHERE catalog_type = 'TIENDA' AND is_active
), operaciones AS (
  SELECT id, row_number() OVER (ORDER BY sort_order, id) - 1 AS n, count(*) OVER () AS total
    FROM catalog_items WHERE catalog_type = 'OPERACION' AND is_active
), entidades_call AS (
  SELECT id, row_number() OVER (ORDER BY sort_order, id) - 1 AS n, count(*) OVER () AS total
    FROM catalog_items WHERE catalog_type = 'ENTIDAD' AND is_active
), nuevos AS (
  SELECT '77100' || lpad(i::text, 5, '0') AS username, 'CARGA TIENDA ' || i AS full_name, 'ASESOR_TIENDA' AS role,
         (SELECT id FROM tiendas WHERE n = i % total) AS tienda_id, NULL::bigint AS entidad_id,
         NULL::bigint AS entidad_call_id
    FROM generate_series(1, 1000) AS i
  UNION ALL
  -- La entidad de Call Center se reparte con i / 2 para que no vaya al paso de
  -- la operación (i): así cada operación queda con asesores de todas las entidades.
  SELECT '77200' || lpad(i::text, 5, '0'), 'CARGA CALL ' || i, 'ASESOR_CALL',
         NULL, (SELECT id FROM operaciones WHERE n = i % total),
         (SELECT id FROM entidades_call WHERE n = (i / 2) % total)
    FROM generate_series(1, 500) AS i
  UNION ALL
  SELECT '77300' || lpad(i::text, 5, '0'), 'CARGA SUPERVISOR ' || i,
         CASE WHEN i % 2 = 0 THEN 'SUPERVISOR_TIENDA' ELSE 'SUPERVISOR_CALL' END,
         CASE WHEN i % 2 = 0 THEN (SELECT id FROM tiendas WHERE n = i % total) END,
         CASE WHEN i % 2 = 1 THEN (SELECT id FROM operaciones WHERE n = i % total) END,
         CASE WHEN i % 2 = 1 THEN (SELECT id FROM entidades_call WHERE n = (i / 2) % total) END
    FROM generate_series(1, 100) AS i
), guardados AS (
  -- Si el usuario ya existía sin entidad de Call Center (creado antes de que
  -- existieran), se le pone: sin ella no alcanza ninguna solicitud.
  INSERT INTO users (username, password_hash, full_name, role, tienda_id, entidad_id, entidad_call_id, must_change_password)
  SELECT n.username, cifrada.hash, n.full_name, n.role, n.tienda_id, n.entidad_id, n.entidad_call_id, FALSE
    FROM nuevos AS n, cifrada
  ON CONFLICT (username) DO UPDATE
    SET password_hash = EXCLUDED.password_hash, is_active = TRUE, must_change_password = FALSE,
        failed_attempts = 0, locked_until = NULL,
        entidad_call_id = COALESCE(users.entidad_call_id, EXCLUDED.entidad_call_id)
  RETURNING role
)
SELECT (SELECT texto FROM clave) AS contrasena_de_la_prueba,
       count(*) AS usuarios_de_carga,
       count(*) FILTER (WHERE role = 'ASESOR_TIENDA') AS asesores_tienda,
       count(*) FILTER (WHERE role = 'ASESOR_CALL') AS asesores_call,
       count(*) FILTER (WHERE role LIKE 'SUPERVISOR%') AS supervisores
  FROM guardados;
