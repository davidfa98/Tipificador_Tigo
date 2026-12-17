import { useCallback, useEffect, useMemo, useState, type ReactNode } from 'react';
import { Button, Header, Icon, Message, Segment, Table, type SemanticICONS } from 'semantic-ui-react';
import { errorMessage } from '../api/client';
import type { Dashboard, PeriodStats, SlaConfig } from '../api/types';
import { useUser } from '../auth/AuthContext';
import { MoreRows, useRowLimit } from '../components/MoreRows';
import PageHeader from '../components/PageHeader';
import Semaforo from '../components/Semaforo';
import { exportDashboardCsv } from '../lib/exportInforme';
import { ago, formatDateTime, formatDuration, seesAllCallEntities } from '../lib/format';
import { SLA_DEFAULT } from '../lib/semaforo';
import { useCatalogs, useLatest, usePolling } from '../lib/useCatalogs';

const RANGES = [
  { value: 'today', label: 'Hoy' },
  { value: '7d', label: '7 días' },
  { value: '30d', label: '30 días' },
  { value: 'custom', label: 'Rango' },
];

/** Colores de la paleta para gráficas. */
const C = { blue: '#0119B9', cyan: '#00C9F4', amber: '#FFBF01', green: '#00C424', red: '#D62839', track: '#EEF1F8' };

const pct = (a: number, b: number) => (b > 0 ? (a / b) * 100 : null);
const fmtPct = (v: number | null) => (v == null ? '—' : `${Math.round(v)}%`);
const todayISO = () => new Date().toLocaleDateString('en-CA', { timeZone: 'America/Bogota' });

function nivelServicio(p: PeriodStats | undefined) {
  return p ? pct(p.nivel_servicio_a_tiempo, p.nivel_servicio_total) : null;
}

/** Variación contra el periodo anterior. better: si subir es bueno. */
function Delta({ now, before, better, format }: { now: number | null; before: number | null; better: 'up' | 'down'; format: (d: number) => string }) {
  if (now == null || before == null) return <span className="tt-inf-delta">Sin comparación</span>;
  const d = now - before;
  if (Math.abs(d) < 0.5) return <span className="tt-inf-delta">Igual</span>;
  const good = better === 'up' ? d > 0 : d < 0;
  return (
    <span className={`tt-inf-delta ${good ? 'tt-inf-good' : 'tt-inf-bad'}`}>
      <Icon name={d > 0 ? 'arrow up' : 'arrow down'} />
      {format(Math.abs(d))}
    </span>
  );
}

function Kpi({ label, value, tone, foot }: { label: string; value: ReactNode; tone: string; foot: ReactNode }) {
  return (
    <div className={`tt-inf-kpi tt-inf-kpi-${tone}`}>
      <div className="tt-inf-kpi-label">{label}</div>
      <div className="tt-inf-kpi-value">{value}</div>
      <div className="tt-inf-kpi-foot">{foot}</div>
    </div>
  );
}

function Card({ icon, title, sub, children, className }: { icon: SemanticICONS; title: string; sub?: ReactNode; children: ReactNode; className?: string }) {
  return (
    <Segment className={`tt-card ${className ?? ''}`}>
      <Header as="h3" className="tt-card-title">
        <Icon name={icon} />
        <Header.Content>
          {title}
          {sub && <Header.Subheader>{sub}</Header.Subheader>}
        </Header.Content>
      </Header>
      {children}
    </Segment>
  );
}

/** Barras horizontales con su cantidad y porcentaje. */
function HBars({ rows, color, empty }: { rows: { label: string; value: number }[]; color: string; empty: string }) {
  const max = Math.max(0, ...rows.map((r) => r.value));
  const total = rows.reduce((a, r) => a + r.value, 0);
  if (rows.length === 0 || total === 0) return <p className="tt-hint">{empty}</p>;
  return (
    <div className="tt-inf-hbars">
      {rows.map((r) => (
        <div className="tt-inf-hbar" key={r.label}>
          <div className="tt-inf-hbar-head">
            <span>{r.label}</span>
            <strong>
              {r.value} <span className="tt-sub">{Math.round((r.value / total) * 100)}%</span>
            </strong>
          </div>
          <div className="tt-inf-track">
            <div style={{ width: `${max ? (r.value / max) * 100 : 0}%`, background: color }} />
          </div>
        </div>
      ))}
    </div>
  );
}

