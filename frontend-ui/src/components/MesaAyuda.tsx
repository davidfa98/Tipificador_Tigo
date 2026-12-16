import { useCallback, useRef, useState, type FormEvent } from 'react';
import { Button, Form, Icon, Loader, Message, Modal } from 'semantic-ui-react';
import { ApiError, errorMessage, get, post } from '../api/client';
import type { AuthConfig, HelpDeskOptions } from '../api/types';
import {
  normalizeCedula,
  normalizeEmail,
  normalizeName,
  onlyDigits,
  validCedula,
  validEmail,
  validName,
  validPhone,
} from '../lib/validation';
import Turnstile from './Turnstile';

// Mesa de ayuda de la pantalla de ingreso: un botón que abre un formulario
// corto para quien no puede entrar. No necesita sesión. El servidor solo
// guarda el caso: no dice si la cédula tiene cuenta ni cambia nada de ella,
// así que la respuesta es siempre la misma. Al correo le llegan el número de
// caso y, al cerrarlo, la respuesta.

const CEDULA_RULE = 'Escribe la cédula solo con números, entre 5 y 12 dígitos.';
const NAME_RULE = 'Escribe tu nombre completo, solo con letras.';
const PHONE_RULE = 'Debe tener exactamente 10 dígitos.';
const EMAIL_RULE = 'Escribe un correo válido, por ejemplo nombre@correo.com.';
const NAME_MIN = 3;
const NAME_MAX = 80;

interface Props {
  /** Llave pública de la verificación anti-bot, si el servidor la tiene activa. */
  siteKey: string | null;
  /** Cédula que la persona ya escribió en el ingreso, para no pedírsela otra vez. */
  cedula?: string;
  /** Motivo que se propone al abrir el formulario. */
  motivo?: string;
}

