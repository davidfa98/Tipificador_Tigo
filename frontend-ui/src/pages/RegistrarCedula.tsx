import { useState, type FormEvent } from 'react';
import { Button, Form, Message } from 'semantic-ui-react';
import { ApiError, errorMessage, post } from '../api/client';
import type { Session } from '../api/types';
import { useAuth, useUser } from '../auth/AuthContext';
import AuthShell from '../components/AuthShell';
import { normalizeCedula, validCedula } from '../lib/validation';

/**
 * Paso único para quien todavía entra con un usuario con letras: registra su
 * cédula, que desde ese momento es su usuario de ingreso.
 */
export default function RegistrarCedula() {
  const user = useUser();
  const { applySession, logout } = useAuth();
  const [cedula, setCedula] = useState('');
  const [confirm, setConfirm] = useState('');
  const [password, setPassword] = useState('');
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [fields, setFields] = useState<Record<string, string>>({});

  const badCedula = cedula !== '' && !validCedula(cedula);
  const mismatch = confirm !== '' && confirm !== cedula;
  const canSubmit = validCedula(cedula) && confirm === cedula && password !== '' && !loading;

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!canSubmit) return;
    setLoading(true);
    setError(null);
    setFields({});
    try {
      const session = await post<Session>('/api/auth/set-cedula', { cedula, current_password: password });
      applySession(session);
    } catch (err) {
      if (err instanceof ApiError && Object.keys(err.fields).length > 0) setFields(err.fields);
      else setError(errorMessage(err));
      setLoading(false);
    }
  };

  return (
    <AuthShell
      title="Registra tu cédula"
      subtitle={`Hola, ${user.full_name}. Ahora se ingresa con la cédula. Regístrala una sola vez: desde hoy entras con ella en lugar de "${user.username}". Tu contraseña no cambia.`}
    >
      <Form onSubmit={submit} error={!!error}>
        <Form.Input
          id="tt-cedula-numero"
          label="Tu cédula"
          placeholder="Solo números, sin puntos"
          inputMode="numeric"
          autoComplete="off"
          autoFocus
          value={cedula}
          onChange={(_, d) => setCedula(normalizeCedula(d.value))}
          error={(badCedula ? 'Escribe la cédula solo con números, entre 5 y 12 dígitos.' : fields.cedula) || undefined}
        />
        <Form.Input
          id="tt-cedula-confirmar"
          label="Confirma tu cédula"
          inputMode="numeric"
          autoComplete="off"
          value={confirm}
          onChange={(_, d) => setConfirm(normalizeCedula(d.value))}
          error={mismatch ? 'Las cédulas no coinciden.' : undefined}
        />
        <Form.Input
          id="tt-cedula-contrasena"
          label="Tu contraseña actual"
          type="password"
          autoComplete="current-password"
          value={password}
          onChange={(_, d) => setPassword(d.value)}
          error={fields.current_password || undefined}
        />
        <Message error size="small" content={error} />
        <Button primary type="submit" loading={loading} disabled={!canSubmit}>
          Guardar mi cédula
        </Button>
        <Button type="button" basic onClick={() => void logout()}>
          Salir
        </Button>
      </Form>
    </AuthShell>
  );
}
