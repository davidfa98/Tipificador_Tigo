import { useCallback, useEffect, useState, type FormEvent } from 'react';
import { Button, Form, Message } from 'semantic-ui-react';
import { ApiError, errorMessage, get } from '../api/client';
import type { AuthConfig } from '../api/types';
import { useAuth } from '../auth/AuthContext';
import AuthShell from '../components/AuthShell';
import MesaAyuda from '../components/MesaAyuda';
import Turnstile from '../components/Turnstile';
import { normalizeCedula } from '../lib/validation';
import { SolicitarEnlace } from './RecuperarClave';

export default function Login() {
  const { login, notice } = useAuth();
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // Verificación anti-bot: solo se muestra si el servidor la tiene activa.
  const [siteKey, setSiteKey] = useState<string | null>(null);
  const [token, setToken] = useState('');
  const [widgetRound, setWidgetRound] = useState(0);
  // Autogestión: pedir por correo un enlace para crear la contraseña.
  const [forgot, setForgot] = useState(false);

  useEffect(() => {
    let cancelled = false;
    get<AuthConfig>('/api/auth/config')
      .then((cfg) => {
        if (!cancelled) setSiteKey(cfg.turnstile_site_key);
      })
      // Si no se puede leer la configuración se sigue sin la verificación: el
      // servidor es quien decide y, si la exige, lo dirá al intentar ingresar.
      .catch(() => undefined);
    return () => {
      cancelled = true;
    };
  }, []);

  const onToken = useCallback((t: string) => setToken(t), []);

  const backToPassword = () => {
    setPassword('');
    setError(null);
    setToken('');
    setWidgetRound((n) => n + 1);
  };

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (loading) return;
    setLoading(true);
    setError(null);
    try {
      await login(username, password, token || undefined);
    } catch (err) {
      setError(errorMessage(err));
      setPassword('');
      setLoading(false);
      // Cada verificación sirve una sola vez: se pide una nueva.
      setToken('');
      setWidgetRound((n) => n + 1);
      // El servidor exige la verificación y esta pantalla aún no la mostraba.
      if (err instanceof ApiError && err.code === 'bot_check_failed' && !siteKey) {
        get<AuthConfig>('/api/auth/config')
          .then((cfg) => setSiteKey(cfg.turnstile_site_key))
          .catch(() => undefined);
      }
    }
  };

  if (forgot) {
    return (
      <SolicitarEnlace
        siteKey={siteKey}
        cedula={username}
        onBack={() => {
          setForgot(false);
          backToPassword();
        }}
      />
    );
  }

  const waitingCheck = !!siteKey && !token;

  return (
    <AuthShell
      title="Ingresar"
      subtitle="Ingresa con tu cédula y tu contraseña."
      foot="Uso exclusivo de personal autorizado. La actividad queda registrada."
    >
      {notice && !error && <Message warning size="small" content={notice} />}
      <Form onSubmit={submit} error={!!error}>
        <Form.Input
          id="tt-login-usuario"
          label="Cédula"
          icon="id card outline"
          iconPosition="left"
          placeholder="Solo números, sin puntos"
          inputMode="numeric"
          autoComplete="username"
          autoFocus
          value={username}
          // Solo se ingresa con la cédula: el campo deja únicamente los dígitos,
          // aunque se pegue con puntos o espacios.
          onChange={(_, d) => setUsername(normalizeCedula(d.value))}
        />
        <Form.Input
          id="tt-login-contrasena"
          label="Contraseña"
          icon="lock"
          iconPosition="left"
          type="password"
          autoComplete="current-password"
          value={password}
          onChange={(_, d) => setPassword(d.value)}
        />
        <p className="tt-login-forgot">
          <button type="button" id="tt-login-olvide" className="tt-link" onClick={() => setForgot(true)}>
            ¿Olvidaste tu contraseña o estás bloqueado?
          </button>
        </p>
        {siteKey && <Turnstile key={widgetRound} siteKey={siteKey} onToken={onToken} />}
        <Message error size="small" content={error} />
        <Button
          primary
          fluid
          size="large"
          type="submit"
          loading={loading}
          disabled={loading || !username || !password || waitingCheck}
        >
          Ingresar
        </Button>
        {waitingCheck && <p className="tt-hint tt-turnstile-hint">Completa la verificación de seguridad para ingresar.</p>}
      </Form>
      {/* Fuera del formulario de ingreso: es otro formulario, en un modal. */}
      <MesaAyuda siteKey={siteKey} cedula={username} />
    </AuthShell>
  );
}
