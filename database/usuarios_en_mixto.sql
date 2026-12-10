-- =============================================================================
-- USUARIOS DE CALL CENTER QUE SIGUEN EN MIXTO (SIN ENTIDAD)
--
-- La entidad Mixto está desactivada (ENTIDAD_MIXTO_ENABLED=false). Mientras lo
-- esté, un Asesor Call Center o un Supervisor Call sin entidad no ve cola,
-- búsqueda ni informes, y el supervisor tampoco administra usuarios, hasta que
-- se le asigne Tigo o Coltel.
--
-- Este script SOLO LISTA esos usuarios: no cambia ninguno. La reasignación la
-- decides tú, usuario por usuario, con las plantillas del final, o desde la
-- pantalla Usuarios con un Coordinador o un Administrador (filtro "Sin
-- entidad").
--
-- Ejecútalo ANTES de desplegar el cambio y reasigna a todos los que estén
-- activos, para que nadie quede sin trabajo al entrar. Se puede ejecutar las
-- veces que haga falta: la consulta 3 debe terminar sin filas.
-- =============================================================================

-- 1. Entidades disponibles: los id que se usan en las plantillas del final.
SELECT id AS entidad_id, code, label, is_active
  FROM catalog_items
 WHERE catalog_type = 'OPERACION'
 ORDER BY sort_order, label;

-- 2. Resumen: cuántos usuarios siguen en Mixto, por rol y estado.
SELECT role,
       count(*) FILTER (WHERE is_active)     AS activos,
       count(*) FILTER (WHERE NOT is_active) AS inactivos
  FROM users
 WHERE role IN ('SUPERVISOR_CALL', 'ASESOR_CALL') AND entidad_id IS NULL
 GROUP BY role
 ORDER BY role;

-- 3. Detalle: los usuarios por reasignar. Las tres columnas de carga ayudan a
--    decidir la entidad de cada asesor: lo que tiene abierto hoy (en gestión o
--    por retomar) y lo que ha cerrado en los últimos 30 días, por entidad.
--    Primero salen los activos, que son los que hay que reasignar ya.
SELECT u.id,
       u.username                                   AS cedula,
       u.full_name                                  AS nombre,
       u.role                                       AS rol,
       u.is_active                                  AS activo,
       u.created_at::date                           AS creado,
       COALESCE(a.abiertas, 'ninguna')              AS abiertas_por_entidad,
       COALESCE(c.cierres, 'ninguno')               AS cierres_30_dias_por_entidad
  FROM users u
  LEFT JOIN LATERAL (
         SELECT string_agg(x.label || ': ' || x.n, ', ' ORDER BY x.label) AS abiertas
           FROM (SELECT o.label, count(*) AS n
                   FROM solicitudes_cancelacion s
                   JOIN catalog_items o ON o.id = s.operacion_id
                  WHERE s.assigned_agent_id = u.id
                    AND s.estado_gestion IN ('EN_GESTION', 'RETOMAR')
                  GROUP BY o.label) x) a ON TRUE
  LEFT JOIN LATERAL (
         SELECT string_agg(x.label || ': ' || x.n, ', ' ORDER BY x.label) AS cierres
           FROM (SELECT o.label, count(*) AS n
                   FROM gestion_historial h
                   JOIN solicitudes_cancelacion s ON s.id = h.solicitud_id
                   JOIN catalog_items o ON o.id = s.operacion_id
                  WHERE h.agent_id = u.id
                    AND h.accion = 'CIERRE'
                    AND h.created_at >= now() - interval '30 days'
                  GROUP BY o.label) x) c ON TRUE
 WHERE u.role IN ('SUPERVISOR_CALL', 'ASESOR_CALL') AND u.entidad_id IS NULL
 ORDER BY u.is_active DESC, u.role DESC, u.full_name;

-- =============================================================================
-- PLANTILLAS DE REASIGNACIÓN. Están comentadas a propósito: nada de este script
-- cambia usuarios por sí solo. Copia la que necesites, pon los id de la
-- consulta 3 y ejecútala. Cada una solo toca usuarios de Call Center que sigan
-- sin entidad, así que repetirla no pisa una asignación ya hecha.
--
-- Ten en cuenta: las solicitudes "por retomar" que un asesor tenga de la otra
-- entidad dejan de aparecerle. Las puede asumir cualquier asesor de esa
-- entidad, abriéndolas desde Búsqueda. La columna abiertas_por_entidad de la
-- consulta 3 muestra cuántas tiene cada uno.
-- =============================================================================

-- A Tigo:
-- UPDATE users
--    SET entidad_id = (SELECT id FROM catalog_items WHERE catalog_type = 'OPERACION' AND code = 'TIGO')
--  WHERE id IN (/* id de la consulta 3, separados por coma */)
--    AND role IN ('SUPERVISOR_CALL', 'ASESOR_CALL')
--    AND entidad_id IS NULL;

-- A Coltel:
-- UPDATE users
--    SET entidad_id = (SELECT id FROM catalog_items WHERE catalog_type = 'OPERACION' AND code = 'COLTEL')
--  WHERE id IN (/* id de la consulta 3, separados por coma */)
--    AND role IN ('SUPERVISOR_CALL', 'ASESOR_CALL')
--    AND entidad_id IS NULL;
