import { Feed, Grid, Header, Icon, Segment } from 'semantic-ui-react';
import type { HistoryEntry, Solicitud } from '../api/types';
import { ACCION_LABEL, ESTADO_LABEL, ago, formatDateTime } from '../lib/format';
import EstadoLabel from './EstadoLabel';

function Field({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="tt-field">
      <div className="tt-field-label">{label}</div>
      <div className="tt-field-value">{children}</div>
    </div>
  );
}

/** Datos clave del cliente y estado actual de la gestión (solo lectura). */
export function SolicitudData({ s }: { s: Solicitud }) {
  return (
    <div>
      <div className="tt-solicitud-head">
        <Header as="h3" className="tt-solicitud-title">
          {s.nombre_cliente}
          <Header.Subheader>
            Solicitud #{s.id} · registrada {ago(s.created_at)} ({formatDateTime(s.created_at)}) por {s.created_by}
          </Header.Subheader>
        </Header>
        <EstadoLabel estado={s.estado_gestion} size="medium" />
      </div>
      <Grid columns={4} stackable doubling className="tt-data-grid">
        <Grid.Column>
          <Field label={s.tipo_documento}>{s.numero_documento}</Field>
        </Grid.Column>
        <Grid.Column>
          <Field label="Contacto 1">
            <a href={`tel:${s.numero_contacto_1}`}>{s.numero_contacto_1}</a>
          </Field>
        </Grid.Column>
        <Grid.Column>
          <Field label="Contacto 2">
            {s.numero_contacto_2 ? <a href={`tel:${s.numero_contacto_2}`}>{s.numero_contacto_2}</a> : '—'}
          </Field>
        </Grid.Column>
        <Grid.Column>
          <Field label="Número del QR">{s.numero_qr}</Field>
        </Grid.Column>
        <Grid.Column>
          <Field label="Operación">{s.operacion}</Field>
        </Grid.Column>
        <Grid.Column>
          <Field label="Producto">{s.producto}</Field>
        </Grid.Column>
        <Grid.Column>
          <Field label="Regional">{s.regional}</Field>
        </Grid.Column>
        <Grid.Column>
          <Field label="Tienda">{s.tienda}</Field>
        </Grid.Column>
        <Grid.Column>
          <Field label="Asesor de gestión">{s.assigned_agent ?? 'Sin asignar'}</Field>
        </Grid.Column>
        <Grid.Column>
          <Field label="Resultado">{s.resultado ?? '—'}</Field>
        </Grid.Column>
        <Grid.Column>
          <Field label="Motivo">{s.motivo ?? '—'}</Field>
        </Grid.Column>
        <Grid.Column>
          <Field label="Fecha de cierre">{formatDateTime(s.managed_at)}</Field>
        </Grid.Column>
      </Grid>
      {s.observaciones_gestion && (
        <Segment className="tt-observacion">
          <div className="tt-field-label">Última observación</div>
          {s.observaciones_gestion}
        </Segment>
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
