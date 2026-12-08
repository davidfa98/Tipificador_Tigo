import { useCallback, useEffect, useState } from 'react';
import { Button, Grid, Header, Icon, Message, Segment, Statistic, Table } from 'semantic-ui-react';
import { errorMessage, get } from '../api/client';
import type { Dashboard } from '../api/types';
import { useUser } from '../auth/AuthContext';
import { ago, formatDateTime, formatDuration } from '../lib/format';
import { usePolling } from '../lib/useCatalogs';

const RANGES = [
  { value: 'today', label: 'Hoy' },
  { value: '7d', label: '7 días' },
  { value: '30d', label: '30 días' },
];

export default function Informes() {
  const user = useUser();
  const [range, setRange] = useState('today');
  const [data, setData] = useState<Dashboard | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  const load = useCallback(() => {
    get<Dashboard>(`/api/reports/dashboard?range=${range}`)
      .then((d) => {
        setData(d);
        setError(null);
      })
      .catch((e) => setError(errorMessage(e)))
      .finally(() => setLoading(false));
  }, [range]);

  useEffect(() => {
    setLoading(true);
    load();
  }, [load]);
  usePolling(load, 60_000);

  const g = data?.general;
  const rangeLabel = RANGES.find((r) => r.value === range)?.label.toLowerCase() ?? '';
  const totalResultados = data?.por_resultado.reduce((acc, r) => acc + r.cantidad, 0) ?? 0;
  // El Supervisor Tienda ve primero la información de tiendas; los demás, la del Call Center.
  const storeFirst = user.role === 'SUPERVISOR_TIENDA';

  const agentes = (
    <Segment className="tt-card" key="agentes">
      <Header as="h3" className="tt-card-title">
        <Icon name="headphones" />
        <Header.Content>
          Gestiones por agente
          <Header.Subheader>Asesores Call Center · {rangeLabel}</Header.Subheader>
        </Header.Content>
      </Header>
      <Table compact basic="very" unstackable>
        <Table.Header>
          <Table.Row>
            <Table.HeaderCell>Agente</Table.HeaderCell>
            <Table.HeaderCell textAlign="right">Tomadas</Table.HeaderCell>
            <Table.HeaderCell textAlign="right">Cerradas</Table.HeaderCell>
            <Table.HeaderCell textAlign="right">Seguimientos</Table.HeaderCell>
            <Table.HeaderCell textAlign="right">En gestión</Table.HeaderCell>
            <Table.HeaderCell textAlign="right">Por retomar</Table.HeaderCell>
            <Table.HeaderCell textAlign="right">Tiempo promedio</Table.HeaderCell>
          </Table.Row>
        </Table.Header>
        <Table.Body>
          {data?.agentes.length === 0 && (
            <Table.Row>
              <Table.Cell colSpan={7} className="tt-hint">No hay asesores Call Center activos.</Table.Cell>
            </Table.Row>
          )}
          {data?.agentes.map((a) => (
            <Table.Row key={a.agent_id}>
              <Table.Cell>
                {a.full_name}
                {!a.is_active && <span className="tt-sub"> (inactivo)</span>}
              </Table.Cell>
              <Table.Cell textAlign="right">{a.tomadas}</Table.Cell>
              <Table.Cell textAlign="right"><strong>{a.cerradas}</strong></Table.Cell>
              <Table.Cell textAlign="right">{a.seguimientos}</Table.Cell>
              <Table.Cell textAlign="right">{a.en_gestion}</Table.Cell>
              <Table.Cell textAlign="right">{a.por_retomar}</Table.Cell>
              <Table.Cell textAlign="right">{formatDuration(a.promedio_gestion_segundos)}</Table.Cell>
            </Table.Row>
          ))}
        </Table.Body>
      </Table>
    </Segment>
  );

  const tiendas = (
    <Segment className="tt-card" key="tiendas">
      <Header as="h3" className="tt-card-title">
        <Icon name="building outline" />
        <Header.Content>
          Solicitudes por tienda
          <Header.Subheader>Registradas y gestionadas · {rangeLabel}</Header.Subheader>
        </Header.Content>
      </Header>
      <Table compact basic="very" unstackable>
        <Table.Header>
          <Table.Row>
            <Table.HeaderCell>Tienda</Table.HeaderCell>
            <Table.HeaderCell textAlign="right">Registradas</Table.HeaderCell>
            <Table.HeaderCell textAlign="right">Gestionadas</Table.HeaderCell>
            <Table.HeaderCell textAlign="right">En cola</Table.HeaderCell>
            <Table.HeaderCell textAlign="right">En gestión</Table.HeaderCell>
            <Table.HeaderCell textAlign="right">Por retomar</Table.HeaderCell>
          </Table.Row>
        </Table.Header>
        <Table.Body>
          {data?.tiendas.map((t) => (
            <Table.Row key={t.tienda_id}>
              <Table.Cell>
                {t.tienda}
                <span className="tt-sub"> {t.regional ? `· ${t.regional}` : ''}</span>
              </Table.Cell>
              <Table.Cell textAlign="right"><strong>{t.creadas}</strong></Table.Cell>
              <Table.Cell textAlign="right">{t.gestionadas}</Table.Cell>
              <Table.Cell textAlign="right">{t.pendientes}</Table.Cell>
              <Table.Cell textAlign="right">{t.en_gestion}</Table.Cell>
              <Table.Cell textAlign="right">{t.por_retomar}</Table.Cell>
            </Table.Row>
          ))}
        </Table.Body>
      </Table>
    </Segment>
  );

  const asesoresTienda = (
    <Segment className="tt-card" key="asesores-tienda">
      <Header as="h3" className="tt-card-title">
        <Icon name="edit outline" />
        <Header.Content>
          Registros por asesor de tienda
          <Header.Subheader>{rangeLabel}</Header.Subheader>
        </Header.Content>
      </Header>
      <Table compact basic="very" unstackable>
        <Table.Header>
          <Table.Row>
            <Table.HeaderCell>Asesor</Table.HeaderCell>
            <Table.HeaderCell>Tienda</Table.HeaderCell>
            <Table.HeaderCell textAlign="right">Registradas</Table.HeaderCell>
            <Table.HeaderCell textAlign="right">Ya gestionadas</Table.HeaderCell>
          </Table.Row>
        </Table.Header>
        <Table.Body>
          {data?.asesores_tienda.length === 0 && (
            <Table.Row>
              <Table.Cell colSpan={4} className="tt-hint">No hay asesores de tienda activos.</Table.Cell>
            </Table.Row>
          )}
          {data?.asesores_tienda.map((a) => (
            <Table.Row key={a.user_id}>
              <Table.Cell>{a.full_name}</Table.Cell>
              <Table.Cell>{a.tienda ?? '—'}</Table.Cell>
              <Table.Cell textAlign="right"><strong>{a.creadas}</strong></Table.Cell>
              <Table.Cell textAlign="right">{a.gestionadas}</Table.Cell>
            </Table.Row>
          ))}
        </Table.Body>
      </Table>
    </Segment>
  );

  const resultados = (
    <Segment className="tt-card" key="resultados">
      <Header as="h3" className="tt-card-title">
        <Icon name="tasks" />
        <Header.Content>
          Cierres por resultado
          <Header.Subheader>{rangeLabel}</Header.Subheader>
        </Header.Content>
      </Header>
      {data?.por_resultado.length === 0 ? (
        <p className="tt-hint">Aún no hay gestiones cerradas en este periodo.</p>
      ) : (
        <div className="tt-bars">
          {data?.por_resultado.map((r) => (
            <div className="tt-bar-row" key={r.resultado}>
              <div className="tt-bar-label">{r.resultado}</div>
              <div className="tt-bar-track">
                <div className="tt-bar-fill" style={{ width: `${totalResultados ? (r.cantidad / totalResultados) * 100 : 0}%` }} />
              </div>
              <div className="tt-bar-value">
                {r.cantidad}
                <span className="tt-sub"> {totalResultados ? Math.round((r.cantidad / totalResultados) * 100) : 0}%</span>
              </div>
            </div>
          ))}
        </div>
      )}
    </Segment>
  );

  return (
    <div className="tt-page">
      <div className="tt-page-head">
        <Header as="h2" className="tt-page-title">
          Informes de supervisión
          <Header.Subheader>
            {data ? `Actualizado ${formatDateTime(data.generado_en)}` : 'Cargando…'}
            {data?.tienda_scope_id != null && user.tienda ? ` · Solo tienda ${user.tienda}` : ''}
          </Header.Subheader>
        </Header>
        <div className="tt-page-tools">
          <Button.Group size="small">
            {RANGES.map((r) => (
              <Button key={r.value} primary={range === r.value} basic={range !== r.value} onClick={() => setRange(r.value)}>
                {r.label}
              </Button>
            ))}
          </Button.Group>
          <Button size="small" basic icon="refresh" aria-label="Actualizar" loading={loading} onClick={load} />
        </div>
      </div>

      {error && <Message negative content={error} />}

      <Segment className="tt-stats" loading={loading && !data}>
        <Header as="h4" className="tt-section">Estado actual de la cola</Header>
        <Statistic.Group widths={4} size="small">
          <Statistic className="tt-stat-pending">
            <Statistic.Value>{g?.pendientes ?? '—'}</Statistic.Value>
            <Statistic.Label>En cola</Statistic.Label>
          </Statistic>
          <Statistic className="tt-stat-info">
            <Statistic.Value>{g?.en_gestion ?? '—'}</Statistic.Value>
            <Statistic.Label>En gestión</Statistic.Label>
          </Statistic>
          <Statistic className="tt-stat-pending">
            <Statistic.Value>{g?.por_retomar ?? '—'}</Statistic.Value>
            <Statistic.Label>Por retomar</Statistic.Label>
          </Statistic>
          <Statistic>
            <Statistic.Value className="tt-stat-text">{g?.pendiente_mas_antigua ? ago(g.pendiente_mas_antigua).replace('hace ', '') : '—'}</Statistic.Value>
            <Statistic.Label>Espera de la más antigua</Statistic.Label>
          </Statistic>
        </Statistic.Group>
        <Header as="h4" className="tt-section">Actividad · {rangeLabel}</Header>
        <Statistic.Group widths={3} size="small">
          <Statistic>
            <Statistic.Value>{g?.creadas_en_rango ?? '—'}</Statistic.Value>
            <Statistic.Label>Solicitudes registradas</Statistic.Label>
          </Statistic>
          <Statistic className="tt-stat-done">
            <Statistic.Value>{g?.gestionadas_en_rango ?? '—'}</Statistic.Value>
            <Statistic.Label>Gestionadas (cerradas)</Statistic.Label>
          </Statistic>
          <Statistic>
            <Statistic.Value className="tt-stat-text">{formatDuration(g?.promedio_cierre_segundos)}</Statistic.Value>
            <Statistic.Label>Tiempo promedio hasta el cierre</Statistic.Label>
          </Statistic>
        </Statistic.Group>
      </Segment>

      {data && (
        <Grid stackable>
          <Grid.Column width={10}>{storeFirst ? [tiendas, asesoresTienda, agentes] : [agentes, tiendas, asesoresTienda]}</Grid.Column>
          <Grid.Column width={6}>{resultados}</Grid.Column>
        </Grid>
      )}
    </div>
  );
}
