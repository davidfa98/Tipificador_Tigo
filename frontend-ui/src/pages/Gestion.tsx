import { useCallback, useEffect, useMemo, useState } from 'react';
import { Button, Form, Header, Icon, Label, Message, Modal, Segment, Table } from 'semantic-ui-react';
import { ApiError, errorMessage, patch, post } from '../api/client';
import type { AgentSummary, MineResponse, QueueSnapshot, SolicitudDetail } from '../api/types';
import { useUser } from '../auth/AuthContext';
import { MoreRows, useRowLimit } from '../components/MoreRows';
import PageHeader from '../components/PageHeader';
import Semaforo from '../components/Semaforo';
import { Historial, SolicitudData } from '../components/SolicitudCard';
import { StatTile, StatTiles } from '../components/StatTile';
import { ago } from '../lib/format';
import { useCatalogs, useLatest, usePolling } from '../lib/useCatalogs';

const OBS_MAX = 2000;
const OBS_MIN = 5;

export default function Gestion() {
  const user = useUser();
  const { catalogs } = useCatalogs();
  const [queue, setQueue] = useState<QueueSnapshot | null>(null);
  const [mine, setMine] = useState<MineResponse | null>(null);
  const [agents, setAgents] = useState<AgentSummary[]>([]);
  const [now, setNow] = useState(Date.now());
  const [busy, setBusy] = useState<string | null>(null);
  const [notice, setNotice] = useState<{ kind: 'positive' | 'negative' | 'warning'; text: string } | null>(null);

  // Formulario de la gestión en curso.
  const [resultadoId, setResultadoId] = useState<number | null>(null);
  const [motivoId, setMotivoId] = useState<number | null>(null);
  const [observacion, setObservacion] = useState('');
  const [fieldErrors, setFieldErrors] = useState<Record<string, string>>({});

  // Devolver la gestión en curso para quedar libre y tomar otra.
  const [returnOpen, setReturnOpen] = useState(false);
  const [returnReason, setReturnReason] = useState('');
  const [returnError, setReturnError] = useState<string | null>(null);

  const actual = mine?.actual ?? null;
  const actualId = actual?.id ?? null;

  const applyAgents = useCallback((r: { agentes: AgentSummary[] }) => setAgents(r.agentes), []);
  const fetchQueue = useLatest<QueueSnapshot>('/api/queue', setQueue);
  const loadMine = useLatest<MineResponse>('/api/gestion/mine', setMine);
  const loadAgents = useLatest<{ agentes: AgentSummary[] }>('/api/gestion/agents-summary', applyAgents);
  const loadQueue = useCallback(
    (opts?: { poll?: boolean }) => {
      void fetchQueue(opts);
      setNow(Date.now());
    },
    [fetchQueue],
  );

  useEffect(() => {
    loadQueue();
    void loadMine();
    void loadAgents();
  }, [loadQueue, loadMine, loadAgents]);
  // El refresco automático no acumula peticiones si la red va lenta.
  const pollQueue = useCallback(() => loadQueue({ poll: true }), [loadQueue]);
  const pollMine = useCallback(() => void loadMine({ poll: true }), [loadMine]);
  const pollAgents = useCallback(() => void loadAgents({ poll: true }), [loadAgents]);
  usePolling(pollQueue, 10_000);
  usePolling(pollMine, 30_000);
  usePolling(pollAgents, 60_000);

  // Al cambiar de solicitud se reinicia el formulario con lo ya guardado.
  useEffect(() => {
    setResultadoId(null);
    setMotivoId(null);
    setObservacion(actual?.observaciones_gestion ?? '');
    setFieldErrors({});
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [actualId]);

  // Señal de actividad: evita que la solicitud se libere mientras se trabaja en ella.
  const heartbeat = useCallback(() => {
    if (actualId == null) return;
    post<void>(`/api/gestion/${actualId}/heartbeat`).catch((e) => {
      if (e instanceof ApiError && e.status === 409) {
        setNotice({ kind: 'warning', text: 'La solicitud se liberó por inactividad y volvió a la cola.' });
        void loadMine();
        loadQueue();
      }
    });
  }, [actualId, loadMine, loadQueue]);
  usePolling(heartbeat, 60_000, actualId != null);

  const refreshAll = () => {
    loadQueue();
    void loadMine();
    void loadAgents();
  };

  /** Ejecuta una acción de gestión y actualiza el tablero con la respuesta. */
  const run = async (key: string, action: () => Promise<SolicitudDetail>, success: (d: SolicitudDetail) => string) => {
    if (busy) return;
    setBusy(key);
    setNotice(null);
    setFieldErrors({});
    try {
      const d = await action();
      const enGestion = d.solicitud.estado_gestion === 'EN_GESTION';
      setMine((prev) =>
        prev
          ? { ...prev, actual: enGestion ? d.solicitud : null, historial: enGestion ? d.historial : [] }
          : prev,
      );
      setNotice({ kind: 'positive', text: success(d) });
    } catch (e) {
      if (e instanceof ApiError && Object.keys(e.fields).length > 0) setFieldErrors(e.fields);
      else setNotice({ kind: e instanceof ApiError && e.status === 404 ? 'warning' : 'negative', text: errorMessage(e) });
    } finally {
      setBusy(null);
      refreshAll();
    }
  };

  const takeNext = () =>
    run('next', () => post<SolicitudDetail>('/api/queue/take-next'), (d) => `Tomaste la solicitud #${d.solicitud.id}, la más antigua de la cola.`);
  const takeManual = (id: number) =>
    run(`take-${id}`, () => post<SolicitudDetail>(`/api/queue/${id}/take`), (d) => `Tomaste la solicitud #${d.solicitud.id}.`);
  const retomar = (id: number) =>
    run(`retomar-${id}`, () => post<SolicitudDetail>(`/api/gestion/${id}/retomar`), (d) => `Retomaste la solicitud #${d.solicitud.id}.`);
  const saveProgress = () =>
    run('save', () => patch<SolicitudDetail>(`/api/gestion/${actualId}`, { observacion }), () => 'Avance guardado.');
  const close = () =>
    run(
      'close',
      () => post<SolicitudDetail>(`/api/gestion/${actualId}/close`, { resultado_id: resultadoId, motivo_id: motivoId, observacion }),
      (d) =>
        d.solicitud.estado_gestion === 'RETOMAR'
          ? `Solicitud #${d.solicitud.id} registrada. Quedó por retomar a tu nombre.`
          : `Solicitud #${d.solicitud.id} cerrada como gestionada.`,
    );

  // Una solicitud tomada de la cola vuelve a la cola; una retomada vuelve a
  // "por retomar" del mismo asesor. Es lo mismo que hace la liberación automática.
  const esRetomada = useMemo(() => {
    const tomas = (mine?.historial ?? []).filter((h) => h.estado_nuevo === 'EN_GESTION' && h.estado_anterior !== 'EN_GESTION');
    const ultima = tomas.reduce<(typeof tomas)[number] | null>((a, b) => (!a || b.created_at > a.created_at ? b : a), null);
    return ultima?.estado_anterior === 'RETOMAR';
  }, [mine?.historial]);
  const returnLen = [...returnReason.trim()].length;
  const returnOk = returnLen >= OBS_MIN && returnLen <= OBS_MAX;

  const openReturn = () => {
    setReturnReason('');
    setReturnError(null);
    setReturnOpen(true);
  };

  const devolver = async () => {
    if (busy || actualId == null || !returnOk) return;
    setBusy('return');
    setReturnError(null);
    try {
      const r = await post<{ id: number; estado_gestion: string }>(`/api/gestion/${actualId}/devolver`, { observacion: returnReason });
      setReturnOpen(false);
      setMine((prev) => (prev ? { ...prev, actual: null, historial: [] } : prev));
      setNotice({
        kind: 'positive',
        text:
          r.estado_gestion === 'RETOMAR'
            ? `La solicitud #${r.id} volvió a tus solicitudes por retomar. Ya puedes tomar otra.`
            : `Devolviste la solicitud #${r.id} a la cola, en su lugar original. Ya puedes tomar otra.`,
      });
    } catch (e) {
      if (e instanceof ApiError && e.fields.observacion) setReturnError(e.fields.observacion);
      else if (e instanceof ApiError && e.status === 409) {
        setReturnOpen(false);
        setNotice({ kind: 'warning', text: errorMessage(e) });
      } else setReturnError(errorMessage(e));
    } finally {
      setBusy(null);
      refreshAll();
    }
  };

  const resultados = catalogs?.RESULTADO_GESTION ?? [];
  const resultado = resultados.find((r) => r.id === resultadoId) ?? null;
  const obsLen = [...observacion.trim()].length;
  const obsOk = obsLen >= OBS_MIN && obsLen <= OBS_MAX;
  const myRow = useMemo(() => agents.find((a) => a.agent_id === user.id), [agents, user.id]);
  const filasAgentes = useRowLimit(agents);
  const hasActive = actual != null;
  // La entidad del asesor llega con la cola: si quien administra los accesos
  // la cambia, la pantalla lo refleja en la siguiente actualización, sin volver
  // a ingresar.
  const entidad = queue?.entidad ?? mine?.entidad ?? null;
  // Sin entidad asignada (y con Mixto desactivado) no le llega ninguna solicitud.
  const sinEntidad = queue?.aviso ?? mine?.aviso ?? null;
  const todas = queue ? queue.entidad_id == null : true;
  const colaDe = entidad && !todas ? ` de ${entidad}` : '';

  return (
    <div className="tt-page">
      <PageHeader
        icon="headphones"
        title="Gestión de cancelaciones"
        subtitle="La cola se atiende de la solicitud más antigua a la más reciente."
      >
        {entidad && (
          <span
            className="tt-entidad-chip"
            title="Las solicitudes que te llegan dependen de tu operación. La cola se comparte con las demás entidades que la atienden. Las asigna el equipo de accesos."
          >
            <Icon name="building outline" />
            {sinEntidad
              ? 'Sin alcance asignado'
              : `${user.entidad_call ? `${user.entidad_call} · ` : ''}${
                  todas
                    ? `${user.role === 'ASESOR_CALL' ? 'Mixto: atiendes' : 'Atiendes'} todas las operaciones`
                    : `Operación ${entidad}: solo te llegan solicitudes de ${entidad}`
                }`}
          </span>
        )}
      </PageHeader>

      {sinEntidad && <Message warning content={sinEntidad} />}

      <StatTiles>
        <StatTile tone="amber" icon="clock outline" label={`Pendientes en cola${colaDe}`} value={queue?.total_pendientes ?? '—'} />
        <StatTile tone="green" icon="check" label="Cerradas por mí hoy" value={mine?.resumen_hoy.cerradas ?? '—'} />
        <StatTile tone="cyan" icon="phone" label="Seguimientos hoy" value={mine?.resumen_hoy.seguimientos ?? '—'} />
        <StatTile tone="amber" icon="redo" label="Por retomar" value={mine?.resumen_hoy.por_retomar ?? '—'} />
      </StatTiles>

      {notice && (
        <Message
          positive={notice.kind === 'positive'}
          negative={notice.kind === 'negative'}
          warning={notice.kind === 'warning'}
          onDismiss={() => setNotice(null)}
          content={notice.text}
        />
      )}

      <div className="tt-cols">
        <div className="tt-col">
          <Segment className="tt-card" loading={!mine}>
            <Header as="h3" className="tt-card-title">
              <Icon name="headphones" />
              <Header.Content>Gestión en curso</Header.Content>
            </Header>
            {actual ? (
              <>
                <SolicitudData s={actual} />
                <Form className="tt-gestion-form" onSubmit={(e) => e.preventDefault()}>
                  <Form.Group widths="equal">
                    <Form.Select
              id="tt-gestion-resultado-de-la-gestion"
                      required
                      label="Resultado de la gestión"
                      placeholder="Selecciona"
                      options={resultados.map((r) => ({ key: r.id, value: r.id, text: r.label }))}
                      value={resultadoId ?? ''}
                      onChange={(_, d) => setResultadoId(Number(d.value))}
                      error={fieldErrors.resultado_id || undefined}
                    />
                    <Form.Select
              id="tt-gestion-motivo-de-cancelacion-opcional"
                      clearable
                      label="Motivo de cancelación (opcional)"
                      placeholder="Selecciona"
                      options={(catalogs?.MOTIVO_CANCELACION ?? []).map((m) => ({ key: m.id, value: m.id, text: m.label }))}
                      value={motivoId ?? ''}
                      onChange={(_, d) => setMotivoId(d.value ? Number(d.value) : null)}
                      error={fieldErrors.motivo_id || undefined}
                    />
                  </Form.Group>
                  {resultado && (
                    <p className="tt-hint">
                      <Icon name={resultado.estado_resultante === 'RETOMAR' ? 'redo' : 'check'} />
                      {resultado.estado_resultante === 'RETOMAR'
                        ? 'Con este resultado la solicitud queda por retomar a tu nombre.'
                        : 'Con este resultado la solicitud queda cerrada como gestionada.'}
                    </p>
                  )}
                  <Form.TextArea
              id="tt-gestion-observaciones-de-la-gestion"
                    required
                    label="Observaciones de la gestión"
                    placeholder="Describe con claridad qué se habló con el cliente y qué se acordó."
                    rows={4}
                    maxLength={OBS_MAX}
                    value={observacion}
                    onChange={(_, d) => setObservacion(String(d.value ?? ''))}
                    error={fieldErrors.observacion || undefined}
                  />
                  <div className="tt-counter">
                    {obsLen}/{OBS_MAX}
                  </div>
                  <div className="tt-form-actions">
                    <Button primary size="large" type="button" loading={busy === 'close'} disabled={!!busy || !resultadoId || !obsOk} onClick={close}>
                      <Icon name="check" />
                      Registrar resultado
                    </Button>
                    <Button basic size="large" type="button" loading={busy === 'save'} disabled={!!busy || !obsOk} onClick={saveProgress}>
                      Guardar avance
                    </Button>
                    <Button basic size="large" type="button" className="tt-return-button" disabled={!!busy} onClick={openReturn}>
                      <Icon name="undo" />
                      {esRetomada ? 'Dejar por retomar' : 'Devolver a la cola'}
                    </Button>
                  </div>
                  <p className="tt-hint">
                    {esRetomada
                      ? 'Si no puedes atenderla ahora, déjala por retomar y toma otra.'
                      : 'Si no puedes atenderla ahora, devuélvela a la cola para que otro asesor la tome y tú puedas tomar otra.'}{' '}
                    Si pasan {mine?.abandono_minutos ?? 30} minutos sin actividad, se libera sola.
                  </p>
                </Form>
                <Historial items={mine?.historial ?? []} />
              </>
            ) : (
              <div className="tt-empty">
                <Icon name="inbox" size="huge" />
                <p>No tienes una gestión en curso.</p>
                <Button primary size="large" loading={busy === 'next'} disabled={!!busy || !queue || queue.total_pendientes === 0} onClick={takeNext}>
                  <Icon name="play" />
                  Tomar la siguiente (automática)
                </Button>
                {queue && queue.total_pendientes === 0 && <p className="tt-hint">La cola{colaDe} está vacía.</p>}
              </div>
            )}
          </Segment>

          <Segment className="tt-card">
            <Header as="h3" className="tt-card-title">
              <Icon name="redo" />
              <Header.Content>
                Mis solicitudes por retomar
                {mine && mine.por_retomar.length > 0 && <Label className="tt-count-amber" circular>{mine.por_retomar.length}</Label>}
              </Header.Content>
            </Header>
            {mine && mine.por_retomar.length === 0 ? (
              <p className="tt-hint">No tienes solicitudes por retomar.</p>
            ) : (
              <ul className="tt-list">
                {(mine?.por_retomar ?? []).map((s) => (
                  <li className="tt-list-item" key={s.id}>
                    <div className="tt-list-body">
                      <div className="tt-list-title">
                        <span className="tt-id">#{s.id}</span> {s.nombre_cliente}
                      </div>
                      <div className="tt-sub">
                        {s.producto} · {s.operacion} · registrada {ago(s.created_at, now)}
                      </div>
                      {s.motivo_escalamiento && (
                        <div className="tt-sub tt-list-motivo">
                          {s.motivo_escalamiento_otro ? `${s.motivo_escalamiento}: ${s.motivo_escalamiento_otro}` : s.motivo_escalamiento}
                        </div>
                      )}
                      <div className="tt-list-note">
                        <Icon name="redo" />
                        {s.resultado ?? 'Reabierta'}
                      </div>
                    </div>
                    <Button size="small" primary basic loading={busy === `retomar-${s.id}`} disabled={!!busy || hasActive} onClick={() => retomar(s.id)}>
                      Retomar
                    </Button>
                  </li>
                ))}
              </ul>
            )}
          </Segment>
        </div>

        <div className="tt-col">
          <Segment className="tt-card" loading={!queue}>
            <Header as="h3" className="tt-card-title">
              <Icon name="list ol" />
              <Header.Content>
                Cola de pendientes{colaDe}
                <Header.Subheader>
                  De la más antigua a la más reciente. Los datos del cliente se ven completos al tomar la solicitud.
                </Header.Subheader>
              </Header.Content>
            </Header>
            <Button fluid primary loading={busy === 'next'} disabled={!!busy || hasActive || !queue || queue.total_pendientes === 0} onClick={takeNext}>
              <Icon name="play" />
              Toma automática
            </Button>
            {hasActive && <p className="tt-hint tt-hint-top">Registra el resultado de tu gestión en curso, o devuélvela, para tomar otra.</p>}
            {queue && queue.items.length === 0 ? (
              <p className="tt-hint tt-hint-top">No hay solicitudes pendientes{colaDe}.</p>
            ) : (
              <ol className="tt-list tt-queue">
                {(queue?.items ?? []).map((s, i) => (
                  <li className="tt-list-item" key={s.id}>
                    <span className="tt-queue-pos" aria-hidden="true">{i + 1}</span>
                    <div className="tt-list-body">
                      <div className="tt-list-title">
                        <span className="tt-id">#{s.id}</span> {s.nombre_cliente}
                      </div>
                      <div className="tt-sub">
                        {s.producto} · {s.operacion} · {s.tienda}
                      </div>
                      {s.motivo_escalamiento && (
                        <div className="tt-sub tt-list-motivo">
                          {s.motivo_escalamiento_otro ? `${s.motivo_escalamiento}: ${s.motivo_escalamiento_otro}` : s.motivo_escalamiento}
                        </div>
                      )}
                      <div className="tt-sub-semaforo">
                        <Semaforo createdAt={s.created_at} now={now} />
                      </div>
                    </div>
                    <Button size="small" basic primary loading={busy === `take-${s.id}`} disabled={!!busy || hasActive} onClick={() => takeManual(s.id)}>
                      Tomar
                    </Button>
                  </li>
                ))}
              </ol>
            )}
            {queue && queue.total_pendientes > queue.items.length && (
              <p className="tt-hint">Se muestran las {queue.items.length} más antiguas de {queue.total_pendientes}.</p>
            )}
          </Segment>

          <Segment className="tt-card">
            <Header as="h3" className="tt-card-title">
              <Icon name="users" />
              <Header.Content>
                Resumen por agente
                <Header.Subheader>Gestiones de hoy</Header.Subheader>
              </Header.Content>
            </Header>
            <Table compact="very" basic="very" unstackable className="tt-table-tight">
              <Table.Header>
                <Table.Row>
                  <Table.HeaderCell>Agente</Table.HeaderCell>
                  <Table.HeaderCell textAlign="right">Cerradas</Table.HeaderCell>
                  <Table.HeaderCell textAlign="right">Seguim.</Table.HeaderCell>
                  <Table.HeaderCell textAlign="right">Retomar</Table.HeaderCell>
                </Table.Row>
              </Table.Header>
              <Table.Body>
                {filasAgentes.visible.map((a) => (
                  <Table.Row key={a.agent_id} active={a.agent_id === myRow?.agent_id}>
                    <Table.Cell>
                      {a.full_name}
                      {a.en_gestion > 0 && <Label size="mini" className="tt-estado tt-estado-en_gestion tt-inline-label">En gestión</Label>}
                      <div className="tt-sub">{a.entidad}</div>
                    </Table.Cell>
                    <Table.Cell textAlign="right">{a.cerradas_hoy}</Table.Cell>
                    <Table.Cell textAlign="right">{a.seguimientos_hoy}</Table.Cell>
                    <Table.Cell textAlign="right">{a.por_retomar}</Table.Cell>
                  </Table.Row>
                ))}
                <MoreRows hidden={filasAgentes.hidden} colSpan={4} onMore={filasAgentes.showMore} />
              </Table.Body>
            </Table>
          </Segment>
        </div>
      </div>

      <Modal open={returnOpen} onClose={() => busy !== 'return' && setReturnOpen(false)} size="tiny" closeIcon>
        <Modal.Header>{esRetomada ? 'Dejar por retomar' : 'Devolver a la cola'}</Modal.Header>
        <Modal.Content>
          <p>
            {esRetomada
              ? `La solicitud #${actualId ?? ''} vuelve a tus solicitudes por retomar y quedas libre para tomar otra.`
              : `La solicitud #${actualId ?? ''} vuelve a la cola en su lugar original, disponible para cualquier asesor, y quedas libre para tomar otra.`}
          </p>
          <Form id="tt-return-form" error={!!returnError} onSubmit={(e) => { e.preventDefault(); void devolver(); }}>
            <Form.TextArea
              id="tt-gestion-motivo-devolucion"
              required
              label="¿Por qué la devuelves?"
              placeholder="Queda en el historial de la solicitud."
              rows={3}
              maxLength={OBS_MAX}
              value={returnReason}
              onChange={(_, d) => setReturnReason(String(d.value ?? ''))}
            />
            <Message error size="small" content={returnError} />
          </Form>
        </Modal.Content>
        <Modal.Actions>
          <Button basic onClick={() => setReturnOpen(false)} disabled={busy === 'return'}>
            Cancelar
          </Button>
          <Button primary type="submit" form="tt-return-form" loading={busy === 'return'} disabled={!!busy || !returnOk}>
            <Icon name="undo" />
            {esRetomada ? 'Dejar por retomar' : 'Devolver a la cola'}
          </Button>
        </Modal.Actions>
      </Modal>
    </div>
  );
}