/** Medidor semicircular del nivel de servicio con la marca de la meta. */
function Gauge({ value, meta }: { value: number | null; meta: number }) {
  const v = value ?? 0;
  const color = value == null ? C.track : v >= meta ? C.green : v >= meta - 10 ? C.amber : C.red;
  const a = Math.PI * (1 - meta / 100);
  const p = (r: number) => `${110 + r * Math.cos(a)} ${110 - r * Math.sin(a)}`;
  return (
    <svg viewBox="0 0 220 128" className="tt-inf-gauge" role="img" aria-label={`Nivel de servicio ${fmtPct(value)}, meta ${meta}%`}>
      <path d="M 20 110 A 90 90 0 0 1 200 110" fill="none" stroke={C.track} strokeWidth="18" strokeLinecap="round" />
      {value != null && (
        <path d="M 20 110 A 90 90 0 0 1 200 110" fill="none" stroke={color} strokeWidth="18" strokeLinecap="round" pathLength={100} strokeDasharray={`${Math.max(v, 0.5)} 100`} />
      )}
      <path d={`M ${p(76)} L ${p(104)}`} stroke={C.blue} strokeWidth="3" />
      <text x="110" y="100" textAnchor="middle" fontSize="34" fontWeight="800" fill="#141a33">{fmtPct(value)}</text>
      <text x="110" y="124" textAnchor="middle" fontSize="11" fill="#5a6280">Meta {meta}%</text>
    </svg>
  );
}

/** Líneas de radicadas y gestionadas por hora. */
function HourChart({ data, hastaHora }: { data: Dashboard['por_hora']; hastaHora?: number }) {
  const used = data.filter((h) => h.radicadas + h.gestionadas > 0).map((h) => h.hora);
  const from = Math.min(7, ...used);
  // Hoy: hasta la hora actual, para no dibujar horas que aún no llegan.
  const to = hastaHora != null ? Math.max(from + 1, hastaHora) : Math.max(19, ...used);
  const hours = data.filter((h) => h.hora >= from && h.hora <= to);
  const max = Math.max(1, ...hours.map((h) => Math.max(h.radicadas, h.gestionadas)));
  const W = 600;
  const H = 180;
  const x = (i: number) => (hours.length > 1 ? (i / (hours.length - 1)) * W : 0);
  const y = (v: number) => H - (v / max) * (H - 16);
  const line = (k: 'radicadas' | 'gestionadas') => hours.map((h, i) => `${x(i)},${y(h[k])}`).join(' ');
  const step = hours.length > 12 ? 2 : 1;
  return (
    <>
      <div className="tt-inf-legend">
        <span><i style={{ background: C.blue }} />Radicadas</span>
        <span><i style={{ background: C.cyan }} />Gestionadas</span>
      </div>
      <svg viewBox={`-24 -6 ${W + 40} ${H + 30}`} className="tt-inf-linechart" role="img" aria-label="Solicitudes radicadas y gestionadas por hora del día">
        {[0, 0.5, 1].map((f) => (
          <g key={f}>
            <line x1="0" x2={W} y1={y(max * f)} y2={y(max * f)} stroke={f === 0 ? '#c9cfe3' : C.track} />
            <text x="-6" y={y(max * f) + 4} textAnchor="end" fontSize="11" fill="#5a6280">{Math.round(max * f)}</text>
          </g>
        ))}
        <polyline fill="none" stroke={C.blue} strokeWidth="3" strokeLinejoin="round" points={line('radicadas')} />
        <polyline fill="none" stroke={C.cyan} strokeWidth="3" strokeLinejoin="round" points={line('gestionadas')} />
        {hours.map((h, i) => (
          <g key={h.hora}>
            <circle cx={x(i)} cy={y(h.radicadas)} r="3" fill={C.blue}><title>{`${h.hora}h: ${h.radicadas} radicadas`}</title></circle>
            <circle cx={x(i)} cy={y(h.gestionadas)} r="3" fill={C.cyan}><title>{`${h.hora}h: ${h.gestionadas} gestionadas`}</title></circle>
            {i % step === 0 && <text x={x(i)} y={H + 20} textAnchor="middle" fontSize="11" fill="#5a6280">{h.hora}h</text>}
          </g>
        ))}
      </svg>
    </>
  );
}

