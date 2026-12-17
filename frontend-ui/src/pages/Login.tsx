import { useCallback, useEffect, useRef, useState, type FormEvent, type ReactNode } from 'react';
import { Button, Checkbox, Form, Icon, Message } from 'semantic-ui-react';
import { ApiError, errorMessage, get, post } from '../api/client';
import type { AuthConfig, MfaChallenge, Session } from '../api/types';
import { useAuth } from '../auth/AuthContext';
import AuthShell from '../components/AuthShell';
import MesaAyuda from '../components/MesaAyuda';
import Turnstile from '../components/Turnstile';
import { normalizeCedula } from '../lib/validation';
import { SolicitarEnlace } from './RecuperarClave';

// Respuestas del segundo paso que obligan a volver a escribir la contraseña.
const RESTART_CODES = ['mfa_challenge_expired', 'mfa_enrollment_required', 'mfa_already_enrolled', 'account_locked', 'user_inactive'];

// Por debajo de esta cantidad de códigos de respaldo se avisa al ingresar con uno.
const FEW_BACKUP_CODES = 3;

type Step =
  | { kind: 'password' }
  | { kind: 'mfa'; challenge: MfaChallenge }
  /** Recién enrolado: se muestran los códigos de respaldo antes de entrar. */
  | { kind: 'codes'; session: Session }
  /** Entró con un código de respaldo: se le avisa cuántos le quedan. */
  | { kind: 'backup-used'; session: Session };

