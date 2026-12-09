import type { Estado, Role } from '../api/types';

const TZ = 'America/Bogota';
const dateTimeFmt = new Intl.DateTimeFormat('es-CO', { timeZone: TZ, dateStyle: 'short', timeStyle: 'short' });

export function formatDateTime(iso: string | null | undefined): string {
  if (!iso) return '—';
  return dateTimeFmt.format(new Date(iso));
}

/** Duración legible: "45 s", "12 min", "3 h 05 min", "2 d 4 h". */
export function formatDuration(seconds: number | null | undefined): string {
  if (seconds == null || !Number.isFinite(seconds)) return '—';
  const s = Math.max(0, Math.round(seconds));
  if (s < 60) return `${s} s`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m} min`;
  const h = Math.floor(m / 60);
  if (h < 24) return `${h} h ${String(m % 60).padStart(2, '0')} min`;
  return `${Math.floor(h / 24)} d ${h % 24} h`;
}

/** Tiempo transcurrido desde una fecha: "hace 12 min". */
export function ago(iso: string | null | undefined, now: number = Date.now()): string {
  if (!iso) return '—';
  return `hace ${formatDuration((now - new Date(iso).getTime()) / 1000)}`;
}

export const ROLE_LABEL: Record<Role, string> = {
  ADMINISTRADOR: 'Administrador',
  COORDINADOR: 'Coordinador',
  SUPERVISOR_CALL: 'Supervisor Call',
  SUPERVISOR_TIENDA: 'Supervisor Tienda',
  ASESOR_CALL: 'Asesor Call Center',
  ASESOR_TIENDA: 'Asesor Tienda',
};

export const ESTADO_LABEL: Record<Estado, string> = {
  PENDIENTE: 'Pendiente',
  EN_GESTION: 'En gestión',
  GESTIONADO: 'Gestionado',
  RETOMAR: 'Por retomar',
};

export const ACCION_LABEL: Record<string, string> = {
  CREACION: 'Solicitud registrada',
  TOMA_MANUAL: 'Toma manual',
  TOMA_AUTOMATICA: 'Toma automática',
  RETOMA: 'Gestión retomada',
  ACTUALIZACION: 'Avance guardado',
  SEGUIMIENTO: 'Resultado con seguimiento',
  CIERRE: 'Gestión cerrada',
  REAPERTURA: 'Solicitud reabierta',
  LIBERACION_AUTOMATICA: 'Liberada por inactividad',
  DEVOLUCION: 'Devuelta por el asesor',
};

// El Administrador tiene acceso a todos los módulos. Deben coincidir con
// services/shared/auth/auth.go, que es donde se hace cumplir.
export const FORMULARIO_ROLES: Role[] = ['ASESOR_TIENDA', 'ADMINISTRADOR'];
export const GESTION_ROLES: Role[] = ['ASESOR_CALL', 'ADMINISTRADOR'];
export const SUPERVISION_ROLES: Role[] = ['ADMINISTRADOR', 'COORDINADOR', 'SUPERVISOR_CALL', 'SUPERVISOR_TIENDA'];
// Los catálogos afectan a toda la operación: los supervisores no los administran.
export const CATALOGOS_ROLES: Role[] = ['COORDINADOR', 'ADMINISTRADOR'];

export function homeFor(role: Role): string {
  if (role === 'ASESOR_TIENDA') return '/formulario';
  if (role === 'ASESOR_CALL') return '/gestion';
  return '/informes';
}
