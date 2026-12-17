export type Role =
  | 'ADMINISTRADOR'
  | 'LIDER'
  | 'BACK'
  | 'SUPERVISOR_CALL'
  | 'SUPERVISOR_TIENDA'
  | 'ASESOR_CALL'
  | 'ASESOR_TIENDA';

export type Estado = 'PENDIENTE' | 'EN_GESTION' | 'GESTIONADO' | 'RETOMAR';

/** Módulos de la plataforma. Qué rol usa cada uno lo define la matriz de permisos. */
export type Module = 'FORMULARIO' | 'GESTION' | 'BUSQUEDA' | 'INFORMES' | 'USUARIOS' | 'CATALOGOS';

export interface Profile {
  id: number;
  username: string;
  full_name: string;
  role: Role;
  tienda_id: number | null;
  tienda: string | null;
  /** Regional del usuario: la de su tienda. Es el alcance de los roles de tienda. */
  regional_id: number | null;
  regional: string | null;
  /**
   * Entidad del usuario: la operación que atiende. Solo aplica a los roles de
   * Call Center. null es sin entidad (Mixto, si está activado).
   */
  entidad_id: number | null;
  entidad: string | null;
  /**
   * Entidad de Call Center a la que pertenece (ABAI, Emtelco, Tigo). Solo
   * aplica a los roles de Call Center. Si no es la general, el usuario solo ve
   * lo de su entidad.
   */
  entidad_call_id: number | null;
  entidad_call: string | null;
  /** true: su entidad de Call Center es la general y ve a todas las demás. */
  entidad_call_general: boolean;
  /** true: la entidad Mixto está activada en la configuración del servidor. */
  mixto_enabled: boolean;
  /** Umbrales del semáforo de antigüedad y meta del nivel de servicio. */
  semaforo?: SlaConfig;
  must_change_password: boolean;
  /**
   * Roles que puede crear y administrar en Usuarios: todos para el
   * Administrador, el Líder y el Back de Accesos; solo Asesor Call (de su
   * entidad) para el Supervisor Call.
   */
  creatable_roles: Role[];
  /** Módulos que la matriz de permisos vigente le da a su rol. */
  modules: Module[];
}

export interface Session {
  access_token: string;
  expires_at: string;
  idle_timeout_seconds: number;
  user: Profile;
  /** Códigos de respaldo recién creados al enrolar la verificación en dos pasos. Se muestran una sola vez. */
  backup_codes?: string[];
  /** Códigos de respaldo que le quedan a quien acaba de ingresar con uno. */
  backup_codes_remaining?: number;
}

/** Segundo paso del ingreso: lo que responde el servidor tras una contraseña correcta. */
export interface MfaChallenge {
  challenge: string;
  /** verify: pide el código de la app. enroll: primera vez, muestra el QR. */
  mode: 'verify' | 'enroll';
  expires_in: number;
  full_name: string;
  /** Solo al enrolar: QR (data URI), enlace otpauth y secreto en grupos de 4 para escribirlo a mano. */
  qr?: string;
  otpauth_url?: string;
  secret?: string;
  issuer?: string;
  account?: string;
}

export interface LoginResponse extends Partial<Session> {
  mfa_required?: boolean;
  mfa?: MfaChallenge;
}

/** Verificación en dos pasos de un rol (módulo Usuarios). */
export interface MfaRoleSetting {
  role: Role;
  required: boolean;
  /** Fija (la del Administrador). */
  locked: boolean;
  reason?: string;
}

export interface MfaUser {
  id: number;
  username: string;
  full_name: string;
  role: Role;
  is_active: boolean;
  enrolled_at: string | null;
  excluded: boolean;
  excluded_at: string | null;
  excluded_by: string | null;
  /** Se le pide la verificación al ingresar (por su rol y la lista de exclusión). */
  required: boolean;
  backup_codes_left: number;
}

export interface MfaUsersPage {
  users: MfaUser[];
  total: number;
  page: number;
  page_size: number;
}

export type MfaAccion =
  | 'ROL_ACTIVADO'
  | 'ROL_DESACTIVADO'
  | 'EXCLUSION_AGREGADA'
  | 'EXCLUSION_QUITADA'
  | 'REINICIO'
  | 'ENROLAMIENTO'
  | 'CODIGO_RESPALDO';

export interface MfaAuditEntry {
  id: number;
  accion: MfaAccion;
  role: Role | null;
  detalle: string | null;
  ip: string | null;
  created_at: string;
  actor_id: number;
  actor: string;
  actor_username: string;
  target_id: number | null;
  target: string | null;
  target_username: string | null;
}

