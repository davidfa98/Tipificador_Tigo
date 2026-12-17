import { useCallback, useEffect, useState, type FormEvent } from 'react';
import { useNavigate, useSearchParams } from 'react-router-dom';
import { Button, Form, Icon, Message, Modal, Segment, Table } from 'semantic-ui-react';
import { errorMessage, get, post } from '../api/client';
import type { Solicitud, SolicitudDetail } from '../api/types';
import { useUser } from '../auth/AuthContext';
import EstadoLabel from '../components/EstadoLabel';
import Semaforo from '../components/Semaforo';
import PageHeader from '../components/PageHeader';
import { Historial, SolicitudData } from '../components/SolicitudCard';
import { formatDateTime, seesAllCallEntities, usesEntidad } from '../lib/format';
import { useCatalogs } from '../lib/useCatalogs';

const CRITERIA = [
  { key: 'auto', value: 'auto', text: 'Todo' },
  { key: 'documento', value: 'documento', text: 'Documento' },
  { key: 'telefono', value: 'telefono', text: 'Teléfono' },
  { key: 'nombre', value: 'nombre', text: 'Nombre' },
  { key: 'id', value: 'id', text: 'ID de solicitud' },
];

export default function Busqueda() {
  const user = useUser();
  const navigate = useNavigate();
  const [params, setParams] = useSearchParams();
  const [q, setQ] = useState(params.get('q') ?? '');
  const [by, setBy] = useState(params.get('by') ?? 'auto');
  // Filtro por entidad de Call Center: solo para quien las ve todas.
  const canFilterEntity = seesAllCallEntities(user);
  const { catalogs } = useCatalogs();
  const [entidadCall, setEntidadCall] = useState(canFilterEntity ? (params.get('entidad_call') ?? '') : '');
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [results, setResults] = useState<Solicitud[] | null>(null);
  const [truncated, setTruncated] = useState(false);

  const [detail, setDetail] = useState<SolicitudDetail | null>(null);
  const [detailLoading, setDetailLoading] = useState(false);
  const [actionError, setActionError] = useState<string | null>(null);
  const [actionBusy, setActionBusy] = useState(false);
  const [reopenObs, setReopenObs] = useState('');
  const [reopening, setReopening] = useState(false);

  // Solo quien tiene el módulo Gestión puede gestionar desde aquí. Para los
  // demás la búsqueda es de solo lectura (y el backend rechaza cualquier intento).
  const canManage = user.modules.includes('GESTION');

  const search = useCallback(async (text: string, criterion: string, entidad: string) => {
    const term = text.trim();
    if (!term) return;
    setLoading(true);
    setError(null);
    try {
      const res = await get<{ items: Solicitud[]; truncated: boolean }>(
        `/api/search?q=${encodeURIComponent(term)}&by=${encodeURIComponent(criterion)}` +
          (entidad ? `&entidad_call=${encodeURIComponent(entidad)}` : ''),
      );
      setResults(res.items);
      setTruncated(res.truncated);
    } catch (e) {
      setResults(null);
      setError(errorMessage(e));
    } finally {
      setLoading(false);
    }
  }, []);

  // Permite llegar con la búsqueda ya hecha (por ejemplo, desde un aviso de duplicado).
  useEffect(() => {
    const initial = params.get('q');
    if (initial) void search(initial, params.get('by') ?? 'auto', entidadCall);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (!q.trim()) return;
    setParams({ q: q.trim(), by, ...(entidadCall ? { entidad_call: entidadCall } : {}) }, { replace: true });
    void search(q, by, entidadCall);
  };

  const openDetail = async (id: number) => {
    setDetailLoading(true);
    setActionError(null);
    setReopening(false);
    setReopenObs('');
    try {
      setDetail(await get<SolicitudDetail>(`/api/search/solicitudes/${id}`));
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setDetailLoading(false);
    }
  };

  const act = async (fn: () => Promise<SolicitudDetail>, goToGestion: boolean) => {
    if (actionBusy) return;
    setActionBusy(true);
    setActionError(null);
    try {
      const d = await fn();
      if (goToGestion) {
        navigate('/gestion');
        return;
      }
      setDetail(d);
      setReopening(false);
      setResults((prev) => prev?.map((s) => (s.id === d.solicitud.id ? d.solicitud : s)) ?? prev);
    } catch (e) {
      setActionError(errorMessage(e));
    } finally {
      setActionBusy(false);
    }
  };

  const s = detail?.solicitud;
  // El asesor solo encuentra y gestiona solicitudes de su entidad: el servidor
  // no le entrega las demás. Esto solo evita ofrecer un botón que va a responder
  // que no, si su entidad cambió después de abrir la pantalla.
  const allEntities = !usesEntidad(user.role) || (user.entidad_id == null && user.mixto_enabled);
  // Lo mismo con la entidad de Call Center: una gestión que tiene o cerró otra
  // entidad no es suya (las que nadie ha tomado son de todos).
  const myCallEntity =
    s != null && (canFilterEntity || s.entidad_call_id == null || s.entidad_call_id === user.entidad_call_id);
  const myEntity = s != null && myCallEntity && (allEntities || user.entidad_id === s.operacion_id);
  // Una gestión por retomar de otro asesor se puede asumir si él ya no la puede
  // terminar: está inactivo o ya no atiende la entidad de la solicitud.
  const agentGone =
    s != null &&
    (s.assigned_agent_active === false ||
      (s.assigned_agent_role != null &&
        usesEntidad(s.assigned_agent_role) &&
        s.assigned_agent_entidad_id !== s.operacion_id &&
        !(s.assigned_agent_entidad_id == null && user.mixto_enabled)));
  const canRetomar =
    s?.estado_gestion === 'RETOMAR' &&
    myEntity &&
    (s.assigned_agent_id === user.id || s.assigned_agent_id == null || agentGone);

  return (
    <div className="tt-page">
      <PageHeader
        icon="search"
        title="Búsqueda de clientes"
        subtitle="Busca por la cédula o el teléfono completos, por nombre o por ID de solicitud."
      />

      <Segment className="tt-card">
        <Form onSubmit={submit}>
          <Form.Group>
            <Form.Select
              id="tt-busqueda-criterio"
              width={3}
              aria-label="Criterio"
              options={CRITERIA}
              value={by}
              onChange={(_, d) => setBy(String(d.value))}
            />
            <Form.Input
              id="tt-busqueda-input"
              width={canFilterEntity ? 7 : 10}
              icon="search"
              iconPosition="left"
              placeholder="Ej.: 1032456789, 3001234567, María Pérez"
              autoFocus
              value={q}
              onChange={(_, d) => setQ(d.value)}
            />
            {canFilterEntity && (
              <Form.Select
                id="tt-busqueda-entidad-call"
                width={3}
                aria-label="Entidad de Call Center"
                placeholder="Todas las entidades"
                options={[
                  { key: 'todas', value: '', text: 'Todas las entidades' },
                  ...(catalogs?.ENTIDAD ?? []).map((e) => ({ key: e.id, value: String(e.id), text: e.label })),
                ]}
                value={entidadCall}
                onChange={(_, d) => setEntidadCall(String(d.value ?? ''))}
              />
            )}
            <Form.Button width={3} primary fluid type="submit" loading={loading} disabled={loading || !q.trim()}>
              Buscar
            </Form.Button>
          </Form.Group>
        </Form>
      </Segment>

      {error && <Message negative content={error} />}

      <p className="tt-datos-ocultos tt-datos-ocultos-page">
        <Icon name="shield alternate" />
        Por protección de datos, la cédula y los teléfonos se muestran ocultos: solo los últimos 3 dígitos. El estado y
        las observaciones de la gestión se ven completos.
      </p>

      {results && (
        <Segment className="tt-card" loading={detailLoading}>
          {results.length === 0 ? (
            <div className="tt-empty">
              <Icon name="search" size="big" />
              <p>No se encontraron solicitudes con ese dato.</p>
            </div>
          ) : (
            <>
              <Table selectable compact basic="very" unstackable className="tt-results tt-rtable">
                <Table.Header>
                  <Table.Row>
                    <Table.HeaderCell>ID</Table.HeaderCell>
                    <Table.HeaderCell>Cliente</Table.HeaderCell>
                    <Table.HeaderCell>Documento</Table.HeaderCell>
                    <Table.HeaderCell>Contacto</Table.HeaderCell>
                    <Table.HeaderCell>Producto</Table.HeaderCell>
                    <Table.HeaderCell>Tienda</Table.HeaderCell>
                    <Table.HeaderCell>Motivo de escalamiento</Table.HeaderCell>
                    <Table.HeaderCell>Estado</Table.HeaderCell>
                    <Table.HeaderCell>Registrada</Table.HeaderCell>
                    <Table.HeaderCell />
                  </Table.Row>
                </Table.Header>
                <Table.Body>
                  {results.map((r) => (
                    <Table.Row key={r.id} onClick={() => void openDetail(r.id)} className="tt-clickable">
                      <Table.Cell className="tt-rt-id"><span className="tt-id">#{r.id}</span></Table.Cell>
                      <Table.Cell className="tt-rt-title">{r.nombre_cliente}</Table.Cell>
                      <Table.Cell data-label="Documento">
                        {r.numero_documento}
                        <div className="tt-sub">{r.tipo_documento}</div>
                      </Table.Cell>
                      <Table.Cell data-label="Contacto">{r.numero_contacto_1}</Table.Cell>
                      <Table.Cell data-label="Producto">
                        {r.producto}
                        <div className="tt-sub">{r.operacion}</div>
                      </Table.Cell>
                      <Table.Cell data-label="Tienda">
                        {r.tienda}
                        <div className="tt-sub">{r.regional}</div>
                      </Table.Cell>
                      <Table.Cell data-label="Motivo de escalamiento" className="tt-rt-motivo">
                        {r.motivo_escalamiento ?? '—'}
                        {r.motivo_escalamiento_otro && <div className="tt-sub">{r.motivo_escalamiento_otro}</div>}
                      </Table.Cell>
                      <Table.Cell data-label="Estado" className="tt-rt-estado">
                        <EstadoLabel estado={r.estado_gestion} />
                        {r.resultado && <div className="tt-sub">{r.resultado}</div>}
                        {r.entidad_call && <div className="tt-sub">{r.entidad_call}</div>}
                      </Table.Cell>
                      <Table.Cell data-label="Registrada">
                        {formatDateTime(r.created_at)}
                        <div className="tt-sub-semaforo">
                          <Semaforo createdAt={r.created_at} estado={r.estado_gestion} />
                        </div>
                      </Table.Cell>
                      <Table.Cell collapsing className="tt-rt-actions">
                        <Button size="tiny" basic primary type="button" onClick={(e) => { e.stopPropagation(); void openDetail(r.id); }}>
                          Ver
                        </Button>
                      </Table.Cell>
                    </Table.Row>
                  ))}
                </Table.Body>
              </Table>
              {truncated && <p className="tt-hint">Se muestran las 50 más recientes. Afina la búsqueda para ver menos resultados.</p>}
            </>
          )}
        </Segment>
      )}

      <Modal open={!!detail} onClose={() => setDetail(null)} size="large" closeIcon>
        <Modal.Header>Detalle de la solicitud</Modal.Header>
        {s && detail && (
          <Modal.Content scrolling>
            <SolicitudData s={s} />
            {actionError && <Message negative content={actionError} />}
            {canManage ? (
              <div className="tt-detail-actions">
                {s.estado_gestion === 'PENDIENTE' && myEntity && (
                  <Button primary loading={actionBusy} disabled={actionBusy} onClick={() => act(() => post(`/api/queue/${s.id}/take`), true)}>
                    Tomar y gestionar
                  </Button>
                )}
                {canRetomar && (
                  <Button primary loading={actionBusy} disabled={actionBusy} onClick={() => act(() => post(`/api/gestion/${s.id}/retomar`), true)}>
                    <Icon name="redo" />
                    Retomar gestión
                  </Button>
                )}
                {s.estado_gestion === 'GESTIONADO' && myEntity && !reopening && (
                  <Button basic primary onClick={() => setReopening(true)}>
                    <Icon name="redo" />
                    Reabrir para una gestión adicional
                  </Button>
                )}
                {s.estado_gestion === 'GESTIONADO' && myEntity && reopening && (
                  <Form className="tt-reopen">
                    <Form.TextArea
              id="tt-busqueda-por-que-se-reabre"
                      required
                      label="¿Por qué se reabre?"
                      placeholder="Explica qué quedó pendiente o qué hay que corregir."
                      rows={2}
                      maxLength={2000}
                      value={reopenObs}
                      onChange={(_, d) => setReopenObs(String(d.value ?? ''))}
                    />
                    <Button
                      primary
                      type="button"
                      loading={actionBusy}
                      disabled={actionBusy || reopenObs.trim().length < 5}
                      onClick={() => act(() => post(`/api/gestion/${s.id}/reopen`, { observacion: reopenObs }), false)}
                    >
                      Reabrir y dejar por retomar a mi nombre
                    </Button>
                    <Button basic type="button" disabled={actionBusy} onClick={() => setReopening(false)}>
                      Cancelar
                    </Button>
                  </Form>
                )}
              </div>
            ) : (
              <Message info size="small" className="tt-readonly">
                <Icon name="eye" />
                Consulta de solo lectura. La gestión la realiza el Call Center.
              </Message>
            )}
            <Historial items={detail.historial} />
          </Modal.Content>
        )}
        <Modal.Actions>
          <Button onClick={() => setDetail(null)}>Cerrar</Button>
        </Modal.Actions>
      </Modal>
    </div>
  );
}
