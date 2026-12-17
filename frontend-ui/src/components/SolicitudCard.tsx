import { Feed, Header, Icon } from 'semantic-ui-react';
import type { HistoryEntry, Solicitud } from '../api/types';
import { ACCION_LABEL, ESTADO_LABEL, ago, formatDateTime } from '../lib/format';
import EstadoLabel from './EstadoLabel';

export function Field({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="tt-field">
      <dt className="tt-field-label">{label}</dt>
      <dd className="tt-field-value">{children}</dd>
    </div>
  );
}

/** Teléfono grande y tocable: en celular abre la llamada directamente. */
export function CallLink({ label, phone }: { label: string; phone: string }) {
  return (
    <a className="tt-call" href={`tel:${phone}`}>
      <span className="tt-call-icon" aria-hidden="true">
        <Icon name="phone" />
      </span>
      <span className="tt-call-text">
        <span className="tt-call-label">{label}</span>
        <span className="tt-call-number">{phone}</span>
      </span>
    </a>
  );
}

/** Teléfono oculto: solo los últimos dígitos, sin enlace para llamar. */
function HiddenPhone({ label, phone }: { label: string; phone: string }) {
  return (
    <div className="tt-call tt-call-hidden">
      <span className="tt-call-icon" aria-hidden="true">
        <Icon name="lock" />
      </span>
      <span className="tt-call-text">
        <span className="tt-call-label">{label}</span>
        <span className="tt-call-number">{phone}</span>
      </span>
    </div>
  );
}

/**
 * Datos clave del cliente y estado actual de la gestión (solo lectura). Cuando
 * el servidor envía los datos ocultos (s.datos_ocultos), el nombre llega
 * parcial y del documento y los teléfonos solo llegan los últimos 3 dígitos:
 * el dato completo nunca está en el navegador.
 */
export function SolicitudData({ s }: { s: Solicitud }) {
  const Phone = s.datos_ocultos ? HiddenPhone : CallLink;
  return (
    <div className="tt-solicitud">
      <div className="tt-solicitud-head">
        <div>
          <h3 className="tt-solicitud-title">{s.nombre_cliente}</h3>
          <p className="tt-solicitud-meta">
            Solicitud #{s.id} · registrada {ago(s.created_at)} ({formatDateTime(s.created_at)}) por {s.created_by}
          </p>
        </div>
        <EstadoLabel estado={s.estado_gestion} size="medium" />
      </div>
      {s.datos_ocultos && (
        <p className="tt-datos-ocultos">
          <Icon name="shield alternate" />
          Datos del cliente ocultos por protección de datos. Los ve completos el asesor que tiene tomada la solicitud.
        </p>
      )}
      {s.motivo_escalamiento && (
        <div className="tt-escalamiento">
          <div className="tt-field-label">Motivo de escalamiento</div>
          {s.motivo_escalamiento_otro ? (
            <>
              {s.motivo_escalamiento}: <span className="tt-escalamiento-otro">{s.motivo_escalamiento_otro}</span>
            </>
          ) : (
            s.motivo_escalamiento
          )}
        </div>
      )}
      <div className="tt-contactos">
        <Phone label="Contacto 1" phone={s.numero_contacto_1} />
        {s.numero_contacto_2 && <Phone label="Contacto 2" phone={s.numero_contacto_2} />}
      </div>
      <dl className="tt-datos">
        <Field label={s.tipo_documento}>{s.numero_documento}</Field>
        <Field label="Número del QR">{s.numero_qr}</Field>
        <Field label="Operación">{s.operacion}</Field>
        <Field label="Producto">{s.producto}</Field>
        <Field label="Regional">{s.regional}</Field>
        <Field label="Tienda">{s.tienda}</Field>
        <Field label="Asesor de gestión">{s.assigned_agent ?? 'Sin asignar'}</Field>
        <Field label="Entidad de gestión">{s.entidad_call ?? (s.assigned_agent ? '—' : 'Sin tomar')}</Field>
        <Field label="Resultado">{s.resultado ?? '—'}</Field>
        <Field label="Motivo de cancelación">{s.motivo ?? '—'}</Field>
        <Field label="Fecha de cierre">{formatDateTime(s.managed_at)}</Field>
      </dl>
      {s.observaciones_gestion && (
        <div className="tt-observacion">
          <div className="tt-field-label">Última observación</div>
          {s.observaciones_gestion}
        </div>
      )}
    </div>
  );
}

/** Historial de auditoría de la gestión. */
export function Historial({ items }: { items: HistoryEntry[] }) {
  if (items.length === 0) return null;
  return (
    <div className="tt-historial">
      <Header as="h4">
        <Icon name="history" />
        <Header.Content>Historial</Header.Content>
      </Header>
      <Feed size="small">
        {items.map((h) => (
          <Feed.Event key={h.id}>
            <Feed.Content>
              <Feed.Summary>
                {ACCION_LABEL[h.accion] ?? h.accion}
                {h.estado_anterior && h.estado_anterior !== h.estado_nuevo
                  ? ` (${ESTADO_LABEL[h.estado_anterior]} a ${ESTADO_LABEL[h.estado_nuevo]})`
                  : ''}
                <Feed.Date>
                  {h.agent ?? 'Sistema'} · {formatDateTime(h.created_at)}
                </Feed.Date>
              </Feed.Summary>
              {(h.resultado || h.motivo || h.observacion) && (
                <Feed.Extra text>
                  {h.resultado && <strong>{h.resultado}</strong>}
                  {h.motivo && <span> · Motivo: {h.motivo}</span>}
                  {h.observacion && <div className="tt-historial-obs">{h.observacion}</div>}
                </Feed.Extra>
              )}
            </Feed.Content>
          </Feed.Event>
        ))}
      </Feed>
    </div>
  );
}
