import { useEffect, useMemo, useRef, useState, type FormEvent } from 'react';
import { Link } from 'react-router-dom';
import { Button, Checkbox, Form, Header, Icon, Message, Modal, Segment } from 'semantic-ui-react';
import { ApiError, errorMessage, get, post } from '../api/client';
import type { CatalogItem, FormRules, Solicitud } from '../api/types';
import { useUser } from '../auth/AuthContext';
import PageHeader from '../components/PageHeader';
import { ESTADO_LABEL } from '../lib/format';
import { useCatalogs } from '../lib/useCatalogs';
import { normalizeDocument, normalizeName, onlyDigits, validDocument, validName, validPhone } from '../lib/validation';
import type { Estado } from '../api/types';

interface Values {
  regional_id: number | null;
  tienda_id: number | null;
  operacion_id: number | null;
  producto_id: number | null;
  nombre_cliente: string;
  tipo_documento_id: number | null;
  numero_documento: string;
  numero_contacto_1: string;
  numero_contacto_2: string;
  numero_qr: string;
  acepta_habeas_data: boolean;
}

type Errors = Partial<Record<keyof Values, string>>;

const options = (items: CatalogItem[]) => items.map((i) => ({ key: i.id, value: i.id, text: i.label }));

export default function Formulario() {
  const user = useUser();
  const { catalogs, error: catalogError } = useCatalogs();
  const [rules, setRules] = useState<FormRules | null>(null);
  const [rulesError, setRulesError] = useState<string | null>(null);

  const empty = useMemo<Values>(
    () => ({
      regional_id: user.regional_id,
      tienda_id: user.tienda_id,
      operacion_id: null,
      producto_id: null,
      nombre_cliente: '',
      tipo_documento_id: null,
      numero_documento: '',
      numero_contacto_1: '',
      numero_contacto_2: '',
      numero_qr: '',
      acepta_habeas_data: false,
    }),
    [user.regional_id, user.tienda_id],
  );
  const [v, setV] = useState<Values>(empty);
  const [touched, setTouched] = useState<Partial<Record<keyof Values, boolean>>>({});
  const [serverErrors, setServerErrors] = useState<Errors>({});
  const [submitting, setSubmitting] = useState(false);
  const submittingRef = useRef(false); // evita el doble envío aunque se haga doble clic
  const [created, setCreated] = useState<Solicitud | null>(null);
  const [duplicate, setDuplicate] = useState<{ id: number; estado: Estado } | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [noticeOpen, setNoticeOpen] = useState(false);
  const nameRef = useRef<HTMLInputElement | null>(null);

  useEffect(() => {
    get<FormRules>('/api/form/rules')
      .then(setRules)
      .catch((e) => setRulesError(errorMessage(e)));
  }, []);

  const digits = rules?.phone_digits ?? 10;
  const tipoDoc = catalogs?.TIPO_DOCUMENTO.find((t) => t.id === v.tipo_documento_id) ?? null;
  const tiendas = useMemo(
    () => (catalogs ? catalogs.TIENDA.filter((t) => v.regional_id == null || t.parent_id === v.regional_id) : []),
    [catalogs, v.regional_id],
  );
  const tiendaFija = user.tienda_id != null;

  // Validación inmediata con las mismas reglas del backend.
  const errors = useMemo<Errors>(() => {
    const e: Errors = {};
    if (!v.regional_id) e.regional_id = 'Selecciona la regional.';
    if (!v.tienda_id) e.tienda_id = 'Selecciona la tienda.';
    if (!v.operacion_id) e.operacion_id = 'Selecciona la operación.';
    if (!v.producto_id) e.producto_id = 'Selecciona el producto.';
    if (!validName(normalizeName(v.nombre_cliente), rules?.name_min_length, rules?.name_max_length))
      e.nombre_cliente = 'Escribe el nombre completo, solo letras (mínimo 3).';
    if (!v.tipo_documento_id) e.tipo_documento_id = 'Selecciona el tipo de documento.';
    const doc = normalizeDocument(v.numero_documento);
    if (!doc) e.numero_documento = 'Escribe el número de documento.';
    else if (tipoDoc && !validDocument(doc, tipoDoc.validation_pattern, rules?.default_document_pattern ?? '^[A-Z0-9]{5,15}$'))
      e.numero_documento = `El número no cumple el formato de ${tipoDoc.label}.`;
    if (!validPhone(v.numero_contacto_1, digits)) e.numero_contacto_1 = `Debe tener exactamente ${digits} dígitos.`;
    if (v.numero_contacto_2) {
      if (!validPhone(v.numero_contacto_2, digits)) e.numero_contacto_2 = `Debe tener exactamente ${digits} dígitos.`;
      else if (v.numero_contacto_2 === v.numero_contacto_1) e.numero_contacto_2 = 'Debe ser distinto al contacto 1.';
    }
    if (!validPhone(v.numero_qr, digits)) e.numero_qr = `Debe tener exactamente ${digits} dígitos.`;
    if (!v.acepta_habeas_data) e.acepta_habeas_data = 'El cliente debe autorizar el tratamiento de sus datos.';
    return e;
  }, [v, tipoDoc, rules, digits]);

  const set = <K extends keyof Values>(key: K, value: Values[K]) => {
    setV((prev) => ({ ...prev, [key]: value }));
    setServerErrors((prev) => ({ ...prev, [key]: undefined }));
  };
  const touch = (key: keyof Values) => setTouched((prev) => ({ ...prev, [key]: true }));
  const show = (key: keyof Values): string | undefined => serverErrors[key] || (touched[key] ? errors[key] : undefined);
  const phoneIcon = (key: 'numero_contacto_1' | 'numero_contacto_2' | 'numero_qr') =>
    v[key] && validPhone(v[key], digits) && !errors[key] ? <Icon name="check circle" className="tt-ok-icon" /> : undefined;

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (submittingRef.current) return;
    setCreated(null);
    setDuplicate(null);
    setError(null);
    if (Object.keys(errors).length > 0) {
      setTouched(Object.fromEntries(Object.keys(v).map((k) => [k, true])));
      return;
    }
    submittingRef.current = true;
    setSubmitting(true);
    try {
      const res = await post<{ solicitud: Solicitud }>('/api/solicitudes', {
        ...v,
        habeas_data_notice_id: rules?.habeas_data?.id ?? 0,
      });
      setCreated(res.solicitud);
      // Limpieza tras guardar: se conservan regional, tienda y operación para
      // registrar al siguiente cliente más rápido.
      setV({ ...empty, regional_id: v.regional_id, tienda_id: v.tienda_id, operacion_id: v.operacion_id });
      setTouched({});
      setServerErrors({});
      nameRef.current?.focus();
    } catch (err) {
      if (err instanceof ApiError && err.code === 'duplicate_request') {
        setDuplicate({ id: Number(err.data.solicitud_id), estado: err.data.estado as Estado });
      } else if (err instanceof ApiError && Object.keys(err.fields).length > 0) {
        setServerErrors(err.fields as Errors);
        setError('Revisa los campos marcados.');
      } else {
        setError(errorMessage(err));
      }
    } finally {
      submittingRef.current = false;
      setSubmitting(false);
    }
  };

  const loadError = catalogError || rulesError;

  return (
    <div className="tt-page tt-page-medium">
      <PageHeader
        icon="edit outline"
        title="Nueva solicitud de cancelación"
        subtitle="Los campos con * son obligatorios. La solicitud entra a la cola del Call Center."
      />

      {loadError && <Message negative content={loadError} />}
      {created && (
        <Message positive className="tt-success" onDismiss={() => setCreated(null)}>
          <Message.Header>Solicitud #{created.id} registrada</Message.Header>
          {created.nombre_cliente} · {created.tipo_documento} {created.numero_documento}. Quedó pendiente en la cola de gestión.
        </Message>
      )}
      {duplicate && (
        <Message warning onDismiss={() => setDuplicate(null)}>
          <Message.Header>Este cliente ya tiene una solicitud abierta</Message.Header>
          La solicitud #{duplicate.id} está en estado {ESTADO_LABEL[duplicate.estado] ?? duplicate.estado} para el mismo producto y
          operación. No se creó una nueva. <Link to={`/busqueda?q=${duplicate.id}&by=id`}>Ver la solicitud</Link>
        </Message>
      )}
      {error && <Message negative content={error} />}

      <Segment loading={!catalogs || !rules} className="tt-card">
        <Form onSubmit={submit} noValidate>
          <Header as="h4" className="tt-section">Origen</Header>
          <Form.Group widths="equal">
            <Form.Select
              id="tt-formulario-regional"
              required
              label="Regional"
              placeholder="Selecciona"
              options={options(catalogs?.REGIONAL ?? [])}
              value={v.regional_id ?? ''}
              disabled={tiendaFija}
              onChange={(_, d) => {
                set('regional_id', Number(d.value));
                set('tienda_id', null);
              }}
              onBlur={() => touch('regional_id')}
              error={show('regional_id')}
            />
            <Form.Select
              id="tt-formulario-tienda"
              required
              label="Tienda"
              placeholder={v.regional_id ? 'Selecciona' : 'Primero elige la regional'}
              options={options(tiendas)}
              value={v.tienda_id ?? ''}
              disabled={tiendaFija || !v.regional_id}
              onChange={(_, d) => set('tienda_id', Number(d.value))}
              onBlur={() => touch('tienda_id')}
              error={show('tienda_id')}
            />
          </Form.Group>
          <Form.Group widths="equal">
            <Form.Select
              id="tt-formulario-operacion"
              required
              label="Operación"
              placeholder="Selecciona"
              options={options(catalogs?.OPERACION ?? [])}
              value={v.operacion_id ?? ''}
              onChange={(_, d) => set('operacion_id', Number(d.value))}
              onBlur={() => touch('operacion_id')}
              error={show('operacion_id')}
            />
            <Form.Select
              id="tt-formulario-producto"
              required
              label="Producto"
              placeholder="Selecciona"
              options={options(catalogs?.PRODUCTO ?? [])}
              value={v.producto_id ?? ''}
              onChange={(_, d) => set('producto_id', Number(d.value))}
              onBlur={() => touch('producto_id')}
              error={show('producto_id')}
            />
          </Form.Group>

          <Header as="h4" className="tt-section">Cliente</Header>
          <Form.Input
              id="tt-formulario-nombre-del-cliente"
            required
            label="Nombre del cliente"
            placeholder="Nombres y apellidos"
            maxLength={rules?.name_max_length ?? 120}
            value={v.nombre_cliente}
            input={{ ref: nameRef, autoComplete: 'off' }}
            onChange={(_, d) => set('nombre_cliente', d.value)}
            onBlur={() => {
              set('nombre_cliente', normalizeName(v.nombre_cliente));
              touch('nombre_cliente');
            }}
            error={show('nombre_cliente')}
          />
          <Form.Group widths="equal">
            <Form.Select
              id="tt-formulario-tipo-de-documento"
              required
              label="Tipo de documento"
              placeholder="Selecciona"
              options={options(catalogs?.TIPO_DOCUMENTO ?? [])}
              value={v.tipo_documento_id ?? ''}
              onChange={(_, d) => set('tipo_documento_id', Number(d.value))}
              onBlur={() => touch('tipo_documento_id')}
              error={show('tipo_documento_id')}
            />
            <Form.Input
              id="tt-formulario-numero-de-documento"
              required
              label="Número de documento"
              placeholder="Sin puntos ni espacios"
              maxLength={20}
              value={v.numero_documento}
              input={{ autoComplete: 'off' }}
              onChange={(_, d) => set('numero_documento', d.value)}
              onBlur={() => {
                set('numero_documento', normalizeDocument(v.numero_documento));
                touch('numero_documento');
              }}
              error={show('numero_documento')}
            />
          </Form.Group>
          <Form.Group widths="equal">
            <Form.Input
              id="tt-formulario-numero-de-contacto-1"
              required
              label="Número de contacto 1"
              placeholder={`${digits} dígitos`}
              inputMode="numeric"
              value={v.numero_contacto_1}
              icon={phoneIcon('numero_contacto_1')}
              input={{ autoComplete: 'off' }}
              onChange={(_, d) => set('numero_contacto_1', onlyDigits(d.value, digits))}
              onBlur={() => touch('numero_contacto_1')}
              error={show('numero_contacto_1')}
            />
            <Form.Input
              id="tt-formulario-numero-de-contacto-2-opcional"
              label="Número de contacto 2 (opcional)"
              placeholder={`${digits} dígitos`}
              inputMode="numeric"
              value={v.numero_contacto_2}
              icon={phoneIcon('numero_contacto_2')}
              input={{ autoComplete: 'off' }}
              onChange={(_, d) => set('numero_contacto_2', onlyDigits(d.value, digits))}
              onBlur={() => touch('numero_contacto_2')}
              error={show('numero_contacto_2')}
            />
            <Form.Input
              id="tt-formulario-numero-desde-donde-se-escaneo-el-qr"
              required
              label="Número desde donde se escaneó el QR"
              placeholder={`${digits} dígitos`}
              inputMode="numeric"
              value={v.numero_qr}
              icon={phoneIcon('numero_qr')}
              input={{ autoComplete: 'off' }}
              onChange={(_, d) => set('numero_qr', onlyDigits(d.value, digits))}
              onBlur={() => touch('numero_qr')}
              error={show('numero_qr')}
            />
          </Form.Group>

          <Segment className={`tt-habeas${show('acepta_habeas_data') ? ' tt-habeas-error' : ''}`}>
            <Checkbox
              checked={v.acepta_habeas_data}
              disabled={!rules?.habeas_data}
              onChange={(_, d) => {
                set('acepta_habeas_data', !!d.checked);
                touch('acepta_habeas_data');
              }}
              label="El cliente autoriza el tratamiento de sus datos personales (Ley 1581 de 2012). *"
            />
            <div className="tt-habeas-actions">
              {rules?.habeas_data ? (
                <button type="button" className="tt-link" onClick={() => setNoticeOpen(true)}>
                  Leer el aviso de tratamiento de datos (versión {rules.habeas_data.version})
                </button>
              ) : (
                rules && <span className="tt-error-text">No hay un aviso vigente. Avisa a tu supervisor.</span>
              )}
            </div>
            {show('acepta_habeas_data') && <div className="tt-error-text">{show('acepta_habeas_data')}</div>}
          </Segment>

          <div className="tt-form-actions">
            <Button primary size="large" type="submit" loading={submitting} disabled={submitting || !catalogs || !rules}>
              <Icon name="save" />
              Registrar solicitud
            </Button>
            <Button
              type="button"
              basic
              disabled={submitting}
              onClick={() => {
                setV(empty);
                setTouched({});
                setServerErrors({});
                setError(null);
              }}
            >
              Limpiar
            </Button>
          </div>
        </Form>
      </Segment>

      <Modal open={noticeOpen} onClose={() => setNoticeOpen(false)} size="small" closeIcon>
        <Modal.Header>{rules?.habeas_data?.title}</Modal.Header>
        <Modal.Content scrolling>
          <p className="tt-legal">{rules?.habeas_data?.body}</p>
          <p className="tt-hint">Versión {rules?.habeas_data?.version}. Lee este aviso al cliente antes de marcar la autorización.</p>
        </Modal.Content>
        <Modal.Actions>
          <Button primary onClick={() => setNoticeOpen(false)}>
            Entendido
          </Button>
        </Modal.Actions>
      </Modal>
    </div>
  );
}
