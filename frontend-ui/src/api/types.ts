export type Role =
  | 'ADMINISTRADOR'
  | 'COORDINADOR'
  | 'SUPERVISOR_CALL'
  | 'SUPERVISOR_TIENDA'
  | 'ASESOR_CALL'
  | 'ASESOR_TIENDA';

export type Estado = 'PENDIENTE' | 'EN_GESTION' | 'GESTIONADO' | 'RETOMAR';

export interface Profile {
  id: number;
  username: string;
  full_name: string;
  role: Role;
  tienda_id: number | null;
  tienda: string | null;
  regional_id: number | null;
  must_change_password: boolean;
  /** Usuario creado antes del ingreso con cédula: debe registrarla una vez. */
  must_set_cedula: boolean;
  creatable_roles: Role[];
}

export interface Session {
  access_token: string;
  expires_at: string;
  idle_timeout_seconds: number;
  user: Profile;
}

export type CatalogType =
  | 'REGIONAL'
  | 'TIENDA'
  | 'OPERACION'
  | 'PRODUCTO'
  | 'TIPO_DOCUMENTO'
  | 'RESULTADO_GESTION'
  | 'MOTIVO_CANCELACION';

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
}

export type Catalogs = Record<CatalogType, CatalogItem[]>;

export interface FormRules {
  phone_digits: number;
  name_min_length: number;
  name_max_length: number;
  default_document_pattern: string;
  observation_min_length: number;
  observation_max_length: number;
  habeas_data: { id: number; version: string; title: string; body: string } | null;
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
  assigned_at: string | null;
  managed_at: string | null;
  resultado_id: number | null;
  resultado: string | null;
  motivo_id: number | null;
  motivo: string | null;
  observaciones_gestion: string | null;
  created_by_user_id: number;
  created_by: string;
  created_at: string;
  updated_at: string;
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
}

export interface MineResponse {
  actual: Solicitud | null;
  historial: HistoryEntry[];
  por_retomar: Solicitud[];
  resumen_hoy: { cerradas: number; seguimientos: number; por_retomar: number };
  abandono_minutos: number;
}

export interface AgentSummary {
  agent_id: number;
  full_name: string;
  username: string;
  cerradas_hoy: number;
  seguimientos_hoy: number;
  en_gestion: number;
  por_retomar: number;
}

export interface UserView {
  id: number;
  username: string;
  full_name: string;
  role: Role;
  tienda_id: number | null;
  tienda: string | null;
  is_active: boolean;
  must_change_password: boolean;
  locked: boolean;
  last_login_at: string | null;
  created_at: string;
}

export interface Dashboard {
  range: string;
  desde: string;
  generado_en: string;
  tienda_scope_id: number | null;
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
    cerradas: number;
    seguimientos: number;
    tomadas: number;
    en_gestion: number;
    por_retomar: number;
    promedio_gestion_segundos: number | null;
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
