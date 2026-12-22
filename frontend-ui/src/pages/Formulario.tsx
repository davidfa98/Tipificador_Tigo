import { useEffect, useMemo, useRef, useState, type FormEvent } from 'react';
import { Link } from 'react-router-dom';
import { Button, Form, Header, Icon, Message, Segment } from 'semantic-ui-react';
import { ApiError, errorMessage, get, post } from '../api/client';
import type { CatalogItem, Estado, FormRules, Solicitud } from '../api/types';
import { useUser } from '../auth/AuthContext';
import PageHeader from '../components/PageHeader';
import { LEGAL_PATHS } from '../legal/config';
import { ESTADO_LABEL, formatDateTime } from '../lib/format';
import { useCatalogs } from '../lib/useCatalogs';
import {
  normalizeDocument,
  normalizeName,
  normalizeSentence,
  onlyDigits,
  validDocument,
  validName,
  validPhone,
} from '../lib/validation';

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
  motivo_escalamiento_id: number | null;
  /** «¿Cuál otro motivo?»: solo cuando el motivo es Otro motivo. */
  motivo_escalamiento_otro: string;
}

type Errors = Partial<Record<keyof Values, string>>;

// Orden de los campos en pantalla y el control que le corresponde a cada uno,
// para llevar al asesor al primero que tenga un error.
const FIELD_IDS: [keyof Values, string][] = [
  ['regional_id', 'tt-formulario-regional'],
  ['tienda_id', 'tt-formulario-tienda'],
  ['operacion_id', 'tt-formulario-operacion'],
  ['producto_id', 'tt-formulario-producto'],
  ['nombre_cliente', 'tt-formulario-nombre-del-cliente'],
  ['tipo_documento_id', 'tt-formulario-tipo-de-documento'],
  ['numero_documento', 'tt-formulario-numero-de-documento'],
  ['numero_contacto_1', 'tt-formulario-numero-de-contacto-1'],
  ['numero_contacto_2', 'tt-formulario-numero-de-contacto-2-opcional'],
  ['numero_qr', 'tt-formulario-numero-desde-donde-se-escaneo-el-qr'],
  ['motivo_escalamiento_id', 'tt-formulario-motivo-de-escalamiento'],
  ['motivo_escalamiento_otro', 'tt-formulario-cual-otro-motivo'],
];

/** Solicitud abierta de un cliente: mientras exista no se puede registrar otra. */
interface OpenRequest {
  /** Tipo y número de documento a los que corresponde el aviso. */
  key: string;
  id: number;
  estado: Estado;
  created_at: string | null;
}

const clientKey = (tipo: number | null, doc: string) => `${tipo ?? ''}:${normalizeDocument(doc)}`;