export interface MfaAuditPage {
  items: MfaAuditEntry[];
  total: number;
  page: number;
  page_size: number;
}

export type CatalogType =
  | 'REGIONAL'
  | 'TIENDA'
  | 'OPERACION'
  | 'PRODUCTO'
  | 'TIPO_DOCUMENTO'
  | 'RESULTADO_GESTION'
  | 'MOTIVO_CANCELACION'
  | 'MOTIVO_ESCALAMIENTO'
  | 'ENTIDAD';

export interface CatalogItem {
  id: number;
  catalog_type: CatalogType;
  code: string;
  label: string;
  parent_id: number | null;
  validation_pattern: string | null;
  estado_resultante: 'GESTIONADO' | 'RETOMAR' | null;
  is_active: boolean;
  sort_order: number;
  /** Solo en ENTIDAD: la entidad ve a todas las demás (Tigo). */
  alcance_general: boolean;
}

export type Catalogs = Record<CatalogType, CatalogItem[]>;

export interface FormRules {
  phone_digits: number;
  name_min_length: number;
  name_max_length: number;
  default_document_pattern: string;
  observation_min_length: number;
  observation_max_length: number;
  /** Largo máximo del texto de «¿Cuál otro motivo?». */
  escalation_other_max_length: number;
  /** Código del motivo de escalamiento que pide escribir cuál. */
  escalation_other_code: string;
}

export interface Solicitud {
  id: number;
  regional_id: number;
  regional: string;
  tienda_id: number;
  tienda: string;
  operacion_id: number;
  operacion: string;
  producto_id: number;
  producto: string;
  nombre_cliente: string;
  tipo_documento_id: number;
  tipo_documento: string;
  numero_documento: string;
  numero_contacto_1: string;
  numero_contacto_2: string | null;
  numero_qr: string;
  estado_gestion: Estado;
  assigned_agent_id: number | null;
  assigned_agent: string | null;
  assigned_agent_active: boolean | null;
  /** Rol y entidad de quien la tiene asignada, para saber si aún la puede terminar. */
  assigned_agent_role: Role | null;
  assigned_agent_entidad_id: number | null;
  assigned_at: string | null;
  managed_at: string | null;
  resultado_id: number | null;
  resultado: string | null;
  motivo_id: number | null;
  motivo: string | null;
  /** Por qué la tienda escaló la solicitud. null en las anteriores al campo. */
  motivo_escalamiento_id: number | null;
  motivo_escalamiento: string | null;
  /** El texto de «¿Cuál otro motivo?», cuando el motivo es Otro motivo. */
  motivo_escalamiento_otro: string | null;
  /** Entidad de Call Center que tiene o cerró la gestión. null: sin tomar. */
  entidad_call_id: number | null;
  entidad_call: string | null;
  observaciones_gestion: string | null;
  created_by_user_id: number;
  created_by: string;
  created_at: string;
  updated_at: string;
  /** true: el nombre, el documento y los teléfonos llegan ocultos desde el servidor. */
  datos_ocultos: boolean;
}

export interface HistoryEntry {
  id: number;
  agent_id: number | null;
  agent: string | null;
  accion: string;
  estado_anterior: Estado | null;
  estado_nuevo: Estado;
  resultado: string | null;
  motivo: string | null;
  observacion: string | null;
  created_at: string;
}

export interface SolicitudDetail {
  solicitud: Solicitud;
  historial: HistoryEntry[];
}

export interface QueueSnapshot {
  total_pendientes: number;
  items: Solicitud[];
  /** Entidad de la cola que se muestra: la del asesor. null es todas. */
  entidad_id: number | null;
  entidad: string;
  /** Por qué la cola sale vacía: el asesor no tiene una entidad asignada. */
  aviso?: string;
}

export interface MineResponse {
  actual: Solicitud | null;
  historial: HistoryEntry[];
  por_retomar: Solicitud[];
  resumen_hoy: { cerradas: number; seguimientos: number; por_retomar: number };
  abandono_minutos: number;
  entidad_id: number | null;
  entidad: string;
  aviso?: string;
}

export interface AgentSummary {
  agent_id: number;
  full_name: string;
  entidad_id: number | null;
  entidad: string;
  cerradas_hoy: number;
  seguimientos_hoy: number;
  en_gestion: number;
  por_retomar: number;
}

