import type { SlaConfig } from '../api/types';

/** Valores por defecto: los mismos del servidor (SLA_VERDE_MIN y SLA_AMBAR_MIN). */
export const SLA_DEFAULT: SlaConfig = { verde_min: 30, ambar_min: 60, nivel_servicio_min: 30, meta_pct: 80 };

export type Luz = 'verde' | 'ambar' | 'rojo';

/** Color del semáforo según los minutos desde la radicación. */
export function luzDe(minutos: number, sla: SlaConfig = SLA_DEFAULT): Luz {
  if (minutos < sla.verde_min) return 'verde';
  if (minutos <= sla.ambar_min) return 'ambar';
  return 'rojo';
}

/** Minutos enteros desde una fecha. */
export function minutosDesde(iso: string, now: number = Date.now()): number {
  return Math.max(0, Math.floor((now - new Date(iso).getTime()) / 60000));
}

export const LUZ_LABEL: Record<Luz, string> = { verde: 'A tiempo', ambar: 'En riesgo', rojo: 'Atrasada' };