// Tiempo que el botón se queda mostrando la confirmación de registro.
const SAVED_MS = 2800;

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
      motivo_escalamiento_id: null,
      motivo_escalamiento_otro: '',
    }),
    [user.regional_id, user.tienda_id],
  );
  const [v, setV] = useState<Values>(empty);
  const [touched, setTouched] = useState<Partial<Record<keyof Values, boolean>>>({});
  const [serverErrors, setServerErrors] = useState<Errors>({});
  const [submitting, setSubmitting] = useState(false);
  const submittingRef = useRef(false); // evita el doble envío aunque se haga doble clic
  // Resultado del último envío. Se muestra junto al botón, que es donde el
  // asesor tiene la vista al registrar.
  const [created, setCreated] = useState<Solicitud | null>(null);
  const [justSaved, setJustSaved] = useState(false);
  const [duplicate, setDuplicate] = useState<OpenRequest | null>(null);
  const [error, setError] = useState<string | null>(null);
  // Aviso anticipado: el cliente que se está digitando ya tiene una solicitud abierta.
  const [openRequest, setOpenRequest] = useState<OpenRequest | null>(null);
  const nameRef = useRef<HTMLInputElement | null>(null);
  const statusRef = useRef<HTMLDivElement | null>(null);
  const savedTimer = useRef<number | undefined>(undefined);
  const lastCheck = useRef('');

  useEffect(() => {
    get<FormRules>('/api/form/rules')
      .then(setRules)
      .catch((e) => setRulesError(errorMessage(e)));
  }, []);
  useEffect(() => () => window.clearTimeout(savedTimer.current), []);
  // El resultado queda a la vista aunque el botón esté al borde de la pantalla.
  useEffect(() => {
    if (created || duplicate || error) statusRef.current?.scrollIntoView({ block: 'nearest', behavior: 'smooth' });
  }, [created, duplicate, error]);

  const digits = rules?.phone_digits ?? 10;
  const tipoDoc = catalogs?.TIPO_DOCUMENTO.find((t) => t.id === v.tipo_documento_id) ?? null;
  const tiendas = useMemo(
    () => (catalogs ? catalogs.TIENDA.filter((t) => v.regional_id == null || t.parent_id === v.regional_id) : []),
    [catalogs, v.regional_id],
  );
  const tiendaFija = user.tienda_id != null;
  // «Otro motivo» pide escribir cuál. Se reconoce por su código, no por su
  // nombre, que el Líder puede cambiar en Catálogos.
  const otroMax = rules?.escalation_other_max_length ?? 200;
  const motivo = catalogs?.MOTIVO_ESCALAMIENTO?.find((m) => m.id === v.motivo_escalamiento_id) ?? null;
  const esOtroMotivo = motivo != null && motivo.code === (rules?.escalation_other_code ?? 'OTRO_MOTIVO');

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
    if (!v.motivo_escalamiento_id) e.motivo_escalamiento_id = 'Selecciona el motivo de escalamiento.';
    if (esOtroMotivo) {
      const otro = normalizeSentence(v.motivo_escalamiento_otro);
      if (!otro) e.motivo_escalamiento_otro = 'Escribe cuál es el otro motivo.';
      else if ([...otro].length > otroMax) e.motivo_escalamiento_otro = `El motivo no puede superar ${otroMax} caracteres.`;
    }
    return e;
  }, [v, tipoDoc, rules, digits, esOtroMotivo, otroMax]);

  const set = <K extends keyof Values>(key: K, value: Values[K]) => {
    setV((prev) => ({ ...prev, [key]: value }));
    setServerErrors((prev) => ({ ...prev, [key]: undefined }));
  };
  const touch = (key: keyof Values) => setTouched((prev) => ({ ...prev, [key]: true }));
  const show = (key: keyof Values): string | undefined => serverErrors[key] || (touched[key] ? errors[key] : undefined);
  const phoneIcon = (key: 'numero_contacto_1' | 'numero_contacto_2' | 'numero_qr') =>
    v[key] && validPhone(v[key], digits) && !errors[key] ? <Icon name="check circle" className="tt-ok-icon" /> : undefined;

  const clearResult = () => {
    window.clearTimeout(savedTimer.current);
    setJustSaved(false);
    setCreated(null);
    setDuplicate(null);
    setError(null);
  };

  // Lleva la vista y el cursor al primer campo con error.
  const focusFirstError = (withErrors: Errors) => {
    const first = FIELD_IDS.find(([key]) => withErrors[key]);
    const el = first && document.getElementById(first[1]);
    if (!el) return;
    el.scrollIntoView({ block: 'center', behavior: 'smooth' });
    (el.matches('input') ? el : (el.querySelector<HTMLElement>('input') ?? el)).focus({ preventScroll: true });
  };

  // Consulta si el cliente ya tiene una solicitud abierta, para avisar antes de
  // que el asesor llene el resto. Es una ayuda: quien decide es el servidor al
  // registrar, así que si la consulta falla no se muestra nada.
  const checkOpenRequest = (tipoId: number | null, rawDoc: string) => {
    const doc = normalizeDocument(rawDoc);
    const tipo = catalogs?.TIPO_DOCUMENTO.find((t) => t.id === tipoId);
    const key = clientKey(tipoId, doc);
    lastCheck.current = key;
    if (!tipo || !validDocument(doc, tipo.validation_pattern, rules?.default_document_pattern ?? '^[A-Z0-9]{5,15}$')) return;
    get<{ abierta: { id: number; estado_gestion: Estado; created_at: string } | null }>(
      `/api/solicitudes/abierta?tipo_documento_id=${tipo.id}&numero_documento=${encodeURIComponent(doc)}`,
    )
      .then((r) => {
        if (lastCheck.current !== key) return;
        setOpenRequest(r.abierta ? { key, id: r.abierta.id, estado: r.abierta.estado_gestion, created_at: r.abierta.created_at } : null);
      })
      .catch(() => undefined);
  };

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (submittingRef.current) return;
    clearResult();
    if (Object.keys(errors).length > 0) {
      setTouched(Object.fromEntries(Object.keys(v).map((k) => [k, true])));
      setError('Faltan datos o hay datos con error. Revisa los campos marcados en rojo.');
      focusFirstError(errors);
      return;
    }
    submittingRef.current = true;
    setSubmitting(true);
    const key = clientKey(v.tipo_documento_id, v.numero_documento);
    lastCheck.current = key; // una consulta previa que llegue tarde ya no aplica
    try {
      const res = await post<{ solicitud: Solicitud }>('/api/solicitudes', {
        ...v,
        motivo_escalamiento_otro: esOtroMotivo ? normalizeSentence(v.motivo_escalamiento_otro) : '',
      });
      setCreated(res.solicitud);
      setJustSaved(true);
      savedTimer.current = window.setTimeout(() => setJustSaved(false), SAVED_MS);
      // Limpieza tras guardar: se conservan regional, tienda y operación para
      // registrar al siguiente cliente más rápido.
      setV({ ...empty, regional_id: v.regional_id, tienda_id: v.tienda_id, operacion_id: v.operacion_id });
      setTouched({});
      setServerErrors({});
      setOpenRequest(null);
      // Con teclado físico el cursor queda listo en el nombre del siguiente
      // cliente, sin mover la pantalla para que se vea la confirmación. En
      // celular no se enfoca: abriría el teclado encima de la confirmación.
      if (window.matchMedia('(pointer: fine)').matches) nameRef.current?.focus({ preventScroll: true });
    } catch (err) {
      if (err instanceof ApiError && err.code === 'duplicate_request') {
        const open: OpenRequest = {
          key,
          id: Number(err.data.solicitud_id),
          estado: err.data.estado as Estado,
          created_at: typeof err.data.created_at === 'string' ? err.data.created_at : null,
        };
        setDuplicate(open);
        setOpenRequest(open);
      } else if (err instanceof ApiError && Object.keys(err.fields).length > 0) {
        setServerErrors(err.fields as Errors);
        setError('Revisa los campos marcados en rojo.');
        focusFirstError(err.fields as Errors);
      } else {
        setError(errorMessage(err));
      }
    } finally {
      submittingRef.current = false;
      setSubmitting(false);
    }
  };

  const loadError = catalogError || rulesError;
  // El aviso anticipado solo vale para el documento que está escrito ahora.
  const openNow = openRequest && openRequest.key === clientKey(v.tipo_documento_id, v.numero_documento) ? openRequest : null;
  const openLink = (o: OpenRequest) => <Link to={`/busqueda?q=${o.id}&by=id`}>Ver la solicitud</Link>;
  const openDetail = (o: OpenRequest) =>
    `${ESTADO_LABEL[o.estado] ?? o.estado}${o.created_at ? `, registrada el ${formatDateTime(o.created_at)}` : ''}`;

  return (
    <div className="tt-page tt-page-medium">
      <PageHeader
        icon="edit outline"
        title="Nueva solicitud de cancelación"
        subtitle="Los campos con * son obligatorios. La solicitud entra a la cola del Call Center."
      />

      {loadError && <Message negative content={loadError} />}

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
              onChange={(_, d) => {
                set('tipo_documento_id', Number(d.value));
                checkOpenRequest(Number(d.value), v.numero_documento);
              }}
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
                checkOpenRequest(v.tipo_documento_id, v.numero_documento);
              }}
              error={show('numero_documento')}
            />
          </Form.Group>
          {openNow && (
            <div className="tt-form-note tt-form-note-warning" role="status">
              <Icon name="warning circle" />
              <span>
                Este cliente ya tiene abierta la solicitud <strong>#{openNow.id}</strong> ({openDetail(openNow)}). No se puede
                registrar otra hasta que el Call Center la cierre. {openLink(openNow)}
              </span>
            </div>
          )}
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

          <Header as="h4" className="tt-section">Escalamiento</Header>
          <Form.Select
            id="tt-formulario-motivo-de-escalamiento"
            required
            label="Motivo de escalamiento"
            placeholder="¿Por qué se escala al Call Center?"
            options={options(catalogs?.MOTIVO_ESCALAMIENTO ?? [])}
            value={v.motivo_escalamiento_id ?? ''}
            onChange={(_, d) => set('motivo_escalamiento_id', Number(d.value))}
            onBlur={() => touch('motivo_escalamiento_id')}
            error={show('motivo_escalamiento_id')}
          />
          {esOtroMotivo && (
            <>
              <Form.TextArea
                id="tt-formulario-cual-otro-motivo"
                required
                label="¿Cuál otro motivo?"
                placeholder="Cuéntalo en una frase"
                rows={2}
                maxLength={otroMax}
                value={v.motivo_escalamiento_otro}
                onChange={(_, d) => set('motivo_escalamiento_otro', String(d.value ?? ''))}
                onBlur={() => {
                  set('motivo_escalamiento_otro', normalizeSentence(v.motivo_escalamiento_otro));
                  touch('motivo_escalamiento_otro');
                }}
                error={show('motivo_escalamiento_otro')}
              />
              <div className="tt-counter">
                {[...v.motivo_escalamiento_otro].length}/{otroMax}
              </div>
            </>
          )}

          {/* Aviso de privacidad en el momento de recoger los datos. El enlace
              abre en otra pestaña para no perder lo que ya se escribió. */}
          <p className="tt-hint tt-form-privacy">
            Antes de registrar, infórmale al cliente que sus datos se guardan para atender esta solicitud y hacerle
            seguimiento, y que puede consultar la{' '}
            <a href={LEGAL_PATHS.privacidad} target="_blank" rel="noopener noreferrer">
              política de tratamiento de datos
            </a>
            .
          </p>

          <div className="tt-form-actions">
            <Button
              primary
              size="large"
              type="submit"
              className={`tt-submit${justSaved ? ' tt-saved' : ''}`}
              loading={submitting}
              disabled={submitting || !catalogs || !rules}
            >
              {justSaved && created ? (
                <>
                  <svg className="tt-check" viewBox="0 0 24 24" aria-hidden="true">
                    <path d="M5 12.5l4.5 4.5L19 7.5" />
                  </svg>
                  Solicitud #{created.id} registrada
                </>
              ) : (
                <>
                  <Icon name="save" />
                  Registrar solicitud
                </>
              )}
            </Button>
            <Button
              type="button"
              basic
              disabled={submitting}
              onClick={() => {
                setV(empty);
                setTouched({});
                setServerErrors({});
                setOpenRequest(null);
                clearResult();
              }}
            >
              Limpiar
            </Button>
          </div>

          {/* Resultado del envío, junto al botón. */}
          <div className="tt-form-status" ref={statusRef} role="status" aria-live="polite">
            {created && (
              <div className="tt-form-note tt-form-note-ok">
                <Icon name="check circle" />
                <span>
                  <strong>Solicitud #{created.id} registrada.</strong> {created.nombre_cliente} · {created.tipo_documento}{' '}
                  {created.numero_documento}. Ya está en la cola del Call Center.
                </span>
              </div>
            )}
            {duplicate && (
              <div className="tt-form-note tt-form-note-warning">
                <Icon name="warning circle" />
                <span>
                  <strong>No se registró.</strong> Este cliente ya tiene abierta la solicitud #{duplicate.id} (
                  {openDetail(duplicate)}). Podrás registrarlo de nuevo cuando esa solicitud se cierre. {openLink(duplicate)}
                </span>
              </div>
            )}
            {error && (
              <div className="tt-form-note tt-form-note-error">
                <Icon name="times circle" />
                <span>{error}</span>
              </div>
            )}
          </div>
        </Form>
      </Segment>
    </div>
  );
}