export interface UserView {
  id: number;
  username: string;
  full_name: string;
  /** Correo registrado: ahí le llegan los avisos de la mesa de ayuda. null si aún no tiene. */
  email: string | null;
  role: Role;
  tienda_id: number | null;
  tienda: string | null;
  /** Regional de su tienda. */
  regional_id: number | null;
  regional: string | null;
  /** Entidad: la operación que atiende, en los roles de Call Center. null es sin entidad. */
  entidad_id: number | null;
  entidad: string | null;
  /** Entidad de Call Center (ABAI, Emtelco, Tigo), en los roles de Call Center. */
  entidad_call_id: number | null;
  entidad_call: string | null;
  is_active: boolean;
  must_change_password: boolean;
  locked: boolean;
  last_login_at: string | null;
  created_at: string;
}

/** Una página del listado de usuarios, ya filtrada y ordenada por el servidor. */
export interface UsersPage {
  users: UserView[];
  total: number;
  page: number;
  page_size: number;
}

/** Umbrales del semáforo (minutos desde la radicación) y del nivel de servicio. */
export interface SlaConfig {
  verde_min: number;
  ambar_min: number;
  nivel_servicio_min: number;
  meta_pct: number;
}

/** Tiempos y nivel de servicio de un periodo. */
export interface PeriodStats {
  radicadas: number;
  gestionadas: number;
  espera_segundos: number | null;
  gestion_segundos: number | null;
  atencion_segundos: number | null;
  nivel_servicio_a_tiempo: number;
  nivel_servicio_total: number;
}

export interface Dashboard {
  range: string;
  desde: string;
  /** Fin del rango (excluido) en un rango de fechas; null es hasta ahora. */
  hasta: string | null;
  producto_id: number | null;
  producto: string | null;
  sla: SlaConfig;
  periodo: PeriodStats;
  periodo_anterior: PeriodStats;
  /** Cola pendiente en tramos de 15 minutos; hasta_min null es el último. */
  antiguedad: { desde_min: number; hasta_min: number | null; cantidad: number }[];
  /** Pendientes más antiguas, para el semáforo. */
  cola_semaforo: { id: number; tienda: string; producto: string; entidad: string; created_at: string }[];
  /** Radicadas y gestionadas por hora del día (0 a 23). */
  por_hora: { hora: number; radicadas: number; gestionadas: number }[];
  por_motivo: { resultado: string; cantidad: number }[];
  generado_en: string;
  /** Alcance de quien consulta, si es un rol de tienda: su tienda o su regional. */
  tienda_scope_id: number | null;
  regional_scope_id: number | null;
  /** Filtro por entidad aplicado. null: todas las entidades. */
  entidad_id: number | null;
  entidad: string | null;
  /** true: quien consulta está limitado a esa entidad y no puede cambiar el filtro. */
  entidad_fija: boolean;
  /** Filtro por entidad de Call Center aplicado. null: todas. */
  entidad_call_id: number | null;
  entidad_call: string | null;
  /** true: quien consulta es de un aliado y solo ve su entidad de Call Center. */
  entidad_call_fija: boolean;
  /** Filtro por motivo de escalamiento aplicado. null: todos. */
  motivo_escalamiento_id: number | null;
  motivo_escalamiento: string | null;
  /** Radicadas del periodo por motivo de escalamiento. No depende del filtro por motivo. */
  por_motivo_escalamiento: { id: number; motivo: string; cantidad: number }[];
  mixto_enabled: boolean;
  /** Cola de cada entidad. No depende del filtro; con la entidad fija, solo esa. */
  cola_por_entidad: {
    entidad_id: number;
    entidad: string;
    pendientes: number;
    en_gestion: number;
    por_retomar: number;
    pendiente_mas_antigua: string | null;
    asesores: number;
  }[];
  asesores_mixto: number;
  general: {
    pendientes: number;
    en_gestion: number;
    por_retomar: number;
    pendiente_mas_antigua: string | null;
    creadas_en_rango: number;
    gestionadas_en_rango: number;
    promedio_cierre_segundos: number | null;
  };
  por_resultado: { resultado: string; cantidad: number }[];
  agentes: {
    agent_id: number;
    full_name: string;
    is_active: boolean;
    entidad_id: number | null;
    entidad: string;
    /** Entidad de Call Center del asesor. */
    entidad_call: string | null;
    cerradas: number;
    seguimientos: number;
    tomadas: number;
    en_gestion: number;
    por_retomar: number;
    promedio_gestion_segundos: number | null;
    tomas_a_tiempo: number;
    tomas_nuevas: number;
  }[];
  tiendas: {
    tienda_id: number;
    tienda: string;
    regional: string | null;
    creadas: number;
    pendientes: number;
    en_gestion: number;
    por_retomar: number;
    gestionadas: number;
  }[];
  asesores_tienda: {
    user_id: number;
    full_name: string;
    tienda: string | null;
    creadas: number;
    gestionadas: number;
  }[];
}