export default function Login() {
  const { login, notice, applySession } = useAuth();
  const [step, setStep] = useState<Step>({ kind: 'password' });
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

  const backToPassword = (message: string | null) => {
    setStep({ kind: 'password' });
    setPassword('');
    setError(message);
    setToken('');
    setWidgetRound((n) => n + 1);
  };

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (loading) return;
    setLoading(true);
    setError(null);
    try {
      const challenge = await login(username, password, token || undefined);
      if (challenge) {
        setStep({ kind: 'mfa', challenge });
        setPassword('');
        setLoading(false);
      }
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

  if (step.kind === 'mfa') {
    return (
      <MfaStep
        challenge={step.challenge}
        onSession={(session) => {
          if (session.backup_codes?.length) setStep({ kind: 'codes', session });
          else if (session.backup_codes_remaining != null) setStep({ kind: 'backup-used', session });
          else applySession(session);
        }}
        onRestart={backToPassword}
        help={<MesaAyuda siteKey={siteKey} cedula={username} motivo="CODIGO_DOS_PASOS" />}
      />
    );
  }
  if (step.kind === 'codes') {
    return <BackupCodes session={step.session} onContinue={() => applySession(step.session)} />;
  }
  if (step.kind === 'backup-used') {
    const left = step.session.backup_codes_remaining ?? 0;
    return (
      <AuthShell title="Ingresaste con un código de respaldo" subtitle="Ese código ya no vuelve a servir.">
        <Message
          warning={left <= FEW_BACKUP_CODES}
          info={left > FEW_BACKUP_CODES}
          icon="key"
          header={left === 1 ? 'Te queda 1 código de respaldo' : `Te quedan ${left} códigos de respaldo`}
          content={
            left <= FEW_BACKUP_CODES
              ? 'Si perdiste el celular o cambiaste de equipo, pide al Líder o al Administrador que reinicie tu verificación: en tu siguiente ingreso la configuras de nuevo y recibes códigos nuevos.'
              : 'Si perdiste el celular, pide al Líder o al Administrador que reinicie tu verificación.'
          }
        />
        <Button primary fluid size="large" onClick={() => applySession(step.session)}>
          Continuar
        </Button>
      </AuthShell>
    );
  }

  if (forgot) {
    return (
      <SolicitarEnlace
        siteKey={siteKey}
        cedula={username}
        onBack={() => {
          setForgot(false);
          backToPassword(null);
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

/** Deja solo los dígitos del código de la app (máximo 6). */
function onlyDigits(value: string): string {
  return value.replace(/\D/g, '').slice(0, 6);
}

/**
 * Segundo paso: el código de 6 dígitos de la app autenticadora. La primera vez
 * muestra el QR para enrolar el celular y pide un código para confirmar.
 */
function MfaStep({
  challenge,
  onSession,
  onRestart,
  help,
}: {
  challenge: MfaChallenge;
  onSession: (session: Session) => void;
  onRestart: (message: string | null) => void;
  /** Acceso a la mesa de ayuda, para quien no logra pasar del código. */
  help: ReactNode;
}) {
  const enroll = challenge.mode === 'enroll';
  const [code, setCode] = useState('');
  const [backup, setBackup] = useState(false);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [copied, setCopied] = useState(false);
  const inputRef = useRef<HTMLInputElement | null>(null);
  const sending = useRef(false);

  const ready = backup ? code.replace(/[\s-]/g, '').length === 10 : code.length === 6;

  const send = async (value: string) => {
    if (sending.current) return;
    sending.current = true;
    setLoading(true);
    setError(null);
    try {
      const session = await post<Session>(enroll ? '/api/auth/mfa/enroll' : '/api/auth/mfa/verify', {
        challenge: challenge.challenge,
        code: value,
      });
      onSession(session);
    } catch (err) {
      if (err instanceof ApiError && RESTART_CODES.includes(err.code)) {
        onRestart(err.message);
        return;
      }
      setError(errorMessage(err));
      setCode('');
      setLoading(false);
      sending.current = false;
      window.setTimeout(() => inputRef.current?.focus(), 0);
    }
  };

  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (ready && !loading) void send(code);
  };

  const copySecret = async () => {
    try {
      await navigator.clipboard.writeText((challenge.secret ?? '').replace(/\s/g, ''));
      setCopied(true);
    } catch {
      setCopied(false);
    }
  };

  const codeField = backup ? (
    <Form.Input
      id="tt-mfa-respaldo"
      label="Código de respaldo"
      placeholder="XXXXX-XXXXX"
      autoComplete="off"
      autoCapitalize="characters"
      spellCheck={false}
      maxLength={11}
      value={code}
      input={{ ref: inputRef, className: 'tt-mfa-input' }}
      onChange={(_, d) => setCode(d.value.toUpperCase())}
    />
  ) : (
    <Form.Input
      id="tt-mfa-codigo"
      label={enroll ? 'Código de 6 dígitos que muestra la app' : 'Código de 6 dígitos'}
      placeholder="000000"
      inputMode="numeric"
      autoComplete="one-time-code"
      autoFocus={!enroll}
      maxLength={6}
      value={code}
      input={{ ref: inputRef, className: 'tt-mfa-input' }}
      onChange={(_, d) => {
        const v = onlyDigits(d.value);
        setCode(v);
        // Con los 6 dígitos se envía solo; el botón queda para reintentar.
        if (v.length === 6 && !loading) void send(v);
      }}
    />
  );

  const actions = (
    <>
      <Message error size="small" content={error} />
      <Button primary fluid size="large" type="submit" loading={loading} disabled={loading || !ready}>
        {enroll ? 'Confirmar y entrar' : 'Verificar'}
      </Button>
      <div className="tt-mfa-links">
        {!enroll && (
          <button
            type="button"
            className="tt-link"
            onClick={() => {
              setBackup((b) => !b);
              setCode('');
              setError(null);
              window.setTimeout(() => inputRef.current?.focus(), 0);
            }}
          >
            {backup ? 'Usar el código de la app' : '¿No tienes el celular? Usa un código de respaldo'}
          </button>
        )}
        <button type="button" className="tt-link" onClick={() => onRestart(null)} disabled={loading}>
          Volver
        </button>
      </div>
    </>
  );

  if (!enroll) {
    return (
      <AuthShell
        title="Verificación en dos pasos"
        subtitle={`Hola, ${challenge.full_name}. Abre Google Authenticator o Microsoft Authenticator en tu celular y escribe el código de ${challenge.issuer ?? 'Tipificador Tigo'}.`}
        foot="El código cambia cada 30 segundos. Si no te funciona, revisa que la hora del celular esté en automático."
      >
        <Form onSubmit={submit} error={!!error}>
          {codeField}
          {actions}
        </Form>
        {help}
      </AuthShell>
    );
  }

  return (
    <AuthShell
      title="Configura la verificación en dos pasos"
      subtitle={`Hola, ${challenge.full_name}. Tu rol pide un código del celular además de la contraseña. Solo se configura una vez.`}
      foot="Si pierdes el celular, pide al Líder o al Administrador que reinicie tu verificación."
    >
      <Form onSubmit={submit} error={!!error} className="tt-mfa-enroll">
        <ol className="tt-mfa-steps">
          <li>
            Instala <strong>Google Authenticator</strong> o <strong>Microsoft Authenticator</strong> en tu celular
            (gratis, en la tienda de apps).
          </li>
          <li>
            En la app toca <strong>+</strong> (Agregar cuenta) y escanea este código:
            <div className="tt-mfa-qr">
              <img src={challenge.qr} alt="Código QR para enrolar la app autenticadora" width={228} height={228} />
            </div>
            <details className="tt-mfa-manual">
              <summary>¿No puedes escanearlo? Escribe la clave a mano</summary>
              <p>
                En la app elige <em>Ingresar una clave de configuración</em> (o <em>Escribir clave</em>). Cuenta:{' '}
                <strong>
                  {challenge.issuer} ({challenge.account})
                </strong>
                . Tipo: basada en el tiempo.
              </p>
              <code className="tt-mfa-secret">{challenge.secret}</code>
              <Button type="button" basic size="mini" onClick={() => void copySecret()}>
                <Icon name={copied ? 'check' : 'copy outline'} />
                {copied ? 'Copiada' : 'Copiar clave'}
              </Button>
            </details>
          </li>
          <li>Escribe el código de 6 dígitos que aparece en la app para confirmar.</li>
        </ol>
        {codeField}
        {actions}
      </Form>
      {help}
    </AuthShell>
  );
}

/** Códigos de respaldo recién creados: se muestran una sola vez, antes de entrar. */
function BackupCodes({ session, onContinue }: { session: Session; onContinue: () => void }) {
  const codes = session.backup_codes ?? [];
  const [saved, setSaved] = useState(false);
  const [copied, setCopied] = useState(false);
  const text = [
    'Tipificador Tigo - códigos de respaldo de la verificación en dos pasos',
    `Usuario: ${session.user.full_name} (${session.user.username})`,
    'Cada código sirve una sola vez. Guárdalos en un lugar seguro.',
    '',
    ...codes,
  ].join('\n');

  const copy = async () => {
    try {
      await navigator.clipboard.writeText(text);
      setCopied(true);
    } catch {
      setCopied(false);
    }
  };

  const download = () => {
    const url = URL.createObjectURL(new Blob([text], { type: 'text/plain;charset=utf-8' }));
    const a = document.createElement('a');
    a.href = url;
    a.download = 'codigos-de-respaldo-tipificador.txt';
    a.click();
    URL.revokeObjectURL(url);
  };

  return (
    <AuthShell
      title="Guarda tus códigos de respaldo"
      subtitle="La verificación quedó configurada. Si un día no tienes el celular, entra con uno de estos códigos. Cada uno sirve una sola vez y no se vuelven a mostrar."
    >
      <ul className="tt-mfa-codes" aria-label="Códigos de respaldo">
        {codes.map((c) => (
          <li key={c}>
            <code>{c}</code>
          </li>
        ))}
      </ul>
      <div className="tt-mfa-codes-actions">
        <Button type="button" basic size="small" onClick={() => void copy()}>
          <Icon name={copied ? 'check' : 'copy outline'} />
          {copied ? 'Copiados' : 'Copiar'}
        </Button>
        <Button type="button" basic size="small" onClick={download}>
          <Icon name="download" />
          Descargar
        </Button>
      </div>
      <Checkbox
        id="tt-mfa-codigos-guardados"
        className="tt-mfa-saved"
        label="Ya guardé mis códigos en un lugar seguro"
        checked={saved}
        onChange={(_, d) => setSaved(!!d.checked)}
      />
      <Button primary fluid size="large" disabled={!saved} onClick={onContinue}>
        Entrar a la plataforma
      </Button>
    </AuthShell>
  );
}
