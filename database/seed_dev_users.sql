-- =============================================================================
-- USUARIOS DE PRUEBA — SOLO PARA DESARROLLO LOCAL. NO EJECUTAR EN PRODUCCIÓN.
--
-- En producción el primer Administrador se crea con las variables
-- BOOTSTRAP_ADMIN_USERNAME y BOOTSTRAP_ADMIN_PASSWORD de gateway-auth-service.
--
-- Contraseña de todos los usuarios de prueba: Prueba2026*
-- =============================================================================

CREATE EXTENSION IF NOT EXISTS pgcrypto;

INSERT INTO users (username, password_hash, full_name, role, tienda_id, must_change_password)
SELECT u.username, crypt('Prueba2026*', gen_salt('bf', 10)), u.full_name, u.role,
       (SELECT id FROM catalog_items WHERE catalog_type = 'TIENDA' AND code = u.tienda_code),
       FALSE
FROM (VALUES
  ('admin',          'Administrador General',  'ADMINISTRADOR',     NULL),
  ('coordinador',    'Coordinador Operativo',  'COORDINADOR',       NULL),
  ('sup.call',       'Supervisor Call Center', 'SUPERVISOR_CALL',   NULL),
  ('sup.tienda',     'Supervisor Tienda Bogota', 'SUPERVISOR_TIENDA', 'BOGOTA'),
  ('asesor.call1',   'Asesor Call Uno',        'ASESOR_CALL',       NULL),
  ('asesor.call2',   'Asesor Call Dos',        'ASESOR_CALL',       NULL),
  ('asesor.tienda1', 'Asesor Tienda Bogota',   'ASESOR_TIENDA',     'BOGOTA'),
  ('asesor.tienda2', 'Asesor Tienda Medellin', 'ASESOR_TIENDA',     'MEDELLIN')
) AS u (username, full_name, role, tienda_code)
ON CONFLICT (username) DO NOTHING;
