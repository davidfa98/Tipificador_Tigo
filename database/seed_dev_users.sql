-- =============================================================================
-- USUARIOS DE PRUEBA — SOLO PARA DESARROLLO LOCAL. NO EJECUTAR EN PRODUCCIÓN.
--
-- En producción el primer Administrador se crea con las variables
-- BOOTSTRAP_ADMIN_USERNAME y BOOTSTRAP_ADMIN_PASSWORD de gateway-auth-service.
--
-- El usuario de ingreso es la cédula. Estas son cédulas inventadas.
-- Contraseña de todos los usuarios de prueba: Prueba2026*
--
-- Operación: aplica solo a Call Center. Hay un Supervisor Call y un Asesor Call
-- por cada operación (Tigo y Coltel). Los demás roles no tienen operación. Los
-- de tienda quedan limitados a la regional de su tienda.
--
-- Entidad de Call Center: los de la operación Tigo son de Emtelco y los de
-- Coltel son de ABAI, así cada solicitud le cae a un solo aliado. Hay además un
-- Supervisor Call de la entidad general (Tigo), que ve a los dos. Para ver la
-- cola compartida, crea un Asesor Call de ABAI en la operación Tigo.
--
-- Solo el Administrador, el Líder y el Back de Accesos administran usuarios.
--
-- No tienen correo: se guarda cifrado con DATA_ENCRYPTION_KEY y no se puede
-- escribir aquí. Para probar los avisos de la mesa de ayuda, pónselo a uno en
-- Usuarios > Editar.
-- =============================================================================

CREATE EXTENSION IF NOT EXISTS pgcrypto;

INSERT INTO users (username, password_hash, full_name, role, tienda_id, entidad_id, entidad_call_id,
                   is_active, must_change_password)
SELECT u.username, crypt('Prueba2026*', gen_salt('bf', 10)), u.full_name, u.role,
       (SELECT id FROM catalog_items WHERE catalog_type = 'TIENDA' AND code = u.tienda_code),
       (SELECT id FROM catalog_items WHERE catalog_type = 'OPERACION' AND code = u.entidad_code),
       (SELECT id FROM catalog_items WHERE catalog_type = 'ENTIDAD' AND code = u.entidad_call_code),
       u.is_active, FALSE
FROM (VALUES
  ('1000000001', 'Administrador General',    'ADMINISTRADOR',     NULL,       NULL,     NULL,      TRUE),
  ('1000000002', 'Líder Operativo',          'LIDER',             NULL,       NULL,     NULL,      TRUE),
  ('1000000003', 'Supervisor Call Tigo',     'SUPERVISOR_CALL',   NULL,       'TIGO',   'EMTELCO', TRUE),
  ('1000000004', 'Supervisor Tienda Bogota', 'SUPERVISOR_TIENDA', 'BOGOTA',   NULL,     NULL,      TRUE),
  ('1000000005', 'Asesor Call Uno',          'ASESOR_CALL',       NULL,       'COLTEL', 'ABAI',    TRUE),
  ('1000000006', 'Asesor Call Dos',          'ASESOR_CALL',       NULL,       'TIGO',   'EMTELCO', TRUE),
  ('1000000007', 'Asesor Tienda Bogota',     'ASESOR_TIENDA',     'BOGOTA',   NULL,     NULL,      TRUE),
  ('1000000008', 'Asesor Tienda Medellin',   'ASESOR_TIENDA',     'MEDELLIN', NULL,     NULL,      TRUE),
  ('1000000009', 'Supervisor Call Coltel',   'SUPERVISOR_CALL',   NULL,       'COLTEL', 'ABAI',    TRUE),
  ('1000000010', 'Back De Accesos',          'BACK',              NULL,       NULL,     NULL,      TRUE),
  ('1000000011', 'Supervisor Call General',  'SUPERVISOR_CALL',   NULL,       'TIGO',   'TIGO',    TRUE)
) AS u (username, full_name, role, tienda_code, entidad_code, entidad_call_code, is_active)
ON CONFLICT (username) DO NOTHING;

-- Una base local que ya tenía estos usuarios: se les pone su entidad de Call
-- Center, sin tocar a quien ya la tenga.
UPDATE users u
   SET entidad_call_id = (SELECT id FROM catalog_items WHERE catalog_type = 'ENTIDAD' AND code = v.entidad_call_code)
  FROM (VALUES
    ('1000000003', 'EMTELCO'), ('1000000005', 'ABAI'), ('1000000006', 'EMTELCO'), ('1000000009', 'ABAI')
  ) AS v (username, entidad_call_code)
 WHERE u.username = v.username AND u.entidad_call_id IS NULL;
