import type { Estado, Module, Profile, Role } from '../api/types';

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
  LIDER: 'Líder',
  BACK: 'Back de Accesos',
  SUPERVISOR_CALL: 'Supervisor Call',
  SUPERVISOR_TIENDA: 'Supervisor Tienda',
  ASESOR_CALL: 'Asesor Call Center',
  ASESOR_TIENDA: 'Asesor Tienda',
};

/**
 * Nombre visible de un rol. El rol Líder antes se llamaba Coordinador: un
 * registro antiguo que aún traiga COORDINADOR se muestra como Líder.
 */
export function roleLabel(role: string | null | undefined): string {
  if (!role) return '—';
  if (role === 'COORDINADOR') return ROLE_LABEL.LIDER;
  return ROLE_LABEL[role as Role] ?? role;
}

/** Roles que administran la verificación en dos pasos (en el módulo Usuarios). */
export function managesMfa(role: Role): boolean {
  return role === 'ADMINISTRADOR' || role === 'LIDER';
}

export const MFA_ACCION_LABEL: Record<string, string> = {
  ROL_ACTIVADO: 'Exigida para el rol',
  ROL_DESACTIVADO: 'Ya no se exige para el rol',
  EXCLUSION_AGREGADA: 'Agregado a la lista de exclusión',
  EXCLUSION_QUITADA: 'Quitado de la lista de exclusión',
  REINICIO: 'Verificación reiniciada',
  ENROLAMIENTO: 'Celular enrolado',
  CODIGO_RESPALDO: 'Ingreso con código de respaldo',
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

export const MODULE_LABEL: Record<Module, string> = {
  FORMULARIO: 'Formulario',
  GESTION: 'Gestión',
  BUSQUEDA: 'Búsqueda',
  INFORMES: 'Informes',
  USUARIOS: 'Usuarios',
  CATALOGOS: 'Catálogos',
};

export const MODULE_PATH: Record<Module, string> = {
  FORMULARIO: '/formulario',
  GESTION: '/gestion',
  BUSQUEDA: '/busqueda',
  INFORMES: '/informes',
  USUARIOS: '/usuarios',
  CATALOGOS: '/catalogos',
};

/** La entidad solo aplica a los roles de Call Center. */
export function usesEntidad(role: Role): boolean {
  return role === 'ASESOR_CALL' || role === 'SUPERVISOR_CALL';
}

/**
 * Nombre de la operación (Tigo, Coltel) que atiende un usuario de Call Center.
 * Sin operación es Mixto (atiende todas) solo si Mixto está activado; si no,
 * está pendiente de asignar.
 */
export function entidadLabel(entidad: string | null | undefined, mixtoEnabled = false): string {
  return entidad || (mixtoEnabled ? 'Mixto' : 'Sin operación');
}

// Qué módulos usa cada rol lo define la matriz de permisos que configura el
// Administrador; llega en el perfil (user.modules) y el backend la hace cumplir
// en cada petición. Aquí solo se decide a qué pantalla entra primero cada rol.
const HOME_ORDER: Module[] = ['FORMULARIO', 'GESTION', 'INFORMES', 'BUSQUEDA', 'USUARIOS', 'CATALOGOS'];

export function homeFor(user: Pick<Profile, 'role' | 'modules'>): string {
  const has = (m: Module) => user.modules.includes(m);
  if (user.role === 'ASESOR_TIENDA' && has('FORMULARIO')) return MODULE_PATH.FORMULARIO;
  if (user.role === 'ASESOR_CALL' && has('GESTION')) return MODULE_PATH.GESTION;
  if (user.role !== 'ASESOR_TIENDA' && user.role !== 'ASESOR_CALL' && has('INFORMES')) return MODULE_PATH.INFORMES;
  const first = HOME_ORDER.find(has);
  return first ? MODULE_PATH[first] : '/sin-modulos';
}

/**
 * Ve todas las entidades de Call Center (ABAI, Emtelco y las demás) y puede
 * filtrar por ellas: el Administrador, el Líder y quien pertenece a la entidad
 * general. Un aliado solo ve la suya; el servidor aplica lo mismo.
 */
export function seesAllCallEntities(user: Pick<Profile, 'role' | 'entidad_call_general'>): boolean {
  return user.role === 'ADMINISTRADOR' || user.role === 'LIDER' || (usesEntidad(user.role) && user.entidad_call_general);
}