/** Matriz de roles contra módulos, con las casillas que no se pueden cambiar. */
export interface PermissionsView {
  roles: Role[];
  modules: Module[];
  matrix: Record<Role, Record<Module, boolean>>;
  locked: Partial<Record<Role, Partial<Record<Module, { allowed: boolean; reason: string }>>>>;
  /** Solo en la respuesta de guardar: cuántas casillas cambiaron. */
  changes?: number;
}

export interface PermissionAuditEntry {
  id: number;
  changed_by_user_id: number;
  changed_by: string;
  role: Role;
  module: Module;
  allowed_before: boolean;
  allowed_after: boolean;
  created_at: string;
}

export interface PermissionAuditPage {
  items: PermissionAuditEntry[];
  total: number;
  page: number;
  page_size: number;
}

/** Configuración pública de la pantalla de ingreso. */
export interface AuthConfig {
  /** Llave pública de Cloudflare Turnstile. null: sin verificación anti-bot. */
  turnstile_site_key: string | null;
}

/** Causa por la que alguien pide soporte desde la pantalla de ingreso. */
export interface HelpDeskReason {
  code: string;
  label: string;
  /** Consejo que puede resolver el problema sin enviar el caso. */
  ayuda?: string;
  /** La causa no se entiende sin una descripción. */
  detalle_obligatorio: boolean;
}

/** Lo que ofrece el formulario de la mesa de ayuda (ruta pública). */
export interface HelpDeskOptions {
  motivos: HelpDeskReason[];
  detalle_min: number;
  detalle_max: number;
}

export type HelpDeskEstado = 'ABIERTO' | 'EN_PROCESO' | 'RESUELTO' | 'DESCARTADO';

/**
 * La cuenta de la cédula de un caso. Si quien atiende no la administra, solo
 * trae el rol y administrable en false.
 */
export interface HelpDeskAccount {
  administrable: boolean;
  role: Role;
  id?: number;
  full_name?: string;
  tienda?: string;
  regional?: string;
  entidad?: string;
  is_active?: boolean;
  locked?: boolean;
  must_change_password?: boolean;
  mfa_required?: boolean;
  mfa_enrolled?: boolean;
  last_login_at?: string;
}

/** Un caso de la mesa de ayuda, como lo ve quien lo atiende. */
export interface HelpDeskCase {
  id: number;
  motivo: string;
  motivo_label: string;
  cedula: string;
  nombre: string;
  telefono: string;
  /** Correo para los avisos. Los casos de antes de los avisos no lo tienen. */
  correo: string | null;
  detalle: string | null;
  estado: HelpDeskEstado;
  reintentos: number;
  ultimo_intento_at: string | null;
  created_at: string;
  atendido_por_id: number | null;
  atendido_por: string | null;
  atendido_at: string | null;
  nota: string | null;
  /** La cuenta de esa cédula, o null si no hay ninguna. */
  cuenta: HelpDeskAccount | null;
  /** Los avisos por correo del caso, del más antiguo al más reciente. */
  avisos: HelpDeskNotice[];
}

/** Un aviso por correo de un caso: el de recibido o el de cierre. */
export interface HelpDeskNotice {
  tipo: 'RECIBIDO' | 'CERRADO';
  estado: 'PENDIENTE' | 'ENVIADO' | 'FALLIDO' | 'OMITIDO';
  enviado_at: string | null;
  /** Por qué falló o no se envió. */
  error: string | null;
}

/** Una página de la bandeja de la mesa de ayuda. */
export interface HelpDeskTray {
  casos: HelpDeskCase[];
  total: number;
  /** Casos abiertos o en proceso, en total. */
  abiertos: number;
  estado: 'abiertos' | 'cerrados';
  page: number;
  page_size: number;
  /** Los avisos por correo se están enviando (hay proveedor configurado). */
  correo_activo: boolean;
}

/** Respuesta al pedir el enlace para crear una contraseña nueva. Siempre la misma. */
export interface PasswordForgotResponse {
  message: string;
}

/** Un enlace de contraseña vigente. */
export interface PasswordResetLink {
  valid: boolean;
  /** Hay que dar además el código de la app de verificación. */
  mfa_required: boolean;
  expires_at: string;
}

export interface PasswordResetResponse {
  message: string;
  /** La cuenta estaba bloqueada y quedó desbloqueada. */
  unlocked: boolean;
}
