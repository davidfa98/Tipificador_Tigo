import { useCallback, useEffect, useState } from 'react';
import { Button, Header, Icon, Message, Segment, Table } from 'semantic-ui-react';
import { errorMessage } from '../api/client';
import type { Dashboard } from '../api/types';
import { useUser } from '../auth/AuthContext';
import { MoreRows, useRowLimit } from '../components/MoreRows';
import PageHeader from '../components/PageHeader';
import { StatTile, StatTiles } from '../components/StatTile';
import { ago, formatDateTime, formatDuration } from '../lib/format';
import { useLatest, usePolling } from '../lib/useCatalogs';

const RANGES = [
  { value: 'today', label: 'Hoy' },
  { value: '7d', label: '7 días' },
  { value: '30d', label: '30 días' },
];

export default function Informes() {
  const user = useUser();
  const [range, setRange] = useState('today');
  // Filtro por entidad: null es todas.
  const [entidad, setEntidad] = useState<number | null>(null);
  const [data, setData] = useState<Dashboard | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  const path = `/api/reports/dashboard?range=${range}${entidad != null ? `&entidad=${entidad}` : ''}`;
  const applyData = useCallback((d: Dashboard) => {
    setData(d);
    setError(null);
    setLoading(false);
  }, []);
  const applyError = useCallback((e: unknown) => {
    setError(errorMessage(e));
    setLoading(false);
  }, []);
  const load = useLatest<Dashboard>(path, applyData, applyError);

  useEffect(() => {
    setLoading(true);
    void load();
  }, [load]);
  // El refresco automático no acumula peticiones si la red va lenta.
  const poll = useCallback(() => void load({ poll: true }), [load]);
  usePolling(poll, 60_000);

  // Tablas con un renglón por asesor o por tienda: pueden tener cientos.
  const filasAgentes = useRowLimit(data?.agentes);
  const filasTiendas = useRowLimit(data?.tiendas);
  const filasAsesoresTienda = useRowLimit(data?.asesores_tienda);

  const g = data?.general;
  const rangeLabel = RANGES.find((r) => r.value === range)?.label.toLowerCase() ?? '';
  const totalResultados = data?.por_resultado.reduce((acc, r) => acc + r.cantidad, 0) ?? 0;
  // Las entidades salen de la cola por entidad, que no depende del filtro.
  const entidades = data?.cola_por_entidad ?? [];
  // Un Supervisor Call tiene la entidad fija: el informe es el de la suya y no
  // se le ofrece cambiarla.
  const entidadFija = data?.entidad_fija ?? false;
  const entidadNombre = entidadFija
    ? (data?.entidad ?? null)
    : entidad != null
      ? (entidades.find((e) => e.entidad_id === entidad)?.entidad ?? data?.entidad ?? null)
      : null;
  const deEntidad = entidadNombre ? ` · ${entidadNombre}` : '';
  // El Supervisor Tienda ve primero la información de tiendas; los demás, la del Call Center.
  const storeFirst = user.role === 'SUPERVISOR_TIENDA';

  const agentes = (
    <Segment className="tt-card" key="agentes">
      <Header as="h3" className="tt-card-title">
        <Icon name="headphones" />
        <Header.Content>
          Gestiones por agente
          <Header.Subheader>
            Asesores Call Center{entidadNombre ? ` que atienden ${entidadNombre}` : ''} · {rangeLabel}
          </Header.Subheader>
        </Header.Content>
      </Header>
      <Table compact basic="very" unstackable className="tt-rtable tt-rtable-metrics">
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
              <Table.Cell colSpan={7} className="tt-hint tt-rt-title">No hay asesores Call Center activos.</Table.Cell>
            </Table.Row>
          )}
          {filasAgentes.visible.map((a) => (
            <Table.Row key={a.agent_id}>
              <Table.Cell className="tt-rt-title">
                {a.full_name}
                {!a.is_active && <span className="tt-sub"> (inactivo)</span>}
                <div className="tt-sub tt-agent-entity">Entidad {a.entidad}</div>
              </Table.Cell>
              <Table.Cell textAlign="right" data-label="Tomadas">{a.tomadas}</Table.Cell>
              <Table.Cell textAlign="right" data-label="Cerradas"><strong>{a.cerradas}</strong></Table.Cell>
              <Table.Cell textAlign="right" data-label="Seguimientos">{a.seguimientos}</Table.Cell>
              <Table.Cell textAlign="right" data-label="En gestión">{a.en_gestion}</Table.Cell>
              <Table.Cell textAlign="right" data-label="Por retomar">{a.por_retomar}</Table.Cell>
              <Table.Cell textAlign="right" data-label="Tiempo promedio">{formatDuration(a.promedio_gestion_segundos)}</Table.Cell>
            </Table.Row>
          ))}
          <MoreRows hidden={filasAgentes.hidden} colSpan={7} onMore={filasAgentes.showMore} />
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
          <Header.Subheader>Registradas y gestionadas · {rangeLabel}{deEntidad}</Header.Subheader>
        </Header.Content>
      </Header>
      <Table compact basic="very" unstackable className="tt-rtable tt-rtable-metrics">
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
          {filasTiendas.visible.map((t) => (
            <Table.Row key={t.tienda_id}>
              <Table.Cell className="tt-rt-title">
                {t.tienda}
                <span className="tt-sub"> {t.regional ? `· ${t.regional}` : ''}</span>
              </Table.Cell>
              <Table.Cell textAlign="right" data-label="Registradas"><strong>{t.creadas}</strong></Table.Cell>
              <Table.Cell textAlign="right" data-label="Gestionadas">{t.gestionadas}</Table.Cell>
              <Table.Cell textAlign="right" data-label="En cola">{t.pendientes}</Table.Cell>
              <Table.Cell textAlign="right" data-label="En gestión">{t.en_gestion}</Table.Cell>
              <Table.Cell textAlign="right" data-label="Por retomar">{t.por_retomar}</Table.Cell>
            </Table.Row>
          ))}
          <MoreRows hidden={filasTiendas.hidden} colSpan={6} onMore={filasTiendas.showMore} />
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
          <Header.Subheader>{rangeLabel}{deEntidad}</Header.Subheader>
        </Header.Content>
      </Header>
      <Table compact basic="very" unstackable className="tt-rtable tt-rtable-metrics">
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
              <Table.Cell colSpan={4} className="tt-hint tt-rt-title">No hay asesores de tienda activos.</Table.Cell>
            </Table.Row>
          )}
          {filasAsesoresTienda.visible.map((a) => (
            <Table.Row key={a.user_id}>
              <Table.Cell className="tt-rt-title">{a.full_name}</Table.Cell>
              <Table.Cell data-label="Tienda">{a.tienda ?? '—'}</Table.Cell>
              <Table.Cell textAlign="right" data-label="Registradas"><strong>{a.creadas}</strong></Table.Cell>
              <Table.Cell textAlign="right" data-label="Ya gestionadas">{a.gestionadas}</Table.Cell>
            </Table.Row>
          ))}
          <MoreRows hidden={filasAsesoresTienda.hidden} colSpan={4} onMore={filasAsesoresTienda.showMore} />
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
          <Header.Subheader>{rangeLabel}{deEntidad}</Header.Subheader>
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

  // Cola por entidad: cuánto hay represado en cada operación y quién la
  // atiende, para decidir a qué entidad asignar a los asesores.
  const colaPorEntidad = (
    <Segment className="tt-card" key="cola-entidad">
      <Header as="h3" className="tt-card-title">
        <Icon name="sitemap" />
        <Header.Content>
          Cola por entidad
          <Header.Subheader>
            Estado actual de cada operación
            {data?.mixto_enabled
              ? ` · ${data.asesores_mixto} ${data.asesores_mixto === 1 ? 'asesor Mixto apoya' : 'asesores Mixto apoyan'} todas`
              : data && data.asesores_mixto > 0
                ? ` · ${data.asesores_mixto} ${data.asesores_mixto === 1 ? 'asesor sigue' : 'asesores siguen'} sin entidad asignada`
                : ''}
          </Header.Subheader>
        </Header.Content>
      </Header>
      <Table compact basic="very" unstackable className="tt-rtable tt-rtable-metrics">
        <Table.Header>
          <Table.Row>
            <Table.HeaderCell>Entidad</Table.HeaderCell>
            <Table.HeaderCell textAlign="right">En cola</Table.HeaderCell>
            <Table.HeaderCell textAlign="right">En gestión</Table.HeaderCell>
            <Table.HeaderCell textAlign="right">Por retomar</Table.HeaderCell>
            <Table.HeaderCell textAlign="right">Espera más antigua</Table.HeaderCell>
            <Table.HeaderCell textAlign="right">Asesores propios</Table.HeaderCell>
          </Table.Row>
        </Table.Header>
        <Table.Body>
          {entidades.length === 0 && (
            <Table.Row>
              <Table.Cell colSpan={6} className="tt-hint tt-rt-title">No hay operaciones activas en el catálogo.</Table.Cell>
            </Table.Row>
          )}
          {entidades.map((e) => (
            <Table.Row key={e.entidad_id} active={e.entidad_id === entidad}>
              <Table.Cell className="tt-rt-title">{e.entidad}</Table.Cell>
              <Table.Cell textAlign="right" data-label="En cola"><strong>{e.pendientes}</strong></Table.Cell>
              <Table.Cell textAlign="right" data-label="En gestión">{e.en_gestion}</Table.Cell>
              <Table.Cell textAlign="right" data-label="Por retomar">{e.por_retomar}</Table.Cell>
              <Table.Cell textAlign="right" data-label="Espera más antigua">
                {e.pendiente_mas_antigua ? ago(e.pendiente_mas_antigua).replace('hace ', '') : '—'}
              </Table.Cell>
              <Table.Cell textAlign="right" data-label="Asesores propios">{e.asesores}</Table.Cell>
            </Table.Row>
          ))}
        </Table.Body>
      </Table>
    </Segment>
  );

  return (
    <div className="tt-page">
      <PageHeader
        icon="chart bar outline"
        title="Informes de supervisión"
        subtitle={
          <>
            {data ? `Actualizado ${formatDateTime(data.generado_en)}` : 'Cargando…'}
            {data?.tienda_scope_id != null && user.tienda ? ` · Solo tienda ${user.tienda}` : ''}
            {data?.regional_scope_id != null && user.regional ? ` · Solo regional ${user.regional}` : ''}
            {entidadNombre ? ` · Solo ${entidadNombre}` : ''}
          </>
        }
      >
        {entidades.length > 0 && !entidadFija && (
          <div className="tt-segmented" role="group" aria-label="Entidad">
            <button
              type="button"
              className={`tt-segmented-item${entidad == null ? ' active' : ''}`}
              aria-pressed={entidad == null}
              onClick={() => setEntidad(null)}
            >
              Todas
            </button>
            {entidades.map((e) => (
              <button
                key={e.entidad_id}
                type="button"
                className={`tt-segmented-item${entidad === e.entidad_id ? ' active' : ''}`}
                aria-pressed={entidad === e.entidad_id}
                onClick={() => setEntidad(e.entidad_id)}
              >
                {e.entidad}
              </button>
            ))}
          </div>
        )}
        <div className="tt-segmented" role="group" aria-label="Periodo">
          {RANGES.map((r) => (
            <button
              key={r.value}
              type="button"
              className={`tt-segmented-item${range === r.value ? ' active' : ''}`}
              aria-pressed={range === r.value}
              onClick={() => setRange(r.value)}
            >
              {r.label}
            </button>
          ))}
        </div>
        <Button className="tt-hero-button" icon="refresh" aria-label="Actualizar" loading={loading} onClick={() => void load()} />
      </PageHeader>

      {error && <Message negative content={error} />}

      <StatTiles title={`Estado actual de la cola${deEntidad}`}>
        <StatTile tone="amber" icon="clock outline" label="En cola" value={g?.pendientes ?? '—'} />
        <StatTile tone="cyan" icon="headphones" label="En gestión" value={g?.en_gestion ?? '—'} />
        <StatTile tone="amber" icon="redo" label="Por retomar" value={g?.por_retomar ?? '—'} />
        <StatTile
          icon="hourglass half"
          label="Espera de la más antigua"
          text
          value={g?.pendiente_mas_antigua ? ago(g.pendiente_mas_antigua).replace('hace ', '') : '—'}
        />
      </StatTiles>
      <StatTiles title={`Actividad · ${rangeLabel}${deEntidad}`}>
        <StatTile tone="blue" icon="edit outline" label="Solicitudes registradas" value={g?.creadas_en_rango ?? '—'} />
        <StatTile tone="green" icon="check" label="Gestionadas (cerradas)" value={g?.gestionadas_en_rango ?? '—'} />
        <StatTile icon="stopwatch" label="Tiempo promedio hasta el cierre" text value={formatDuration(g?.promedio_cierre_segundos)} />
      </StatTiles>

      {data && (
        <div className="tt-cols">
          <div className="tt-col">{storeFirst ? [tiendas, asesoresTienda, agentes] : [agentes, tiendas, asesoresTienda]}</div>
          <div className="tt-col">{[colaPorEntidad, resultados]}</div>
        </div>
      )}
    </div>
  );
}
