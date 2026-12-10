-- =============================================================================
-- BORRA LO QUE DEJÓ LA PRUEBA DE CARGA: los usuarios de carga (cédulas 771,
-- 772 y 773 de usuarios.sql), las solicitudes que registraron y su historial.
-- No toca a los demás usuarios ni las solicitudes registradas por ellos.
-- =============================================================================

BEGIN;

CREATE TEMP TABLE carga_usuarios ON COMMIT DROP AS
  SELECT id FROM users WHERE username ~ '^77[123]00[0-9]{5}$';

-- Las solicitudes de la prueba, con su historial (se borra en cascada).
DELETE FROM solicitudes_cancelacion
 WHERE created_by_user_id IN (SELECT id FROM carga_usuarios);

-- Si un asesor de carga alcanzó a tomar una solicitud que no era de la prueba,
-- vuelve a la cola en su lugar original y su paso por ella sale del historial.
UPDATE solicitudes_cancelacion
   SET estado_gestion = 'PENDIENTE', prev_estado = NULL, assigned_agent_id = NULL, assigned_at = NULL,
       last_activity_at = NULL, managed_at = NULL, resultado_id = NULL, motivo_id = NULL, observaciones_gestion = NULL, updated_at = now()
 WHERE assigned_agent_id IN (SELECT id FROM carga_usuarios);
DELETE FROM gestion_historial WHERE agent_id IN (SELECT id FROM carga_usuarios);

DELETE FROM users WHERE id IN (SELECT id FROM carga_usuarios);

COMMIT;

SELECT (SELECT count(*) FROM users) AS usuarios, (SELECT count(*) FROM solicitudes_cancelacion) AS solicitudes;
