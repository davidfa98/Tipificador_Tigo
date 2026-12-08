package main

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

// ensureHistorialActions deja la restricción de acciones de gestion_historial
// con la acción DEVOLUCION (devolver una gestión a la cola). Es la misma
// sentencia idempotente de database/schema.sql: en una base ya actualizada no
// cambia nada. Evita tener que ejecutar SQL a mano al desplegar esta versión.
func ensureHistorialActions(ctx context.Context, pool *pgxpool.Pool) error {
	_, err := pool.Exec(ctx, `
DO $$
BEGIN
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conname = 'gestion_historial_accion_chk'
       AND conrelid = 'gestion_historial'::regclass
       AND pg_get_constraintdef(oid) LIKE '%DEVOLUCION%') THEN
    ALTER TABLE gestion_historial DROP CONSTRAINT IF EXISTS gestion_historial_accion_chk;
    ALTER TABLE gestion_historial ADD CONSTRAINT gestion_historial_accion_chk CHECK (accion IN (
      'CREACION', 'TOMA_MANUAL', 'TOMA_AUTOMATICA', 'RETOMA', 'ACTUALIZACION',
      'SEGUIMIENTO', 'CIERRE', 'REAPERTURA', 'LIBERACION_AUTOMATICA', 'DEVOLUCION'));
  END IF;
END
$$`)
	return err
}
