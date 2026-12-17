import { useCallback, useEffect, useRef, useState, type FormEvent } from 'react';
import { Button, Form, Icon, Loader, Message } from 'semantic-ui-react';
import { ApiError, errorMessage, get, post } from '../api/client';
import type { AuthConfig, PasswordForgotResponse, PasswordResetLink, PasswordResetResponse } from '../api/types';
import AuthShell from '../components/AuthShell';
import MesaAyuda from '../components/MesaAyuda';
import Turnstile from '../components/Turnstile';
import { normalizeCedula, passwordProblem, validCedula } from '../lib/validation';

// Autogestión de la contraseña desde el ingreso, sin sesión. Son dos pantallas:
//
//  1. SolicitarEnlace: pide solo la cédula. La respuesta es siempre la misma,
//     exista o no la cédula y tenga o no correo, así que aquí tampoco se
//     distingue: nadie puede usarla para adivinar usuarios.
//  2. RestablecerClave: la abre el enlace del correo (/restablecer#token=…).
//     El token viaja en el fragmento de la dirección, que el navegador no envía
//     al servidor ni a otros sitios, y se quita de la barra en cuanto se lee.

/** Ruta que abre el enlace del correo. */
export const RESET_PATH = '/restablecer';

const CEDULA_RULE = 'Escribe la cédula solo con números, entre 5 y 12 dígitos.';

/** Paso 1: pedir el enlace con la cédula. */
export function SolicitarEnlace({
  siteKey,
  cedula: knownCedula = '',
  onBack,
}: {
  /** Llave pública de la verificación anti-bot, si el servidor la tiene activa. */
  siteKey: string | null;
  /** Cédula que la persona ya escribió en el ingreso. */
  cedula?: string;
  onBack: () => void;
}) {
  const [cedula, setCedula] = useState(normalizeCedula(knownCedula));
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [fieldError, setFieldError] = useState('');
  const [sent, setSent] = useState<string | null>(null);
  const [fetchedKey, setFetchedKey] = useState<string | null>(null);
  const [token, setToken] = useState('');
  const [widgetRound, setWidgetRound] = useState(0);
  const busy = useRef(false);

  const key = siteKey ?? fetchedKey;
  const onToken = useCallback((t: string) => setToken(t), []);
  const waitingCheck = !!key && !token;
  const badFormat = cedula !== '' && !validCedula(cedula);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (busy.current || !validCedula(cedula) || waitingCheck) return;
    busy.current = true;
    setLoading(true);
    setError(null);
    setFieldError('');
    try {
      const res = await post<PasswordForgotResponse>('/api/auth/password/forgot', {
        cedula,
        ...(token ? { turnstile_token: token } : {}),
      });
      setSent(res.message);
    } catch (err) {
      if (err instanceof ApiError && err.fields.cedula) setFieldError(err.fields.cedula);
      else setError(errorMessage(err));
      // Cada verificación sirve una sola vez: se pide una nueva.
      setToken('');
      setWidgetRound((n) => n + 1);
      // El servidor exige la verificación y esta pantalla aún no la mostraba.
      if (err instanceof ApiError && err.code === 'bot_check_failed' && !key) {
        get<AuthConfig>('/api/auth/config')
          .then((cfg) => setFetchedKey(cfg.turnstile_site_key))
          .catch(() => undefined);
      }
    } finally {
      busy.current = false;
      setLoading(false);
    }
  };

  if (sent) {
    return (
      <AuthShell
        title="Revisa tu correo"
        subtitle="Si la cédula tiene un correo registrado, ya va en camino el enlace."
        foot="Por seguridad, la respuesta es la misma para cualquier cédula."
      >
        <Message info icon className="tt-reset-sent">
          <Icon name="mail outline" />
          <Message.Content>
            <p id="tt-clave-respuesta">{sent}</p>
            <p>El enlace sirve una sola vez. Si pides otro, el anterior deja de funcionar. Revisa también el correo no deseado.</p>
          </Message.Content>
        </Message>
        <Button primary fluid size="large" onClick={onBack}>
          Volver al ingreso
        </Button>
        <MesaAyuda siteKey={key} cedula={cedula} />
      </AuthShell>
    );
  }

  return (
    <AuthShell
      title="Recupera tu acceso"
      subtitle="Escribe tu cédula y te enviamos al correo que tienes registrado un enlace para crear una contraseña nueva. Si tu cuenta está bloqueada, también la desbloquea."
      foot="Nunca te pediremos tu contraseña por correo ni por teléfono."
    >
      <Form onSubmit={submit} error={!!error}>
        <Form.Input
          id="tt-clave-cedula"
          label="Cédula"
          icon="id card outline"
          iconPosition="left"
          placeholder="Solo números, sin puntos"
          inputMode="numeric"
          autoComplete="username"
          autoFocus
          value={cedula}
          onChange={(_, d) => {
            setCedula(normalizeCedula(d.value));
            setFieldError('');
          }}
          error={(badFormat ? CEDULA_RULE : fieldError) || undefined}
        />
        {key && <Turnstile key={widgetRound} siteKey={key} onToken={onToken} action="clave" />}
        <Message error size="small" content={error} />
        <Button
          primary
          fluid
          size="large"
          type="submit"
          loading={loading}
          disabled={loading || !validCedula(cedula) || waitingCheck}
        >
          Enviar enlace
        </Button>
        {waitingCheck && <p className="tt-hint tt-turnstile-hint">Completa la verificación de seguridad para continuar.</p>}
        <div className="tt-mfa-links">
          <button type="button" className="tt-link" onClick={onBack} disabled={loading}>
            Volver al ingreso
          </button>
        </div>
      </Form>
      <MesaAyuda siteKey={key} cedula={cedula} />
    </AuthShell>
  );
}

