import { useCallback, useEffect, useMemo, useState } from 'react';
import { Button, Form, Grid, Header, Icon, Label, Message, Segment, Statistic, Table } from 'semantic-ui-react';
import { ApiError, errorMessage, get, patch, post } from '../api/client';
import type { AgentSummary, MineResponse, QueueSnapshot, SolicitudDetail } from '../api/types';
import { useUser } from '../auth/AuthContext';
import { Historial, SolicitudData } from '../components/SolicitudCard';
import { ago } from '../lib/format';
import { useCatalogs, usePolling } from '../lib/useCatalogs';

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

  const actual = mine?.actual ?? null;
  const actualId = actual?.id ?? null;

  const loadQueue = useCallback(() => {
    get<QueueSnapshot>('/api/queue').then(setQueue).catch(() => undefined);
    setNow(Date.now());
  }, []);
  const loadMine = useCallback(() => {
    get<MineResponse>('/api/gestion/mine').then(setMine).catch(() => undefined);
  }, []);
  const loadAgents = useCallback(() => {
    get<{ agentes: AgentSummary[] }>('/api/gestion/agents-summary')
      .then((r) => setAgents(r.agentes))
      .catch(() => undefined);
  }, []);

  useEffect(() => {
    loadQueue();
    loadMine();
    loadAgents();
  }, [loadQueue, loadMine, loadAgents]);
  usePolling(loadQueue, 10_000);
  usePolling(loadMine, 30_000);
  usePolling(loadAgents, 60_000);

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
        loadMine();
        loadQueue();
      }
    });
  }, [actualId, loadMine, loadQueue]);
  usePolling(heartbeat, 60_000, actualId != null);

  const refreshAll = () => {
    loadQueue();
    loadMine();
    loadAgents();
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

  const resultados = catalogs?.RESULTADO_GESTION ?? [];
  const resultado = resultados.find((r) => r.id === resultadoId) ?? null;
  const obsLen = [...observacion.trim()].length;
  const obsOk = obsLen >= OBS_MIN && obsLen <= OBS_MAX;
  const myRow = useMemo(() => agents.find((a) => a.agent_id === user.id), [agents, user.id]);
  const hasActive = actual != null;

  return (
    <div className="tt-page">
      <Header as="h2" className="tt-page-title">
        Gestión de cancelaciones
        <Header.Subheader>La cola se atiende de la solicitud más antigua a la más reciente.</Header.Subheader>
      </Header>

      <Segment className="tt-stats">
        <Statistic.Group widths={4} size="small">
          <Statistic className="tt-stat-pending">
            <Statistic.Value>{queue?.total_pendientes ?? '—'}</Statistic.Value>
            <Statistic.Label>Pendientes en cola</Statistic.Label>
          </Statistic>
          <Statistic className="tt-stat-done">
            <Statistic.Value>{mine?.resumen_hoy.cerradas ?? '—'}</Statistic.Value>
            <Statistic.Label>Cerradas por mí hoy</Statistic.Label>
          </Statistic>
          <Statistic>
            <Statistic.Value>{mine?.resumen_hoy.seguimientos ?? '—'}</Statistic.Value>
            <Statistic.Label>Seguimientos hoy</Statistic.Label>
          </Statistic>
          <Statistic className="tt-stat-pending">
            <Statistic.Value>{mine?.resumen_hoy.por_retomar ?? '—'}</Statistic.Value>
            <Statistic.Label>Por retomar</Statistic.Label>
          </Statistic>
        </Statistic.Group>
      </Segment>

      {notice && (
        <Message
          positive={notice.kind === 'positive'}
          negative={notice.kind === 'negative'}
          warning={notice.kind === 'warning'}
          onDismiss={() => setNotice(null)}
          content={notice.text}
        />
      )}

      <Grid stackable>
        <Grid.Column width={10}>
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
                    <Button primary type="button" loading={busy === 'close'} disabled={!!busy || !resultadoId || !obsOk} onClick={close}>
                      <Icon name="check" />
                      Registrar resultado
                    </Button>
                    <Button basic type="button" loading={busy === 'save'} disabled={!!busy || !obsOk} onClick={saveProgress}>
                      Guardar avance
                    </Button>
                  </div>
                  <p className="tt-hint">
                    Si pasan {mine?.abandono_minutos ?? 30} minutos sin actividad, la solicitud se libera y vuelve a su lugar en la cola.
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
                {queue && queue.total_pendientes === 0 && <p className="tt-hint">La cola está vacía.</p>}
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
              <Table compact="very" basic="very" unstackable>
                <Table.Header>
                  <Table.Row>
                    <Table.HeaderCell>ID</Table.HeaderCell>
                    <Table.HeaderCell>Cliente</Table.HeaderCell>
                    <Table.HeaderCell>Último resultado</Table.HeaderCell>
                    <Table.HeaderCell>Registrada</Table.HeaderCell>
                    <Table.HeaderCell />
                  </Table.Row>
                </Table.Header>
                <Table.Body>
                  {(mine?.por_retomar ?? []).map((s) => (
                    <Table.Row key={s.id}>
                      <Table.Cell>#{s.id}</Table.Cell>
                      <Table.Cell>
                        {s.nombre_cliente}
                        <div className="tt-sub">{s.producto} · {s.operacion}</div>
                      </Table.Cell>
                      <Table.Cell>{s.resultado ?? 'Reabierta'}</Table.Cell>
                      <Table.Cell>{ago(s.created_at, now)}</Table.Cell>
                      <Table.Cell textAlign="right">
                        <Button size="tiny" primary basic loading={busy === `retomar-${s.id}`} disabled={!!busy || hasActive} onClick={() => retomar(s.id)}>
                          Retomar
                        </Button>
                      </Table.Cell>
                    </Table.Row>
                  ))}
                </Table.Body>
              </Table>
            )}
          </Segment>
        </Grid.Column>

        <Grid.Column width={6}>
          <Segment className="tt-card" loading={!queue}>
            <Header as="h3" className="tt-card-title">
              <Icon name="list ol" />
              <Header.Content>
                Cola de pendientes
                <Header.Subheader>De la más antigua a la más reciente</Header.Subheader>
              </Header.Content>
            </Header>
            <Button fluid primary loading={busy === 'next'} disabled={!!busy || hasActive || !queue || queue.total_pendientes === 0} onClick={takeNext}>
              <Icon name="play" />
              Toma automática
            </Button>
            {hasActive && <p className="tt-hint tt-hint-top">Registra el resultado de tu gestión en curso para tomar otra.</p>}
            {queue && queue.items.length === 0 ? (
              <p className="tt-hint tt-hint-top">No hay solicitudes pendientes.</p>
            ) : (
              <Table compact="very" basic="very" unstackable className="tt-queue">
                <Table.Body>
                  {(queue?.items ?? []).map((s, i) => (
                    <Table.Row key={s.id}>
                      <Table.Cell collapsing className="tt-queue-pos">{i + 1}</Table.Cell>
                      <Table.Cell>
                        <strong>#{s.id}</strong> {s.nombre_cliente}
                        <div className="tt-sub">
                          {s.producto} · {s.operacion} · {s.tienda} · {ago(s.created_at, now)}
                        </div>
                      </Table.Cell>
                      <Table.Cell collapsing textAlign="right">
                        <Button size="tiny" basic primary loading={busy === `take-${s.id}`} disabled={!!busy || hasActive} onClick={() => takeManual(s.id)}>
                          Tomar
                        </Button>
                      </Table.Cell>
                    </Table.Row>
                  ))}
                </Table.Body>
              </Table>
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
            <Table compact="very" basic="very" unstackable>
              <Table.Header>
                <Table.Row>
                  <Table.HeaderCell>Agente</Table.HeaderCell>
                  <Table.HeaderCell textAlign="right">Cerradas</Table.HeaderCell>
                  <Table.HeaderCell textAlign="right">Seguim.</Table.HeaderCell>
                  <Table.HeaderCell textAlign="right">Por retomar</Table.HeaderCell>
                </Table.Row>
              </Table.Header>
              <Table.Body>
                {agents.map((a) => (
                  <Table.Row key={a.agent_id} active={a.agent_id === myRow?.agent_id}>
                    <Table.Cell>
                      {a.full_name}
                      {a.en_gestion > 0 && <Label size="mini" className="tt-estado tt-estado-en_gestion tt-inline-label">En gestión</Label>}
                    </Table.Cell>
                    <Table.Cell textAlign="right">{a.cerradas_hoy}</Table.Cell>
                    <Table.Cell textAlign="right">{a.seguimientos_hoy}</Table.Cell>
                    <Table.Cell textAlign="right">{a.por_retomar}</Table.Cell>
                  </Table.Row>
                ))}
              </Table.Body>
            </Table>
          </Segment>
        </Grid.Column>
      </Grid>
    </div>
  );
}
