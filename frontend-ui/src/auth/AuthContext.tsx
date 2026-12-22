import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { ApiError, post, refreshSession, setAccessToken, setSessionLostHandler, setSessionRefreshedHandler } from '../api/client';
import type { Profile, Session } from '../api/types';

type Status = 'loading' | 'anonymous' | 'authenticated';

interface AuthState {
  status: Status;
  user: Profile | null;
  /** Mensaje para la pantalla de login (por ejemplo, sesión cerrada por inactividad). */
  notice: string | null;
  /**
   * Ingreso con la cédula y la contraseña: abre la sesión. turnstileToken es
   * el resultado de la verificación anti-bot, cuando está activa.
   */
  login: (username: string, password: string, turnstileToken?: string) => Promise<void>;
  logout: (notice?: string) => Promise<void>;
  /** Aplica una sesión renovada (por ejemplo, tras cambiar la contraseña). */
  applySession: (session: Session) => void;
}

const AuthContext = createContext<AuthState | null>(null);

const ACTIVITY_EVENTS = ['mousedown', 'keydown', 'touchstart', 'scroll'] as const;

export function AuthProvider({ children }: { children: ReactNode }) {
  const [status, setStatus] = useState<Status>('loading');
  const [user, setUser] = useState<Profile | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const idleSeconds = useRef(1800);
  const lastActivity = useRef(Date.now());

  const applySession = useCallback((session: Session) => {
    setAccessToken(session.access_token);
    idleSeconds.current = session.idle_timeout_seconds || 1800;
    lastActivity.current = Date.now();
    setUser(session.user);
    setStatus('authenticated');
  }, []);

  const clear = useCallback((message?: string) => {
    setAccessToken(null);
    setUser(null);
    setStatus('anonymous');
    setNotice(message ?? null);
  }, []);

  // Al cargar la página se intenta recuperar la sesión con la cookie.
  useEffect(() => {
    let cancelled = false;
    refreshSession().then((session) => {
      if (cancelled) return;
      if (session) applySession(session);
      else setStatus('anonymous');
    });
    return () => {
      cancelled = true;
    };
  }, [applySession]);

  useEffect(() => {
    setSessionLostHandler(() => clear('Tu sesión venció. Inicia sesión de nuevo.'));
    return () => setSessionLostHandler(null);
  }, [clear]);

  // Cada renovación de la sesión trae el perfil al día: si cambiaron los
  // permisos del rol o la entidad del usuario, el menú y las pantallas se
  // actualizan sin volver a iniciar sesión.
  useEffect(() => {
    setSessionRefreshedHandler((session) => {
      idleSeconds.current = session.idle_timeout_seconds || 1800;
      setUser((prev) => (prev && sameProfile(prev, session.user) ? prev : session.user));
      setStatus('authenticated');
    });
    return () => setSessionRefreshedHandler(null);
  }, []);

  const login = useCallback(
    async (username: string, password: string, turnstileToken?: string) => {
      const res = await post<Partial<Session>>('/api/auth/login', {
        username,
        password,
        ...(turnstileToken ? { turnstile_token: turnstileToken } : {}),
      });
      // Mientras termina una actualización de la plataforma puede responder
      // una copia anterior del servidor, que no entrega la sesión completa.
      if (!res.access_token || !res.user) {
        throw new ApiError(
          503,
          'update_in_progress',
          'La plataforma se está actualizando. Espera un minuto e intenta de nuevo.',
        );
      }
      setNotice(null);
      applySession(res as Session);
    },
    [applySession],
  );

  const logout = useCallback(
    async (message?: string) => {
      try {
        await post<void>('/api/auth/logout');
      } catch {
        // La sesión local se cierra aunque el servidor no responda.
      }
      clear(message);
    },
    [clear],
  );

  // Cierre de sesión por inactividad del usuario (sin teclado, clics ni toques).
  useEffect(() => {
    if (status !== 'authenticated') return;
    const mark = () => {
      lastActivity.current = Date.now();
    };
    ACTIVITY_EVENTS.forEach((ev) => window.addEventListener(ev, mark, { passive: true }));
    const timer = window.setInterval(() => {
      if (Date.now() - lastActivity.current > idleSeconds.current * 1000) {
        void logout('Cerramos tu sesión por inactividad.');
      }
    }, 15000);
    return () => {
      ACTIVITY_EVENTS.forEach((ev) => window.removeEventListener(ev, mark));
      window.clearInterval(timer);
    };
  }, [status, logout]);

  const value = useMemo(
    () => ({ status, user, notice, login, logout, applySession }),
    [status, user, notice, login, logout, applySession],
  );
  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

/** Evita volver a pintar toda la aplicación cuando el perfil renovado es igual. */
function sameProfile(a: Profile, b: Profile): boolean {
  return JSON.stringify(a) === JSON.stringify(b);
}

export function useAuth(): AuthState {
  const ctx = useContext(AuthContext);
  if (!ctx) throw new Error('useAuth debe usarse dentro de AuthProvider');
  return ctx;
}

/** Usuario autenticado. Solo debe usarse en vistas protegidas. */
export function useUser(): Profile {
  const { user } = useAuth();
  if (!user) throw new Error('No hay usuario autenticado');
  return user;
}