export default function MesaAyuda({ siteKey, cedula: knownCedula = '', motivo: suggested = '' }: Props) {
  const [open, setOpen] = useState(false);
  const [options, setOptions] = useState<HelpDeskOptions | null>(null);
  const [loadError, setLoadError] = useState(false);
  const [motivo, setMotivo] = useState('');
  const [cedula, setCedula] = useState('');
  const [nombre, setNombre] = useState('');
  const [telefono, setTelefono] = useState('');
  const [correo, setCorreo] = useState('');
  const [sentTo, setSentTo] = useState('');
  const [detalle, setDetalle] = useState('');
  const [fields, setFields] = useState<Record<string, string>>({});
  const [error, setError] = useState<string | null>(null);
  const [sending, setSending] = useState(false);
  const [sent, setSent] = useState(false);
  // Verificación anti-bot: la misma del ingreso, con su propio token.
  const [fetchedKey, setFetchedKey] = useState<string | null>(null);
  const [token, setToken] = useState('');
  const [widgetRound, setWidgetRound] = useState(0);
  const busy = useRef(false);

  const key = siteKey ?? fetchedKey;
  const onToken = useCallback((t: string) => setToken(t), []);

  const load = useCallback(() => {
    setLoadError(false);
    get<HelpDeskOptions>('/api/mesa-ayuda/motivos')
      .then(setOptions)
      .catch(() => setLoadError(true));
  }, []);

  const show = () => {
    setMotivo(suggested);
    setCedula(normalizeCedula(knownCedula));
    setNombre('');
    setTelefono('');
    setCorreo('');
    setDetalle('');
    setFields({});
    setError(null);
    setSent(false);
    setToken('');
    setWidgetRound((n) => n + 1);
    setOpen(true);
    if (!options) load();
  };

  const close = () => {
    if (!sending) setOpen(false);
  };

  const reason = options?.motivos.find((m) => m.code === motivo) ?? null;
  const detalleMin = options?.detalle_min ?? 10;
  const detalleMax = options?.detalle_max ?? 500;
  const detalleLen = [...detalle.trim()].length;
  const nombreOk = validName(normalizeName(nombre), NAME_MIN, NAME_MAX);
  const correoOk = validEmail(normalizeEmail(correo));
  const detalleShort = !!reason?.detalle_obligatorio && detalleLen < detalleMin;
  const waitingCheck = !!key && !token;
  const ready =
    !!reason &&
    validCedula(cedula) &&
    nombreOk &&
    validPhone(telefono) &&
    correoOk &&
    !detalleShort && detalleLen <= detalleMax && !waitingCheck;

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    // El formulario vive en un modal: su envío no debe llegar al de ingreso.
    e.stopPropagation();
    if (busy.current || !ready) return;
    busy.current = true;
    setSending(true);
    setError(null);
    setFields({});
    try {
      await post('/api/mesa-ayuda/casos', {
        motivo,
        cedula,
        nombre: nombre.trim(),
        telefono,
        correo: normalizeEmail(correo),
        detalle: detalle.trim(),
        ...(token ? { turnstile_token: token } : {}),
      });
      setSentTo(normalizeEmail(correo));
      setSent(true);
    } catch (err) {
      if (err instanceof ApiError && err.code === 'validation_error') setFields(err.fields);
      setError(errorMessage(err));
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
      setSending(false);
    }
  };

  let content;
  if (sent) {
    content = (
      <Message positive icon>
        <Icon name="check circle" />
        <Message.Content>
          <Message.Header>Recibimos tu solicitud</Message.Header>
          <p>
            Te enviaremos el número de caso a <strong>{sentTo}</strong>. Si no lo ves en unos minutos, revisa la carpeta de
            correo no deseado. Si ya tenías una solicitud abierta por este motivo, la seguimos con el mismo número.
          </p>
          <p>
            La mesa de ayuda confirmará tu identidad antes de cambiar algo en tu cuenta. Nunca te pediremos tu contraseña.
          </p>
        </Message.Content>
      </Message>
    );
  } else if (loadError) {
    content = (
      <Message warning>
        <p>No se pudo abrir el formulario. Revisa tu conexión e intenta de nuevo.</p>
        <Button type="button" basic size="small" onClick={load}>
          <Icon name="redo" />
          Reintentar
        </Button>
      </Message>
    );
  } else if (!options) {
    content = <Loader active inline="centered" content="Cargando" />;
  } else {
    content = (
      <>
        <p className="tt-hint tt-helpdesk-intro">
          Cuéntanos qué pasa. Por seguridad, la mesa de ayuda confirma tu identidad antes de cambiar algo en tu cuenta.
        </p>
        <Form id="tt-ayuda-form" onSubmit={submit} error={!!error}>
          <Form.Select
            id="tt-ayuda-motivo"
            required
            label="¿Qué necesitas?"
            placeholder="Selecciona"
            options={options.motivos.map((m) => ({ key: m.code, value: m.code, text: m.label }))}
            value={motivo}
            onChange={(_, d) => setMotivo(String(d.value ?? ''))}
            error={fields.motivo || undefined}
          />
          {reason?.ayuda && (
            <p className="tt-hint tt-helpdesk-tip">
              <Icon name="info circle" />
              {reason.ayuda}
            </p>
          )}
          <Form.Input
            id="tt-ayuda-cedula"
            required
            label="Tu cédula"
            placeholder="Solo números, sin puntos"
            inputMode="numeric"
            autoComplete="off"
            value={cedula}
            onChange={(_, d) => setCedula(normalizeCedula(d.value))}
            error={(cedula !== '' && !validCedula(cedula) ? CEDULA_RULE : fields.cedula) || undefined}
          />
          <Form.Input
            id="tt-ayuda-nombre"
            required
            label="Nombre completo"
            autoComplete="name"
            maxLength={NAME_MAX}
            value={nombre}
            onChange={(_, d) => setNombre(d.value)}
            error={(nombre.trim() !== '' && !nombreOk ? NAME_RULE : fields.nombre) || undefined}
          />
          <Form.Input
            id="tt-ayuda-telefono"
            required
            label="Celular de contacto"
            placeholder="10 dígitos"
            inputMode="numeric"
            autoComplete="tel-national"
            value={telefono}
            onChange={(_, d) => setTelefono(onlyDigits(d.value))}
            error={(telefono !== '' && !validPhone(telefono) ? PHONE_RULE : fields.telefono) || undefined}
          />
          <Form.Input
            id="tt-ayuda-correo"
            required
            type="email"
            label="Correo electrónico"
            placeholder="nombre@correo.com"
            inputMode="email"
            autoComplete="email"
            maxLength={254}
            value={correo}
            onChange={(_, d) => setCorreo(d.value)}
            error={(correo.trim() !== '' && !correoOk ? EMAIL_RULE : fields.correo) || undefined}
          />
          <p className="tt-hint tt-helpdesk-note">Ahí te llegan el número de caso y la respuesta. Puede ser tu correo personal.</p>
          <Form.TextArea
            id="tt-ayuda-detalle"
            required={!!reason?.detalle_obligatorio}
            label={reason?.detalle_obligatorio ? 'Cuéntanos qué pasó' : 'Cuéntanos qué pasó (opcional)'}
            placeholder="No escribas aquí tu contraseña ni tus códigos."
            rows={3}
            maxLength={detalleMax}
            value={detalle}
            onChange={(_, d) => setDetalle(String(d.value ?? ''))}
            error={
              (detalle.trim() !== '' && detalleShort ? `Escribe al menos ${detalleMin} caracteres.` : fields.detalle) || undefined
            }
          />
          <div className="tt-counter">
            {detalleLen}/{detalleMax}
          </div>
          {key && <Turnstile key={widgetRound} siteKey={key} onToken={onToken} action="mesa-ayuda" />}
          <Message error size="small" content={error} />
        </Form>
      </>
    );
  }

  return (
    <>
      <div className="tt-helpdesk">
        <span>¿No puedes ingresar?</span>
        <Button type="button" basic size="small" onClick={show}>
          <Icon name="life ring outline" />
          Mesa de ayuda
        </Button>
      </div>
      <Modal open={open} onClose={close} size="tiny" closeIcon closeOnDimmerClick={false}>
        <Modal.Header>Mesa de ayuda</Modal.Header>
        <Modal.Content>{content}</Modal.Content>
        <Modal.Actions>
          {sent || !options ? (
            <Button primary={sent} basic={!sent} onClick={() => setOpen(false)}>
              Cerrar
            </Button>
          ) : (
            <>
              <Button basic onClick={close} disabled={sending}>
                Cancelar
              </Button>
              <Button primary type="submit" form="tt-ayuda-form" loading={sending} disabled={sending || !ready}>
                Enviar
              </Button>
            </>
          )}
        </Modal.Actions>
      </Modal>
    </>
  );
}
