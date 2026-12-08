import { useState, type FormEvent } from 'react';
import { Button, Form, Message } from 'semantic-ui-react';
import { errorMessage } from '../api/client';
import { useAuth } from '../auth/AuthContext';
import AuthShell from '../components/AuthShell';

export default function Login() {
  const { login, notice } = useAuth();
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // En celular se abre el teclado numérico. Quien aún entra con un usuario con
  // letras (creado antes del ingreso con cédula) puede pedir el teclado completo.
  const [letras, setLetras] = useState(false);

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
    <AuthShell
      title="Ingresar"
      subtitle="Ingresa con tu cédula y la contraseña que te entregó tu supervisor."
      foot="Uso exclusivo de personal autorizado. La actividad queda registrada."
    >
      {notice && !error && <Message warning size="small" content={notice} />}
      <Form onSubmit={submit} error={!!error}>
        <Form.Input
          id="tt-login-usuario"
          label={letras ? 'Usuario anterior' : 'Cédula'}
          icon={letras ? 'user' : 'id card outline'}
          iconPosition="left"
          placeholder={letras ? 'El usuario que usabas antes' : 'Solo números, sin puntos'}
          inputMode={letras ? 'text' : 'numeric'}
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
        <p className="tt-login-alt">
          <button type="button" className="tt-link" onClick={() => setLetras((v) => !v)}>
            {letras ? 'Ingresar con mi cédula' : '¿Aún entras con un usuario con letras?'}
          </button>
        </p>
      </Form>
    </AuthShell>
  );
}
