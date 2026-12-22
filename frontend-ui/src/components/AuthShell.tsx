import { useEffect, useState, type ReactNode } from 'react';
import { Link } from 'react-router-dom';
import { APP_NAME } from '../branding';
import { LEGAL_PATHS } from '../legal/config';
import Logo from './Logo';

interface Props {
  title: string;
  subtitle: ReactNode;
  children: ReactNode;
  foot?: ReactNode;
}

/** Sin actividad durante este tiempo, la animación del fondo descansa. */
const REST_AFTER_MS = 3 * 60 * 1000;
const REST_CHECK_MS = 30 * 1000;

interface Saludo {
  texto: string;
  fecha: string;
  iso: string;
}

/** Saludo según la hora del equipo y la fecha de hoy ("jueves, 17 de diciembre"). */
function saludoDe(now: Date): Saludo {
  const h = now.getHours();
  const iso = `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, '0')}-${String(now.getDate()).padStart(2, '0')}`;
  let fecha = iso;
  try {
    fecha = new Intl.DateTimeFormat('es-CO', { weekday: 'long', day: 'numeric', month: 'long' }).format(now);
  } catch {
    // Un navegador sin los datos de idioma muestra la fecha en números.
  }
  return { texto: h < 12 ? 'Buenos días' : h < 19 ? 'Buenas tardes' : 'Buenas noches', fecha, iso };
}

/**
 * Pantallas sin sesión: ingreso, recuperación de la contraseña y cambio
 * obligatorio.
 *
 * El fondo son los círculos de la marca girando en órbitas alrededor del logo.
 * Es solo CSS (transform y opacity), así que lo mueve el compositor del
 * navegador sin ejecutar código en cada cuadro; ver "Ingreso" en theme.css.
 */
export default function AuthShell({ title, subtitle, children, foot }: Props) {
  const [saludo, setSaludo] = useState(() => saludoDe(new Date()));
  const [resting, setResting] = useState(false);

  // Una pantalla de ingreso puede quedar abierta toda la noche. Si nadie la
  // toca en unos minutos la animación se pausa, para no tener al equipo
  // dibujando sin que nadie mire, y vuelve con el primer movimiento. Al volver
  // se actualizan el saludo y la fecha.
  useEffect(() => {
    let last = Date.now();
    let paused = false;
    const onActivity = () => {
      last = Date.now();
      if (!paused) return;
      paused = false;
      setResting(false);
      setSaludo((prev) => {
        const next = saludoDe(new Date());
        return next.texto === prev.texto && next.iso === prev.iso ? prev : next;
      });
    };
    const timer = window.setInterval(() => {
      if (paused || Date.now() - last < REST_AFTER_MS) return;
      paused = true;
      setResting(true);
    }, REST_CHECK_MS);
    const events = ['pointermove', 'pointerdown', 'keydown', 'focus'] as const;
    for (const e of events) window.addEventListener(e, onActivity, { passive: true });
    return () => {
      window.clearInterval(timer);
      for (const e of events) window.removeEventListener(e, onActivity);
    };
  }, []);

  return (
    <div className="tt-login">
      <div className={`tt-login-art${resting ? ' is-resting' : ''}`} aria-hidden="true">
        <div className="tt-orbit">
          <span className="tt-orbit-ring tt-orbit-ring-1" />
          <span className="tt-orbit-ring tt-orbit-ring-2" />
          <span className="tt-orbit-ring tt-orbit-ring-3" />
          <span className="tt-orbit-ring tt-orbit-ring-4" />
          <span className="tt-orbit-body tt-orbit-pulse tt-orbit-cyan" />
          <span className="tt-orbit-body tt-orbit-pulse tt-orbit-green" />
          <span className="tt-orbit-body tt-orbit-pulse tt-orbit-amber" />
          <span className="tt-orbit-body tt-orbit-dot-a" />
          <span className="tt-orbit-body tt-orbit-dot-b" />
          <span className="tt-orbit-body tt-orbit-dot-c" />
          <span className="tt-orbit-body tt-orbit-dot-d" />
          <span className="tt-orbit-body tt-orbit-dot-e" />
          <span className="tt-orbit-body tt-orbit-dot-f" />
        </div>
      </div>
      <div className="tt-login-brand">
        <div className="tt-login-brand-inner">
          <Logo height={68} inverted />
          <p className="tt-login-brand-name">{APP_NAME}</p>
          <p className="tt-login-brand-sub">Plataforma operativa interna</p>
        </div>
      </div>
      <div className="tt-login-panel">
        <div className="tt-login-box">
          <div className="tt-login-card">
            <p className="tt-login-eyebrow">
              <strong>{saludo.texto}</strong>
              <time dateTime={saludo.iso}>{saludo.fecha}</time>
            </p>
            <h1 className="tt-login-title">{title}</h1>
            <p className="tt-login-subtitle">{subtitle}</p>
            {children}
          </div>
          {foot && <p className="tt-login-foot">{foot}</p>}
          {/* Aviso de cookies y enlaces legales, a la vista antes de ingresar.
              Es un texto fijo y no un panel para aceptar: la única cookie es la
              de la sesión, sin la cual no se puede ingresar. */}
          <nav className="tt-login-legal" aria-label="Información legal">
            <p>Esta plataforma solo usa una cookie técnica para mantener tu sesión. No usa cookies de publicidad ni de seguimiento.</p>
            <p>
              <Link to={LEGAL_PATHS.cookies}>Cookies</Link>
              <Link to={LEGAL_PATHS.privacidad}>Datos personales</Link>
              <Link to={LEGAL_PATHS.terminos}>Condiciones de uso</Link>
            </p>
          </nav>
        </div>
      </div>
    </div>
  );
}