/** Lee el token del fragmento (#token=…) y lo quita de la barra de direcciones. */
function takeToken(): string {
  const token = new URLSearchParams(window.location.hash.replace(/^#/, '')).get('token') ?? '';
  if (window.location.hash) {
    try {
      window.history.replaceState(null, '', window.location.pathname);
    } catch {
      // Si el navegador no deja cambiar la dirección, el enlace sirve igual.
    }
  }
  return token;
}

/** Vuelve a la pantalla de ingreso recargando: la sesión que hubiera ya no vale. */
function goToLogin() {
  window.location.replace('/');
}

type ResetState =
  | { kind: 'checking' }
  /** No se pudo consultar el enlace (red o límite): se puede reintentar. */
  | { kind: 'retry'; message: string }
  | { kind: 'invalid'; message: string }
  | { kind: 'form'; link: PasswordResetLink }
  | { kind: 'done'; result: PasswordResetResponse };

const INVALID_LINK = 'El enlace no es válido o ya venció. Pide uno nuevo desde la pantalla de ingreso.';

/** Paso 2: crear la contraseña nueva con el enlace del correo. */
export function RestablecerClave() {
  // El token queda solo en memoria: al recargar hay que abrir el enlace otra vez.
  const [token] = useState(takeToken);
  const [state, setState] = useState<ResetState>({ kind: 'checking' });
  const [next, setNext] = useState('');
  const [confirm, setConfirm] = useState('');
  const [code, setCode] = useState('');
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [fields, setFields] = useState<Record<string, string>>({});
  const busy = useRef(false);

  const check = useCallback(() => {
    if (!token) {
      setState({ kind: 'invalid', message: 'Abre el enlace desde el correo que te enviamos, o pide uno nuevo desde la pantalla de ingreso.' });
      return;
    }
    setState({ kind: 'checking' });
    post<PasswordResetLink>('/api/auth/password/reset/validate', { token })
      .then((link) => setState(link.valid ? { kind: 'form', link } : { kind: 'invalid', message: INVALID_LINK }))
      .catch((err) => {
        if (err instanceof ApiError && err.code === 'invalid_reset_token') setState({ kind: 'invalid', message: err.message });
        else setState({ kind: 'retry', message: errorMessage(err) });
      });
  }, [token]);

  useEffect(() => {
    check();
  }, [check]);

  if (state.kind === 'checking') {
    return (
      <AuthShell title="Crea tu contraseña nueva" subtitle="Estamos revisando tu enlace.">
        <Loader active inline="centered" content="Revisando el enlace" />
      </AuthShell>
    );
  }

  if (state.kind === 'retry') {
    return (
      <AuthShell title="Crea tu contraseña nueva" subtitle="No pudimos revisar tu enlace.">
        <Message warning size="small" content={state.message} />
        <Button primary fluid size="large" onClick={check}>
          <Icon name="redo" />
          Reintentar
        </Button>
        <Button basic fluid size="large" onClick={goToLogin}>
          Ir al ingreso
        </Button>
      </AuthShell>
    );
  }

  if (state.kind === 'invalid') {
    return (
      <AuthShell
        title="Este enlace ya no sirve"
        subtitle="Los enlaces vencen a los pocos minutos y sirven una sola vez."
        foot="Si no pediste este cambio, no tienes que hacer nada: tu contraseña sigue igual."
      >
        <Message warning icon className="tt-reset-sent">
          <Icon name="unlinkify" />
          <Message.Content>
            <p id="tt-clave-enlace-invalido">{state.message}</p>
          </Message.Content>
        </Message>
        <Button primary fluid size="large" onClick={goToLogin}>
          Ir al ingreso
        </Button>
      </AuthShell>
    );
  }

  if (state.kind === 'done') {
    return (
      <AuthShell title="Tu contraseña fue cambiada" subtitle="Ya puedes ingresar con tu contraseña nueva.">
        <Message positive icon className="tt-reset-sent">
          <Icon name="check circle" />
          <Message.Content>
            <p id="tt-clave-cambiada">{state.result.message}</p>
            {state.result.unlocked && <p>Tu cuenta estaba bloqueada y quedó desbloqueada.</p>}
            <p>Cerramos todas tus sesiones abiertas y te enviamos un correo de aviso. Si no fuiste tú, contacta la mesa de ayuda.</p>
          </Message.Content>
        </Message>
        <Button primary fluid size="large" onClick={goToLogin}>
          Ir al ingreso
        </Button>
      </AuthShell>
    );
  }

  const mfa = state.link.mfa_required;
  // La cédula no se conoce en esta pantalla: esa regla la revisa el servidor.
  const problem = next ? passwordProblem(next, '') : '';
  const mismatch = confirm !== '' && confirm !== next;
  const canSubmit = next !== '' && !problem && confirm === next && (!mfa || code.length === 6) && !loading;

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (busy.current || !canSubmit) return;
    busy.current = true;
    setLoading(true);
    setError(null);
    setFields({});
    try {
      const result = await post<PasswordResetResponse>('/api/auth/password/reset', {
        token,
        new_password: next,
        ...(mfa ? { code } : {}),
      });
      setNext('');
      setConfirm('');
      setCode('');
      setState({ kind: 'done', result });
    } catch (err) {
      if (err instanceof ApiError && err.code === 'invalid_reset_token') {
        setState({ kind: 'invalid', message: err.message });
      } else if (err instanceof ApiError && ['mfa_code_required', 'invalid_mfa_code', 'mfa_code_used'].includes(err.code)) {
        setFields({ code: err.message });
        setCode('');
      } else if (err instanceof ApiError && Object.keys(err.fields).length > 0) {
        setFields(err.fields);
      } else {
        setError(errorMessage(err));
      }
    } finally {
      busy.current = false;
      setLoading(false);
    }
  };

  return (
    <AuthShell
      title="Crea tu contraseña nueva"
      subtitle={
        mfa
          ? 'Escribe tu contraseña nueva y el código de tu app de verificación en dos pasos.'
          : 'Escribe tu contraseña nueva. Si tu cuenta estaba bloqueada, queda desbloqueada.'
      }
      foot="Al guardar se cierran todas tus sesiones abiertas y te llega un correo de aviso."
    >
      <Form onSubmit={submit} error={!!error}>
        <Form.Input
          id="tt-clave-nueva"
          label="Nueva contraseña"
          icon="lock"
          iconPosition="left"
          type="password"
          autoComplete="new-password"
          autoFocus
          value={next}
          onChange={(_, d) => setNext(d.value)}
          error={problem || fields.new_password || undefined}
        />
        <Form.Input
          id="tt-clave-confirmar"
          label="Confirmar nueva contraseña"
          icon="lock"
          iconPosition="left"
          type="password"
          autoComplete="new-password"
          value={confirm}
          onChange={(_, d) => setConfirm(d.value)}
          error={mismatch ? 'Las contraseñas no coinciden.' : undefined}
        />
        <p className="tt-hint">Mínimo 8 caracteres, con letras y números. No puede ser igual a tu cédula.</p>
        {mfa && (
          <>
            <Form.Input
              id="tt-clave-codigo"
              label="Código de 6 dígitos de tu app de verificación"
              placeholder="000000"
              inputMode="numeric"
              autoComplete="one-time-code"
              maxLength={6}
              value={code}
              input={{ className: 'tt-mfa-input' }}
              onChange={(_, d) => {
                setCode(d.value.replace(/\D/g, '').slice(0, 6));
                setFields((f) => ({ ...f, code: '' }));
              }}
              error={fields.code || undefined}
            />
            <p className="tt-hint">
              Aquí no sirven los códigos de respaldo. Si no tienes el celular, escribe a la mesa de ayuda.
            </p>
          </>
        )}
        <Message error size="small" content={error} />
        <Button primary fluid size="large" type="submit" loading={loading} disabled={!canSubmit}>
          Guardar contraseña
        </Button>
        <div className="tt-mfa-links">
          <button type="button" className="tt-link" onClick={goToLogin} disabled={loading}>
            Ir al ingreso
          </button>
        </div>
      </Form>
    </AuthShell>
  );
}
