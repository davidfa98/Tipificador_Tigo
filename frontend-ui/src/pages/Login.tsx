import { useState, type FormEvent } from 'react';
import { Button, Form, Message, Segment } from 'semantic-ui-react';
import { errorMessage } from '../api/client';
import { useAuth } from '../auth/AuthContext';
import { APP_NAME } from '../branding';
import Logo from '../components/Logo';

export default function Login() {
  const { login, notice } = useAuth();
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (loading) return;
    setLoading(true);
    setError(null);
    try {
      await login(username.trim(), password);
    } catch (err) {
      setError(errorMessage(err));
      setPassword('');
      setLoading(false);
    }
  };

  return (
    <div className="tt-login">
      <div className="tt-login-box">
        <div className="tt-login-logo">
          <Logo height={72} />
        </div>
        <h1 className="tt-login-title">{APP_NAME}</h1>
        <p className="tt-login-subtitle">Plataforma operativa interna</p>
        <Segment className="tt-login-card">
          {notice && !error && <Message warning size="small" content={notice} />}
          <Form onSubmit={submit} error={!!error}>
            <Form.Input
              id="tt-login-usuario"
              label="Usuario"
              icon="user"
              iconPosition="left"
              placeholder="nombre.apellido"
              autoComplete="username"
              autoCapitalize="none"
              autoFocus
              value={username}
              onChange={(_, d) => setUsername(d.value)}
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
            <Message error size="small" content={error} />
            <Button primary fluid size="large" type="submit" loading={loading} disabled={loading || !username.trim() || !password}>
              Ingresar
            </Button>
          </Form>
        </Segment>
        <p className="tt-login-foot">
          Uso exclusivo de personal autorizado. La actividad queda registrada.
        </p>
      </div>
    </div>
  );
}
