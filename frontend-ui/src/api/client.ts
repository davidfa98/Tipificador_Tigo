import type { Session } from './types';

// Cliente HTTP único. El token de acceso vive solo en memoria; la sesión se
// renueva con una cookie HttpOnly que JavaScript no puede leer.

export class ApiError extends Error {
  status: number;
  code: string;
  fields: Record<string, string>;
  data: Record<string, unknown>;

  constructor(status: number, code: string, message: string, fields?: Record<string, string>, data?: Record<string, unknown>) {
    super(message);
    this.status = status;
    this.code = code;
    this.fields = fields ?? {};
    this.data = data ?? {};
  }
}

let accessToken: string | null = null;
let refreshing: Promise<Session | null> | null = null;
let onSessionLost: (() => void) | null = null;
let onSessionRefreshed: ((session: Session) => void) | null = null;
let lastPermissionRefresh = 0;

export function setAccessToken(token: string | null) {
  accessToken = token;
}

export function setSessionLostHandler(handler: (() => void) | null) {
  onSessionLost = handler;
}

/**
 * Se llama cada vez que la sesión se renueva. La sesión renovada trae el perfil
 * al día: los módulos que la matriz de permisos le da al rol y la entidad del
 * usuario, que un administrador o un supervisor pueden haber cambiado.
 */
export function setSessionRefreshedHandler(handler: ((session: Session) => void) | null) {
  onSessionRefreshed = handler;
}

async function send(method: string, path: string, body?: unknown): Promise<Response> {
  const headers: Record<string, string> = { 'X-TT-Client': 'web' };
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  if (accessToken) headers.Authorization = `Bearer ${accessToken}`;
  try {
    return await fetch(path, {
      method,
      headers,
      credentials: 'same-origin',
      body: body !== undefined ? JSON.stringify(body) : undefined,
    });
  } catch {
    throw new ApiError(0, 'network_error', 'No hay conexión con el servidor. Revisa tu red e intenta de nuevo.');
  }
}

async function parse<T>(res: Response): Promise<T> {
  if (res.status === 204) return undefined as T;
  let payload: unknown = null;
  try {
    payload = await res.json();
  } catch {
    payload = null;
  }
  if (res.ok) return payload as T;
  const err = (payload as { error?: Record<string, unknown> } | null)?.error ?? {};
  throw new ApiError(
    res.status,
    typeof err.code === 'string' ? err.code : 'error',
    typeof err.message === 'string' ? err.message : 'Ocurrió un error. Intenta de nuevo.',
    (err.fields as Record<string, string> | undefined) ?? {},
    err,
  );
}

/** Renueva el token con la cookie de sesión. Varias llamadas simultáneas comparten una sola renovación. */
export function refreshSession(): Promise<Session | null> {
  if (!refreshing) {
    refreshing = (async () => {
      try {
        const res = await send('POST', '/api/auth/refresh');
        if (!res.ok) return null;
        const session = (await res.json()) as Session;
        accessToken = session.access_token;
        onSessionRefreshed?.(session);
        return session;
      } catch {
        return null;
      } finally {
        refreshing = null;
      }
    })();
  }
  return refreshing;
}

export async function api<T>(method: string, path: string, body?: unknown): Promise<T> {
  let res = await send(method, path, body);
  // El ingreso (incluido el segundo paso de la verificación) no tiene sesión que renovar.
  const isAuthCall = path === '/api/auth/login' || path === '/api/auth/refresh' || path.startsWith('/api/auth/mfa/');
  if (res.status === 401 && !isAuthCall) {
    const session = await refreshSession();
    if (!session) {
      onSessionLost?.();
      throw new ApiError(401, 'session_expired', 'Tu sesión venció. Inicia sesión de nuevo.');
    }
    res = await send(method, path, body);
  }
  // 403: el servidor ya no le permite esto al rol (por ejemplo, el
  // Administrador acaba de quitarle el módulo). Se pide el perfil al día para
  // que el menú y las rutas reflejen los permisos vigentes.
  if (res.status === 403 && !isAuthCall && Date.now() - lastPermissionRefresh > 5000) {
    lastPermissionRefresh = Date.now();
    void refreshSession();
  }
  return parse<T>(res);
}

export const get = <T>(path: string) => api<T>('GET', path);
export const post = <T>(path: string, body?: unknown) => api<T>('POST', path, body);
export const patch = <T>(path: string, body?: unknown) => api<T>('PATCH', path, body);
export const put = <T>(path: string, body?: unknown) => api<T>('PUT', path, body);
export const del = <T>(path: string) => api<T>('DELETE', path);

export function errorMessage(e: unknown): string {
  return e instanceof ApiError ? e.message : 'Ocurrió un error inesperado. Intenta de nuevo.';
}
