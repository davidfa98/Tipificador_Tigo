import { useEffect, useRef, useState } from 'react';

// Verificación anti-bot de Cloudflare Turnstile en la pantalla de ingreso (el
// ingreso mismo y el formulario de la mesa de ayuda).
// El guion se carga solo cuando el servidor tiene la verificación activa, y la
// política de contenido (index.html) solo permite el dominio de Cloudflare.

const SCRIPT_URL = 'https://challenges.cloudflare.com/turnstile/v0/api.js?render=explicit';

interface TurnstileApi {
  render: (
    el: HTMLElement,
    options: {
      sitekey: string;
      callback: (token: string) => void;
      'expired-callback'?: () => void;
      'error-callback'?: () => void;
      language?: string;
      theme?: 'light' | 'dark' | 'auto';
      size?: 'normal' | 'flexible' | 'compact';
      action?: string;
    },
  ) => string;
  remove: (widgetId: string) => void;
}

declare global {
  interface Window {
    turnstile?: TurnstileApi;
  }
}

let scriptLoading: Promise<TurnstileApi> | null = null;

function loadScript(): Promise<TurnstileApi> {
  if (window.turnstile) return Promise.resolve(window.turnstile);
  if (!scriptLoading) {
    scriptLoading = new Promise<TurnstileApi>((resolve, reject) => {
      const script = document.createElement('script');
      script.src = SCRIPT_URL;
      script.async = true;
      script.defer = true;
      script.onload = () => (window.turnstile ? resolve(window.turnstile) : reject(new Error('turnstile no disponible')));
      script.onerror = () => reject(new Error('no se pudo cargar turnstile'));
      document.head.appendChild(script);
    }).catch((e) => {
      scriptLoading = null; // permite reintentar
      throw e;
    });
  }
  return scriptLoading;
}

interface Props {
  siteKey: string;
  /** Recibe el token al completar la verificación y '' cuando vence o falla. */
  onToken: (token: string) => void;
  /** Nombre con el que Cloudflare agrupa las verificaciones en su panel. */
  action?: string;
}

export default function Turnstile({ siteKey, onToken, action = 'login' }: Props) {
  const holder = useRef<HTMLDivElement>(null);
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    let cancelled = false;
    let widgetId: string | null = null;
    setFailed(false);
    loadScript()
      .then((api) => {
        if (cancelled || !holder.current) return;
        widgetId = api.render(holder.current, {
          sitekey: siteKey,
          language: 'es',
          theme: 'light',
          size: 'flexible',
          action,
          callback: (token) => onToken(token),
          'expired-callback': () => onToken(''),
          'error-callback': () => {
            onToken('');
            setFailed(true);
          },
        });
      })
      .catch(() => {
        if (!cancelled) setFailed(true);
      });
    return () => {
      cancelled = true;
      if (widgetId && window.turnstile) {
        try {
          window.turnstile.remove(widgetId);
        } catch {
          // El widget ya no existe.
        }
      }
    };
  }, [siteKey, onToken, action]);

  return (
    <div className="tt-turnstile">
      <div ref={holder} />
      {failed && (
        <p className="tt-turnstile-error" role="alert">
          No se pudo cargar la verificación de seguridad. Revisa tu conexión y recarga la página.
        </p>
      )}
    </div>
  );
}
