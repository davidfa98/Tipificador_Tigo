import { useState, type FormEvent } from 'react';
import { useNavigate } from 'react-router-dom';
import { Button, Form, Header, Message, Segment } from 'semantic-ui-react';
import { ApiError, errorMessage, post } from '../api/client';
import type { Session } from '../api/types';
import { useAuth, useUser } from '../auth/AuthContext';
import Logo from '../components/Logo';
import { homeFor } from '../lib/format';
import { passwordProblem } from '../lib/validation';

/** Cambio de contraseña. Con forced se muestra a pantalla completa en el primer ingreso. */
export default function ChangePassword({ forced }: { forced?: boolean }) {
  const user = useUser();
  const { applySession, logout } = useAuth();
  const navigate = useNavigate();
  const [current, setCurrent] = useState('');
  const [next, setNext] = useState('');
  const [confirm, setConfirm] = useState('');
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [fields, setFields] = useState<Record<string, string>>({});
  const [done, setDone] = useState(false);

  const problem = next ? passwordProblem(next, user.username) : '';
  const mismatch = confirm !== '' && confirm !== next;
  const canSubmit = current !== '' && next !== '' && !problem && confirm === next && !loading;

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!canSubmit) return;
    setLoading(true);
    setError(null);
    setFields({});
    try {
      const session = await post<Session>('/api/auth/change-password', { current_password: current, new_password: next });
      applySession(session);
      if (forced) {
        navigate(homeFor(session.user.role), { replace: true });
      } else {
        setDone(true);
        setCurrent('');
        setNext('');
        setConfirm('');
      }
    } catch (err) {
      if (err instanceof ApiError && Object.keys(err.fields).length > 0) setFields(err.fields);
      else setError(errorMessage(err));
    } finally {
      setLoading(false);
    }
  };

  const form = (
    <Form onSubmit={submit} error={!!error} success={done}>
      <Form.Input
              id="tt-changepassword-contrasena-actual"
        label={forced ? 'Contraseña temporal' : 'Contraseña actual'}
        type="password"
        autoComplete="current-password"
        value={current}
        onChange={(_, d) => setCurrent(d.value)}
        error={fields.current_password || undefined}
      />
      <Form.Input
              id="tt-changepassword-nueva-contrasena"
        label="Nueva contraseña"
        type="password"
        autoComplete="new-password"
        value={next}
        onChange={(_, d) => setNext(d.value)}
        error={problem || fields.new_password || undefined}
      />
      <Form.Input
              id="tt-changepassword-confirmar-nueva-contrasena"
        label="Confirmar nueva contraseña"
        type="password"
        autoComplete="new-password"
        value={confirm}
        onChange={(_, d) => setConfirm(d.value)}
        error={mismatch ? 'Las contraseñas no coinciden.' : undefined}
      />
      <p className="tt-hint">Mínimo 8 caracteres, con letras y números.</p>
      <Message error size="small" content={error} />
      <Message success size="small" content="Tu contraseña se actualizó." />
      <Button primary type="submit" loading={loading} disabled={!canSubmit}>
        Guardar contraseña
      </Button>
      {forced && (
        <Button type="button" basic onClick={() => void logout()}>
          Salir
        </Button>
      )}
    </Form>
  );

  if (forced) {
    return (
      <div className="tt-login">
        <div className="tt-login-box">
          <div className="tt-login-logo">
            <Logo height={56} />
          </div>
          <h1 className="tt-login-title">Crea tu contraseña</h1>
          <p className="tt-login-subtitle">
            Hola, {user.full_name}. Por seguridad debes cambiar la contraseña temporal antes de continuar.
          </p>
          <Segment className="tt-login-card">{form}</Segment>
        </div>
      </div>
    );
  }
  return (
    <div className="tt-page tt-page-narrow">
      <Header as="h2" className="tt-page-title">
        Cambiar contraseña
      </Header>
      <Segment>{form}</Segment>
    </div>
  );
}
