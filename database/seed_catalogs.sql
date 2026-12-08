-- =============================================================================
-- Catálogos iniciales y aviso de tratamiento de datos.
-- Idempotente: no duplica ni pisa valores que ya existan.
--
-- Los resultados y motivos de gestión son SIMULADOS. Cuando el cliente entregue
-- la lista final, ajústalos aquí o desde el módulo Catálogos de la plataforma.
-- =============================================================================

INSERT INTO catalog_items (catalog_type, code, label, sort_order) VALUES
  ('REGIONAL', 'SUR',    'Sur',    10),
  ('REGIONAL', 'BOGOTA', 'Bogota', 20),
  ('REGIONAL', 'NORTE',  'Norte',  30),
  ('OPERACION', 'TIGO',   'Tigo',   10),
  ('OPERACION', 'COLTEL', 'Coltel', 20),
  ('PRODUCTO', 'HOGAR',  'Hogar',  10),
  ('PRODUCTO', 'MOBILE', 'Mobile', 20),
  ('MOTIVO_CANCELACION', 'PRECIO',          'Precio o tarifa alta',           10),
  ('MOTIVO_CANCELACION', 'FALLAS_SERVICIO', 'Fallas en el servicio',          20),
  ('MOTIVO_CANCELACION', 'CAMBIO_OPERADOR', 'Cambio de operador',             30),
  ('MOTIVO_CANCELACION', 'TRASLADO',        'Traslado sin cobertura',         40),
  ('MOTIVO_CANCELACION', 'ATENCION',        'Inconformidad con la atencion',  50),
  ('MOTIVO_CANCELACION', 'ECONOMICO',       'Situacion economica',            60),
  ('MOTIVO_CANCELACION', 'OTRO',            'Otro',                           99)
ON CONFLICT (catalog_type, code) DO NOTHING;

-- Tiendas con su regional. La relación es simulada; ajústala según la operación.
INSERT INTO catalog_items (catalog_type, code, label, sort_order, parent_id)
SELECT 'TIENDA', t.code, t.label, t.sort_order, r.id
FROM (VALUES
  ('BOGOTA',   'Bogota',   10, 'BOGOTA'),
  ('IBAGUE',   'Ibague',   20, 'SUR'),
  ('MEDELLIN', 'Medellin', 30, 'NORTE')
) AS t (code, label, sort_order, regional_code)
JOIN catalog_items r ON r.catalog_type = 'REGIONAL' AND r.code = t.regional_code
ON CONFLICT (catalog_type, code) DO NOTHING;

-- Tipos de documento con su regla básica de validación.
INSERT INTO catalog_items (catalog_type, code, label, sort_order, validation_pattern) VALUES
  ('TIPO_DOCUMENTO', 'CC', 'Cedula Ciudadania', 10, '^[0-9]{6,10}$'),
  ('TIPO_DOCUMENTO', 'CE', 'Extranjeria',       20, '^[A-Z0-9]{5,10}$')
ON CONFLICT (catalog_type, code) DO NOTHING;

-- Resultados de gestión. estado_resultante define si la solicitud se cierra
-- (GESTIONADO) o queda pendiente de una gestión adicional (RETOMAR).
INSERT INTO catalog_items (catalog_type, code, label, sort_order, estado_resultante) VALUES
  ('RESULTADO_GESTION', 'CANCELADO',       'Cancelacion efectiva',        10, 'GESTIONADO'),
  ('RESULTADO_GESTION', 'RETENIDO',        'Cliente retenido',            20, 'GESTIONADO'),
  ('RESULTADO_GESTION', 'DESISTE',         'Cliente desiste de cancelar', 30, 'GESTIONADO'),
  ('RESULTADO_GESTION', 'NUMERO_ERRADO',   'Numero errado',               40, 'GESTIONADO'),
  ('RESULTADO_GESTION', 'NO_CONTESTA',     'No contesta',                 50, 'RETOMAR'),
  ('RESULTADO_GESTION', 'VOLVER_A_LLAMAR', 'Volver a llamar',             60, 'RETOMAR')
ON CONFLICT (catalog_type, code) DO NOTHING;

-- Aviso de tratamiento de datos personales. TEXTO PROVISIONAL: reemplázalo por
-- el texto legal oficial creando una nueva versión y desactivando la anterior.
INSERT INTO legal_notices (code, version, title, body) VALUES (
  'HABEAS_DATA', '1.0-provisional',
  'Autorización de tratamiento de datos personales',
  'En cumplimiento de la Ley 1581 de 2012 y el Decreto 1377 de 2013, el titular autoriza de manera previa, expresa e informada el tratamiento de sus datos personales (nombre, documento de identidad y números de contacto) con la finalidad exclusiva de gestionar su solicitud de cancelación o retención de servicios, contactarlo para dicha gestión y conservar la trazabilidad de la atención. El titular puede conocer, actualizar, rectificar y solicitar la supresión de sus datos, así como revocar esta autorización, a través de los canales oficiales de atención del responsable del tratamiento.'
) ON CONFLICT (code, version) DO NOTHING;
