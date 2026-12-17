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
  // Al salir de la sesión no queda en memoria ninguna lectura del usuario.
  if (token === null) revalidated.clear();
}

export function setSessionLostHandler(handler: (() => void) | null) {
  onSessionLost = handler;
}

/**
 * Se llama cada vez que la sesión se renueva. La sesión renovada trae el perfil
 * al día: los módulos que la matriz de permisos le da al rol y la entidad del
 * usuario, que quien administra los accesos puede haber cambiado.
 */
export function setSessionRefreshedHandler(handler: ((session: Session) => void) | null) {
  onSessionRefreshed = handler;
}

async function send(method: string, path: string, body?: unknown, extra?: Record<string, string>): Promise<Response> {
  const headers: Record<string, string> = { 'X-TT-Client': 'web', ...extra };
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

/**
 * Suelta una respuesta que no se va a leer. Sin esto el navegador deja la
 * conexión y el cuerpo retenidos hasta que pase el recolector de memoria.
 */
function discard(res: Response) {
  void res.body?.cancel().catch(() => undefined);
}

/** Renueva el token con la cookie de sesión. Varias llamadas simultáneas comparten una sola renovación. */
export function refreshSession(): Promise<Session | null> {
  if (!refreshing) {
    refreshing = (async () => {
      try {
        const res = await send('POST', '/api/auth/refresh');
        if (!res.ok) {
          discard(res);
          return null;
        }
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

/** Hace la petición y, si el token venció, renueva la sesión y la repite una vez. */
async function request(method: string, path: string, body?: unknown, extra?: Record<string, string>): Promise<Response> {
  let res = await send(method, path, body, extra);
  // El ingreso (incluido el segundo paso de la verificación) no tiene sesión que renovar.
  // Tampoco la autogestión de contraseña, que se usa sin sesión.
  const isAuthCall =
    path === '/api/auth/login' ||
    path === '/api/auth/refresh' ||
    path.startsWith('/api/auth/mfa/') ||
    path.startsWith('/api/auth/password/');
  if (res.status === 401 && !isAuthCall) {
    discard(res);
    const session = await refreshSession();
    if (!session) {
      onSessionLost?.();
      throw new ApiError(401, 'session_expired', 'Tu sesión venció. Inicia sesión de nuevo.');
    }
    res = await send(method, path, body, extra);
  }
  // 403: el servidor ya no le permite esto al rol (por ejemplo, el
  // Administrador acaba de quitarle el módulo). Se pide el perfil al día para
  // que el menú y las rutas reflejen los permisos vigentes.
  if (res.status === 403 && !isAuthCall && Date.now() - lastPermissionRefresh > 5000) {
    lastPermissionRefresh = Date.now();
    void refreshSession();
  }
  return res;
}

export async function api<T>(method: string, path: string, body?: unknown): Promise<T> {
  return parse<T>(await request(method, path, body));
}

// Lecturas que la interfaz consulta una y otra vez (la cola, los informes, los
// catálogos). Se guarda la última respuesta de cada una con su ETag y se le
// pregunta al servidor si cambió: si no, responde 304 sin cuerpo y se
// devuelve el mismo objeto de antes, así que React no vuelve a pintar nada.
// Vive solo en memoria y se borra al salir de la sesión.
const revalidated = new Map<string, { etag: string; data: unknown }>();
const MAX_REVALIDATED = 24;

/** GET que no vuelve a descargar ni a pintar lo que no cambió. */
export async function getRevalidated<T>(path: string): Promise<T> {
  const known = revalidated.get(path);
  const res = await request('GET', path, undefined, known ? { 'If-None-Match': known.etag } : undefined);
  if (res.status === 304 && known) return known.data as T;
  const data = await parse<T>(res);
  const etag = res.headers.get('ETag');
  if (etag) {
    revalidated.delete(path);
    if (revalidated.size >= MAX_REVALIDATED) {
      const oldest = revalidated.keys().next().value;
      if (oldest !== undefined) revalidated.delete(oldest);
    }
    revalidated.set(path, { etag, data });
  }
  return data;
}

/**
 * Lo último que getRevalidated guardó de esa lectura en esta sesión, sin pedir
 * nada al servidor. Sirve para pintar de una vez lo que cambia muy poco (los
 * catálogos) mientras se confirma con el servidor que sigue igual.
 */
export function peekRevalidated<T>(path: string): T | undefined {
  return revalidated.get(path)?.data as T | undefined;
}

export const get = <T>(path: string) => api<T>('GET', path);
export const post = <T>(path: string, body?: unknown) => api<T>('POST', path, body);
export const patch = <T>(path: string, body?: unknown) => api<T>('PATCH', path, body);
export const put = <T>(path: string, body?: unknown) => api<T>('PUT', path, body);
export const del = <T>(path: string) => api<T>('DELETE', path);

export function errorMessage(e: unknown): string {
  return e instanceof ApiError ? e.message : 'Ocurrió un error inesperado. Intenta de nuevo.';
}