export default function Informes() {
  const user = useUser();
  const { catalogs } = useCatalogs();
  const [range, setRange] = useState('today');
  const [desde, setDesde] = useState(todayISO);
  const [hasta, setHasta] = useState(todayISO);
  // Filtros: null es todas o todos.
  const [entidad, setEntidad] = useState<number | null>(null);
  const [entidadCall, setEntidadCall] = useState<number | null>(null);
  const [motivoEsc, setMotivoEsc] = useState<number | null>(null);
  const [producto, setProducto] = useState<number | null | undefined>(undefined);
  const [regional, setRegional] = useState<number | null>(null);
  const [tienda, setTienda] = useState<number | null>(null);
  const [agente, setAgente] = useState<number | null>(null);
  const [data, setData] = useState<Dashboard | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [now, setNow] = useState(Date.now());

  // La vista abre en Hogar / Fija si el catálogo lo tiene.
  useEffect(() => {
    if (producto !== undefined || !catalogs) return;
    const hogar = catalogs.PRODUCTO?.find((p) => /hogar|fija/i.test(p.label) || /HOGAR|FIJA/.test(p.code));
    setProducto(hogar?.id ?? null);
  }, [catalogs, producto]);

  // Un rol de tienda ya viene limitado a su regional (o su tienda).
  const regionalFija = user.role === 'SUPERVISOR_TIENDA' ? user.regional_id : null;
  const regionalActiva = regionalFija ?? regional;
  const regionales = catalogs?.REGIONAL ?? [];
  const tiendas = (catalogs?.TIENDA ?? []).filter((t) => regionalActiva == null || t.parent_id === regionalActiva);
  const productos = catalogs?.PRODUCTO ?? [];
  // El filtro por entidad de Call Center es para quien las ve todas. A un
  // aliado el servidor le fija la suya.
  const puedeFiltrarEntidadCall = seesAllCallEntities(user);
  const entidadesCall = catalogs?.ENTIDAD ?? [];
  const motivosEsc = catalogs?.MOTIVO_ESCALAMIENTO ?? [];

  const params = new URLSearchParams({ range });
  if (range === 'custom') {
    params.set('desde', desde);
    params.set('hasta', hasta);
  }
  if (entidad != null) params.set('entidad', String(entidad));
  if (entidadCall != null && puedeFiltrarEntidadCall) params.set('entidad_call', String(entidadCall));
  if (motivoEsc != null) params.set('motivo_escalamiento', String(motivoEsc));
  if (producto != null) params.set('producto', String(producto));
  if (regional != null && regionalFija == null) params.set('regional', String(regional));
  if (tienda != null) params.set('tienda', String(tienda));
  const path = `/api/reports/dashboard?${params.toString()}`;
  const ready = producto !== undefined && (range !== 'custom' || (desde !== '' && hasta !== '' && desde <= hasta));

  const applyData = useCallback((d: Dashboard) => {
    setData(d);
    setError(null);
    setLoading(false);
    setNow(Date.now());
  }, []);
  const applyError = useCallback((e: unknown) => {
    setError(errorMessage(e));
    setLoading(false);
  }, []);
  const load = useLatest<Dashboard>(path, applyData, applyError);

  useEffect(() => {
    if (!ready) return;
    setLoading(true);
    void load();
  }, [load, ready]);
  // Refresco automático cada minuto; no acumula peticiones si la red va lenta.
  const poll = useCallback(() => void (ready ? load({ poll: true }) : undefined), [load, ready]);
  usePolling(poll, 60_000);

  const g = data?.general;
  const sla: SlaConfig = data?.sla ?? user.semaforo ?? SLA_DEFAULT;
  const per = data?.periodo;
  const prev = data?.periodo_anterior;
  const ns = nivelServicio(per);
  const nsPrev = nivelServicio(prev);
  const vs = range === 'today' ? 'vs ayer' : 'vs periodo anterior';
  const rangeLabel = range === 'custom' ? `${desde} a ${hasta}` : (RANGES.find((r) => r.value === range)?.label.toLowerCase() ?? '');
  const entidades = data?.cola_por_entidad ?? [];
  const entidadFija = data?.entidad_fija ?? false;
  const productoNombre = data?.producto ?? null;
  const vista = productoNombre ? `Vista ${productoNombre}` : 'Vista todos los productos';

  // Ranking: por gestiones cerradas; el filtro de agente lo resalta solo a él.
  const ranking = useMemo(() => {
    const rows = (data?.agentes ?? []).filter((a) => a.cerradas + a.tomadas > 0 || agente === a.agent_id);
    return agente == null ? rows.slice(0, 10) : rows.filter((a) => a.agent_id === agente);
  }, [data, agente]);
  const maxCerradas = Math.max(1, ...ranking.map((a) => a.cerradas));

  const filasAgentes = useRowLimit(agente == null ? data?.agentes : data?.agentes.filter((a) => a.agent_id === agente));
  const filasTiendas = useRowLimit(data?.tiendas);
  const filasAsesoresTienda = useRowLimit(data?.asesores_tienda);

  // Distribuciones.
  const estados = g && per
    ? [
        { label: 'Pendiente', value: g.pendientes, color: C.amber },
        { label: 'En gestión', value: g.en_gestion, color: C.cyan },
        { label: 'Por retomar', value: g.por_retomar, color: C.blue },
        { label: `Gestionadas (${rangeLabel})`, value: per.gestionadas, color: C.green },
      ]
    : [];
  const totalEstados = estados.reduce((a, e) => a + e.value, 0);
  const porRegional = useMemo(() => {
    const m = new Map<string, number>();
    for (const t of data?.tiendas ?? []) m.set(t.regional ?? 'Sin regional', (m.get(t.regional ?? 'Sin regional') ?? 0) + t.creadas);
    return [...m].map(([label, value]) => ({ label, value })).sort((a, b) => b.value - a.value);
  }, [data]);
  const maxBucket = Math.max(1, ...(data?.antiguedad ?? []).map((b) => b.cantidad));
  const bucketColor = (desdeMin: number) => (desdeMin + 15 <= sla.verde_min ? C.green : desdeMin < sla.ambar_min ? C.amber : C.red);
  const esperaPct = per?.atencion_segundos ? Math.min(100, ((per.espera_segundos ?? 0) / Math.max(per.atencion_segundos, per.espera_segundos ?? 0)) * 100) : 0;

  return (
    <div className="tt-page tt-informes">
      <PageHeader
        icon="chart bar outline"
        title="Informes de operación"
        subtitle={
          <>
            {data ? `Actualizado ${formatDateTime(data.generado_en)} · se refresca cada minuto` : 'Cargando…'}
            {data?.regional_scope_id != null && user.regional && regionalFija != null ? ` · Solo regional ${user.regional}` : ''}
            {data?.entidad_call_fija && data.entidad_call ? ` · Solo ${data.entidad_call}` : ''}
            {entidadFija && data?.entidad ? ` · Solo operación ${data.entidad}` : ''}
          </>
        }
      >
        <Button className="tt-hero-button" icon="refresh" aria-label="Actualizar" loading={loading} onClick={() => void load()} />
        <Button className="tt-hero-button" disabled={!data} onClick={() => data && exportDashboardCsv(data, rangeLabel)}>
          <Icon name="file excel outline" />
          Exportar a Excel
        </Button>
      </PageHeader>

      <Segment className="tt-card tt-inf-filters" as="section" aria-label="Filtros">
        <div className="tt-inf-field tt-inf-field-wide">
          <span className="tt-inf-field-label" id="f-periodo">Periodo</span>
          <div className="tt-inf-seg" role="group" aria-labelledby="f-periodo">
            {RANGES.map((r) => (
              <button key={r.value} type="button" className={range === r.value ? 'active' : ''} aria-pressed={range === r.value} onClick={() => setRange(r.value)}>
                {r.label}
              </button>
            ))}
          </div>
        </div>
        {range === 'custom' && (
          <>
            <label className="tt-inf-field">
              <span className="tt-inf-field-label">Desde</span>
              <input type="date" value={desde} max={hasta || todayISO()} onChange={(e) => setDesde(e.target.value)} />
            </label>
            <label className="tt-inf-field">
              <span className="tt-inf-field-label">Hasta</span>
              <input type="date" value={hasta} min={desde} max={todayISO()} onChange={(e) => setHasta(e.target.value)} />
            </label>
          </>
        )}
        <label className="tt-inf-field">
          <span className="tt-inf-field-label">Producto</span>
          <select value={producto ?? ''} onChange={(e) => setProducto(e.target.value ? Number(e.target.value) : null)}>
            <option value="">Todos</option>
            {productos.map((p) => <option key={p.id} value={p.id}>{p.label}</option>)}
          </select>
        </label>
        {puedeFiltrarEntidadCall && !data?.entidad_call_fija && entidadesCall.length > 0 && (
          <label className="tt-inf-field">
            <span className="tt-inf-field-label">Entidad</span>
            <select
              id="tt-informes-entidad-call"
              value={entidadCall ?? ''}
              onChange={(e) => {
                setEntidadCall(e.target.value ? Number(e.target.value) : null);
                setAgente(null);
              }}
            >
              <option value="">Todas</option>
              {entidadesCall.map((e) => <option key={e.id} value={e.id}>{e.label}</option>)}
            </select>
          </label>
        )}
        {!entidadFija && entidades.length > 1 && (
          <label className="tt-inf-field">
            <span className="tt-inf-field-label">Operación</span>
            <select value={entidad ?? ''} onChange={(e) => setEntidad(e.target.value ? Number(e.target.value) : null)}>
              <option value="">Todas</option>
              {entidades.map((e) => <option key={e.entidad_id} value={e.entidad_id}>{e.entidad}</option>)}
            </select>
          </label>
        )}
        {motivosEsc.length > 0 && (
          <label className="tt-inf-field tt-inf-field-motivo">
            <span className="tt-inf-field-label">Motivo de escalamiento</span>
            <select
              id="tt-informes-motivo-escalamiento"
              value={motivoEsc ?? ''}
              onChange={(e) => setMotivoEsc(e.target.value ? Number(e.target.value) : null)}
            >
              <option value="">Todos</option>
              {motivosEsc.map((m) => <option key={m.id} value={m.id}>{m.label}</option>)}
            </select>
          </label>
        )}
        {regionalFija == null && (
          <label className="tt-inf-field">
            <span className="tt-inf-field-label">Regional</span>
            <select
              value={regional ?? ''}
              onChange={(e) => {
                setRegional(e.target.value ? Number(e.target.value) : null);
                setTienda(null);
              }}
            >
              <option value="">Todas</option>
              {regionales.map((r) => <option key={r.id} value={r.id}>{r.label}</option>)}
            </select>
          </label>
        )}
        <label className="tt-inf-field">
          <span className="tt-inf-field-label">Tienda</span>
          <select value={tienda ?? ''} onChange={(e) => setTienda(e.target.value ? Number(e.target.value) : null)}>
            <option value="">Todas</option>
            {tiendas.map((t) => <option key={t.id} value={t.id}>{t.label}</option>)}
          </select>
        </label>
        <label className="tt-inf-field">
          <span className="tt-inf-field-label">Agente</span>
          <select value={agente ?? ''} onChange={(e) => setAgente(e.target.value ? Number(e.target.value) : null)}>
            <option value="">Todos</option>
            {(data?.agentes ?? []).map((a) => <option key={a.agent_id} value={a.agent_id}>{a.full_name}</option>)}
          </select>
        </label>
      </Segment>

      {error && <Message negative content={error} />}

      <section className="tt-inf-kpis" aria-label="Indicadores">
        <Kpi
          label="En cola"
          tone="amber"
          value={g?.pendientes ?? '—'}
          foot={g?.pendiente_mas_antigua ? `La más antigua ${ago(g.pendiente_mas_antigua, now)}` : 'Sin pendientes'}
        />
        <Kpi label="En gestión" tone="cyan" value={g?.en_gestion ?? '—'} foot={`${g?.por_retomar ?? 0} por retomar`} />
        <Kpi
          label={`Gestionadas · ${rangeLabel}`}
          tone="green"
          value={per?.gestionadas ?? '—'}
          foot={<><Delta now={per?.gestionadas ?? null} before={prev?.gestionadas ?? null} better="up" format={(d) => String(Math.round(d))} /> {vs}</>}
        />
        <Kpi
          label="Tiempo medio de atención"
          tone="blue"
          value={formatDuration(per?.atencion_segundos)}
          foot={<><Delta now={per?.atencion_segundos ?? null} before={prev?.atencion_segundos ?? null} better="down" format={(d) => formatDuration(d)} /> {vs}</>}
        />
        <Kpi
          label="Nivel de servicio"
          tone={ns == null ? 'plain' : ns >= sla.meta_pct ? 'green' : 'amber'}
          value={fmtPct(ns)}
          foot={<><Delta now={ns} before={nsPrev} better="up" format={(d) => `${Math.round(d)} pts`} /> {vs}</>}
        />
      </section>

      <div className="tt-inf-section-head">
        <h2>{vista}</h2>
        <div className="tt-inf-chips" aria-label="Semáforo desde la radicación">
          <span><i style={{ background: C.green }} />Menos de {sla.verde_min} min</span>
          <span><i style={{ background: C.amber }} />{sla.verde_min} a {sla.ambar_min} min</span>
          <span><i style={{ background: C.red }} />Más de {sla.ambar_min} min</span>
        </div>
      </div>

      {data && (
        <>
          <div className="tt-inf-grid3">
            <Card icon="hourglass half" title="Antigüedad de la cola" sub={`${g?.pendientes ?? 0} pendientes por tramos de 15 min desde la radicación`}>
              <div className="tt-inf-vbars" role="img" aria-label={data.antiguedad.map((b) => `${b.desde_min}${b.hasta_min ? `-${b.hasta_min}` : '+'} min: ${b.cantidad}`).join(', ')}>
                {data.antiguedad.map((b) => (
                  <div className="tt-inf-vbar" key={b.desde_min}>
                    <strong>{b.cantidad}</strong>
                    <div style={{ height: `${(b.cantidad / maxBucket) * 140}px`, background: bucketColor(b.desde_min) }} />
                    <span>{b.hasta_min ? `${b.desde_min}-${b.hasta_min}` : `+${b.desde_min}`} min</span>
                  </div>
                ))}
              </div>
            </Card>

            <Card icon="tachometer alternate" title="Nivel de servicio" sub={`Tomadas dentro de ${sla.nivel_servicio_min} min · meta ${sla.meta_pct}%`}>
              <Gauge value={ns} meta={sla.meta_pct} />
              <p className="tt-inf-center tt-hint">
                {per && per.nivel_servicio_total > 0
                  ? `${per.nivel_servicio_a_tiempo} de ${per.nivel_servicio_total} a tiempo${ns != null && ns < sla.meta_pct ? ` · faltan ${Math.ceil(sla.meta_pct - ns)} puntos para la meta` : ''}`
                  : 'Aún no hay solicitudes para medir en este periodo.'}
              </p>
            </Card>

            <Card icon="stopwatch" title="Tiempo medio de atención" sub={`Promedio por tramo · ${rangeLabel}`}>
              <div className="tt-inf-tramo">
                <div className="tt-inf-hbar-head"><span>Radicación → toma</span><strong>{formatDuration(per?.espera_segundos)}</strong></div>
                <div className="tt-inf-track"><div style={{ width: `${esperaPct}%`, background: C.cyan }} /></div>
              </div>
              <div className="tt-inf-tramo">
                <div className="tt-inf-hbar-head"><span>Toma → cierre</span><strong>{formatDuration(per?.gestion_segundos)}</strong></div>
                <div className="tt-inf-track">
                  <div style={{ width: `${per?.atencion_segundos ? Math.min(100, ((per.gestion_segundos ?? 0) / per.atencion_segundos) * 100) : 0}%`, background: C.blue }} />
                </div>
              </div>
              <div className="tt-inf-total">
                <span>Radicación → cierre</span>
                <strong>{formatDuration(per?.atencion_segundos)}</strong>
              </div>
            </Card>
          </div>

          <Card icon="list ol" title="Cola en vivo con semáforo" sub="Las pendientes más antiguas. El mismo semáforo se ve en Gestión y en Búsqueda.">
            {data.cola_semaforo.length === 0 ? (
              <p className="tt-hint">No hay solicitudes pendientes.</p>
            ) : (
              <Table compact basic="very" unstackable className="tt-rtable">
                <Table.Header>
                  <Table.Row>
                    <Table.HeaderCell>Espera</Table.HeaderCell>
                    <Table.HeaderCell>Solicitud</Table.HeaderCell>
                    <Table.HeaderCell>Producto</Table.HeaderCell>
                    <Table.HeaderCell>Operación</Table.HeaderCell>
                    <Table.HeaderCell>Tienda</Table.HeaderCell>
                    <Table.HeaderCell>Radicada</Table.HeaderCell>
                  </Table.Row>
                </Table.Header>
                <Table.Body>
                  {data.cola_semaforo.map((q) => (
                    <Table.Row key={q.id}>
                      <Table.Cell className="tt-rt-title"><Semaforo createdAt={q.created_at} now={now} sla={sla} /></Table.Cell>
                      <Table.Cell data-label="Solicitud"><span className="tt-id">#{q.id}</span></Table.Cell>
                      <Table.Cell data-label="Producto">{q.producto}</Table.Cell>
                      <Table.Cell data-label="Operación">{q.entidad}</Table.Cell>
                      <Table.Cell data-label="Tienda">{q.tienda}</Table.Cell>
                      <Table.Cell data-label="Radicada">{formatDateTime(q.created_at)}</Table.Cell>
                    </Table.Row>
                  ))}
                </Table.Body>
              </Table>
            )}
          </Card>

          <div className="tt-inf-grid2">
            <Card icon="chart line" title="Radicadas y gestionadas por hora" sub={rangeLabel}>
              <HourChart
                data={data.por_hora}
                hastaHora={range === 'today' ? Number(new Date(now).toLocaleString('en-US', { timeZone: 'America/Bogota', hour: 'numeric', hourCycle: 'h23' })) : undefined}
              />
            </Card>
            <Card icon="trophy" title="Ranking de agentes" sub={`Gestiones cerradas, tiempo medio y nivel de servicio · ${rangeLabel}`}>
              {ranking.length === 0 ? (
                <p className="tt-hint">Aún no hay gestiones en este periodo.</p>
              ) : (
                <Table compact basic="very" unstackable className="tt-rtable tt-rtable-metrics">
                  <Table.Header>
                    <Table.Row>
                      <Table.HeaderCell>Agente</Table.HeaderCell>
                      <Table.HeaderCell>Gestiones</Table.HeaderCell>
                      <Table.HeaderCell textAlign="right">T. medio</Table.HeaderCell>
                      <Table.HeaderCell textAlign="right">Nivel de servicio</Table.HeaderCell>
                    </Table.Row>
                  </Table.Header>
                  <Table.Body>
                    {ranking.map((a, i) => {
                      const v = pct(a.tomas_a_tiempo, a.tomas_nuevas);
                      const tone = v == null ? '' : v >= sla.meta_pct ? 'green' : v >= sla.meta_pct - 10 ? 'amber' : 'red';
                      return (
                        <Table.Row key={a.agent_id}>
                          <Table.Cell className="tt-rt-title">
                            <span className="tt-inf-pos">{i + 1}</span> {a.full_name}
                            <div className="tt-sub">{a.entidad_call ? `${a.entidad_call} · ` : ''}Operación {a.entidad}</div>
                          </Table.Cell>
                          <Table.Cell data-label="Gestiones">
                            <div className="tt-inf-inline-bar">
                              <div style={{ width: `${(a.cerradas / maxCerradas) * 100}%` }} />
                              <strong>{a.cerradas}</strong>
                            </div>
                          </Table.Cell>
                          <Table.Cell textAlign="right" data-label="T. medio">{formatDuration(a.promedio_gestion_segundos)}</Table.Cell>
                          <Table.Cell textAlign="right" data-label="Nivel de servicio">
                            <span className={`tt-inf-pill ${tone ? `tt-inf-pill-${tone}` : ''}`}>{fmtPct(v)}</span>
                          </Table.Cell>
                        </Table.Row>
                      );
                    })}
                  </Table.Body>
                </Table>
              )}
            </Card>
          </div>

          <div className="tt-inf-grid4">
            <Card icon="tasks" title="Por estado" sub="Cola actual y gestionadas">
              {totalEstados === 0 ? (
                <p className="tt-hint">Sin solicitudes.</p>
              ) : (
                <>
                  <div className="tt-inf-stack" role="img" aria-label={estados.map((e) => `${e.label}: ${e.value}`).join(', ')}>
                    {estados.map((e) => e.value > 0 && <div key={e.label} style={{ flexGrow: e.value, background: e.color }} />)}
                  </div>
                  <ul className="tt-inf-stack-legend">
                    {estados.map((e) => (
                      <li key={e.label}><i style={{ background: e.color }} />{e.label} <strong>{e.value}</strong></li>
                    ))}
                  </ul>
                </>
              )}
            </Card>
            <Card
              icon="phone volume"
              title="Por motivo de escalamiento"
              sub={`Radicadas · ${rangeLabel}${motivoEsc != null ? ' · se muestran todos los motivos para comparar' : ''}`}
              className="tt-inf-motivos-esc"
            >
              <HBars
                rows={data.por_motivo_escalamiento.map((r) => ({ label: r.motivo, value: r.cantidad }))}
                color={C.amber}
                empty="Aún no hay solicitudes radicadas con motivo de escalamiento."
              />
            </Card>
            <Card icon="comment alternate outline" title="Por motivo de cancelación" sub={`Cierres · ${rangeLabel}`}>
              <HBars rows={data.por_motivo.map((r) => ({ label: r.resultado, value: r.cantidad }))} color={C.blue} empty="Aún no hay cierres con motivo." />
            </Card>
            <Card icon="flag checkered" title="Por resultado" sub={`Cierres · ${rangeLabel}`}>
              <HBars rows={data.por_resultado.map((r) => ({ label: r.resultado, value: r.cantidad }))} color={C.cyan} empty="Aún no hay gestiones cerradas." />
            </Card>
            <Card icon="map marker alternate" title="Por regional y tienda" sub={`Radicadas · ${rangeLabel}`}>
              <HBars rows={porRegional} color={C.blue} empty="Sin solicitudes radicadas." />
              <div className="tt-inf-sep" />
              <HBars rows={data.tiendas.slice(0, 6).map((t) => ({ label: t.tienda, value: t.creadas }))} color={C.cyan} empty="" />
            </Card>
          </div>

          <h2 className="tt-inf-detail-title">Detalle</h2>
          <div className="tt-cols">
            <div className="tt-col">
              <Card icon="headphones" title="Gestiones por agente" sub={`Asesores Call Center · ${rangeLabel}`}>
                <Table compact basic="very" unstackable className="tt-rtable tt-rtable-metrics">
                  <Table.Header>
                    <Table.Row>
                      <Table.HeaderCell>Agente</Table.HeaderCell>
                      <Table.HeaderCell textAlign="right">Tomadas</Table.HeaderCell>
                      <Table.HeaderCell textAlign="right">Cerradas</Table.HeaderCell>
                      <Table.HeaderCell textAlign="right">Seguim.</Table.HeaderCell>
                      <Table.HeaderCell textAlign="right">En gestión</Table.HeaderCell>
                      <Table.HeaderCell textAlign="right">Por retomar</Table.HeaderCell>
                    </Table.Row>
                  </Table.Header>
                  <Table.Body>
                    {data.agentes.length === 0 && (
                      <Table.Row>
                        <Table.Cell colSpan={6} className="tt-hint tt-rt-title">No hay asesores Call Center activos.</Table.Cell>
                      </Table.Row>
                    )}
                    {filasAgentes.visible.map((a) => (
                      <Table.Row key={a.agent_id}>
                        <Table.Cell className="tt-rt-title">
                          {a.full_name}
                          {!a.is_active && <span className="tt-sub"> (inactivo)</span>}
                          <div className="tt-sub tt-agent-entity">{a.entidad_call ? `${a.entidad_call} · ` : ''}Operación {a.entidad}</div>
                        </Table.Cell>
                        <Table.Cell textAlign="right" data-label="Tomadas">{a.tomadas}</Table.Cell>
                        <Table.Cell textAlign="right" data-label="Cerradas"><strong>{a.cerradas}</strong></Table.Cell>
                        <Table.Cell textAlign="right" data-label="Seguimientos">{a.seguimientos}</Table.Cell>
                        <Table.Cell textAlign="right" data-label="En gestión">{a.en_gestion}</Table.Cell>
                        <Table.Cell textAlign="right" data-label="Por retomar">{a.por_retomar}</Table.Cell>
                      </Table.Row>
                    ))}
                    <MoreRows hidden={filasAgentes.hidden} colSpan={6} onMore={filasAgentes.showMore} />
                  </Table.Body>
                </Table>
              </Card>
              <Card icon="edit outline" title="Registros por asesor de tienda" sub={rangeLabel}>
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
                    {data.asesores_tienda.length === 0 && (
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
              </Card>
            </div>
            <div className="tt-col">
              <Card
                icon="sitemap"
                title="Cola por operación"
                sub={
                  data.mixto_enabled
                    ? `${data.asesores_mixto} ${data.asesores_mixto === 1 ? 'asesor Mixto apoya' : 'asesores Mixto apoyan'} todas`
                    : data.asesores_mixto > 0
                      ? `${data.asesores_mixto} ${data.asesores_mixto === 1 ? 'asesor sigue' : 'asesores siguen'} sin operación asignada`
                      : 'Estado actual de cada operación'
                }
              >
                <Table compact basic="very" unstackable className="tt-rtable tt-rtable-metrics">
                  <Table.Header>
                    <Table.Row>
                      <Table.HeaderCell>Operación</Table.HeaderCell>
                      <Table.HeaderCell textAlign="right">En cola</Table.HeaderCell>
                      <Table.HeaderCell textAlign="right">En gestión</Table.HeaderCell>
                      <Table.HeaderCell textAlign="right">Por retomar</Table.HeaderCell>
                      <Table.HeaderCell textAlign="right">Espera más antigua</Table.HeaderCell>
                      <Table.HeaderCell textAlign="right">Asesores</Table.HeaderCell>
                    </Table.Row>
                  </Table.Header>
                  <Table.Body>
                    {entidades.map((e) => (
                      <Table.Row key={e.entidad_id} active={e.entidad_id === entidad}>
                        <Table.Cell className="tt-rt-title">{e.entidad}</Table.Cell>
                        <Table.Cell textAlign="right" data-label="En cola"><strong>{e.pendientes}</strong></Table.Cell>
                        <Table.Cell textAlign="right" data-label="En gestión">{e.en_gestion}</Table.Cell>
                        <Table.Cell textAlign="right" data-label="Por retomar">{e.por_retomar}</Table.Cell>
                        <Table.Cell textAlign="right" data-label="Espera más antigua">
                          {e.pendiente_mas_antigua ? <Semaforo createdAt={e.pendiente_mas_antigua} now={now} sla={sla} /> : '—'}
                        </Table.Cell>
                        <Table.Cell textAlign="right" data-label="Asesores">{e.asesores}</Table.Cell>
                      </Table.Row>
                    ))}
                  </Table.Body>
                </Table>
              </Card>
              <Card icon="building outline" title="Solicitudes por tienda" sub={`Registradas y gestionadas · ${rangeLabel}`}>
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
              </Card>
            </div>
          </div>
        </>
      )}
    </div>
  );
}
