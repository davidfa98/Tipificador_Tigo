// Mide cuánto tarda cada endpoint, agrupado por la pantalla que lo usa.
//
//   node medicion/endpoints.mjs [--veces 30] [--json salida.json]
//
// Llama a cada endpoint varias veces seguidas con el rol que usa esa pantalla y
// muestra la mediana, el percentil 95 y el máximo en milisegundos, y el peso de
// la respuesta. Para medir sin ayuda de las cachés, arranca los servicios con
// REPORT_CACHE_SECONDS=0, QUEUE_CACHE_SECONDS=0, AGENT_SUMMARY_CACHE_SECONDS=0 y
// CATALOG_CACHE_SECONDS=0. Sube también los límites por minuto de búsqueda
// (SEARCH_RATE_PER_MINUTE y SEARCH_DETAIL_RATE_PER_MINUTE) o baja --veces.
//
// Registra y gestiona solicitudes de prueba: no lo corras contra la operación real.

import { writeFileSync } from 'node:fs';
import { BASE, as, byCode, call, catalogs, createSolicitud, uniqueDocument, USERS, PASSWORD } from '../lib/api.mjs';

const args = process.argv.slice(2);
const opt = (name, def) => {
  const i = args.indexOf(`--${name}`);
  return i >= 0 ? args[i + 1] : def;
};
const TIMES = Number(opt('veces', 30));
const OUT = opt('json', '');

const results = [];

function percentile(sorted, p) {
  return sorted[Math.min(sorted.length - 1, Math.ceil((p / 100) * sorted.length) - 1)];
}

/** Repite la llamada y guarda sus tiempos. fn devuelve la respuesta de call(). */
async function measure(screen, name, fn, { times = TIMES, expect = [200] } = {}) {
  const ms = [];
  const statuses = {};
  let bytes = 0;
  for (let i = 0; i < times; i++) {
    const res = await fn(i);
    statuses[res.status] = (statuses[res.status] || 0) + 1;
    if (expect.includes(res.status)) {
      ms.push(res.ms);
      bytes = Math.max(bytes, res.bytes);
    }
  }
  ms.sort((a, b) => a - b);
  const row = {
    pantalla: screen,
    endpoint: name,
    veces: ms.length,
    p50: ms.length ? Math.round(percentile(ms, 50) * 10) / 10 : null,
    p95: ms.length ? Math.round(percentile(ms, 95) * 10) / 10 : null,
    max: ms.length ? Math.round(ms[ms.length - 1] * 10) / 10 : null,
    kb: Math.round((bytes / 1024) * 10) / 10,
    respuestas: Object.entries(statuses).map(([s, n]) => `${s}: ${n}`).join(', '),
  };
  results.push(row);
  return row;
}

const cat = await catalogs();
const tienda = await as('asesorTiendaBogota');
const callTigo = await as('asesorCallTigo');
const supCall = await as('supCallTigo');
const supTienda = await as('supTiendaBogota');
const lider = await as('lider');
const back = await as('back');
const admin = await as('admin');

// ---- Ingreso ----------------------------------------------------------------
await measure('Ingreso', 'GET /api/auth/config', () => call('GET', '/api/auth/config'));
await measure('Ingreso', 'POST /api/auth/login (comprueba la contraseña)', () =>
  call('POST', '/api/auth/login', { body: { username: USERS.asesorTiendaMedellin, password: PASSWORD } }), { times: 5 });
await measure('Ingreso', 'POST /api/auth/refresh', () =>
  call('POST', '/api/auth/refresh', { headers: { Cookie: tienda.cookie } }));
await measure('Ingreso', 'GET /api/auth/me', () => tienda.get('/api/auth/me'));

// ---- Formulario ---------------------------------------------------------------
const cc = byCode(cat.TIPO_DOCUMENTO, 'CC').id;
const miTienda = cat.TIENDA.find((t) => t.id === tienda.user.tienda_id);
const form = () => ({
  regional_id: miTienda.parent_id,
  tienda_id: miTienda.id,
  operacion_id: byCode(cat.OPERACION, 'TIGO').id,
  producto_id: cat.PRODUCTO[0].id,
  nombre_cliente: 'Cliente Medicion',
  tipo_documento_id: cc,
  numero_documento: uniqueDocument(),
  numero_contacto_1: '3001234567',
  numero_contacto_2: '',
  numero_qr: '3109876543',
  motivo_escalamiento_id: cat.MOTIVO_ESCALAMIENTO[0].id,
});
await measure('Formulario', 'GET /api/catalogs', () => tienda.get('/api/catalogs'));
await measure('Formulario', 'GET /api/form/rules', () => tienda.get('/api/form/rules'));
await measure('Formulario', 'GET /api/solicitudes/abierta', () =>
  tienda.get(`/api/solicitudes/abierta?tipo_documento_id=${cc}&numero_documento=${uniqueDocument()}`));
await measure('Formulario', 'POST /api/solicitudes', () => tienda.post('/api/solicitudes', form()), {
  times: Math.min(TIMES, 8),
  expect: [201],
});

// ---- Gestión ------------------------------------------------------------------
await measure('Gestión', 'GET /api/queue', () => callTigo.get('/api/queue'));
await measure('Gestión', 'GET /api/gestion/mine', () => callTigo.get('/api/gestion/mine'));
await measure('Gestión', 'GET /api/gestion/agents-summary', () => callTigo.get('/api/gestion/agents-summary'));
// Ciclo completo: toma automática, avance, señal de actividad y devolución.
const mine = await callTigo.get('/api/gestion/mine');
if (mine.body.actual) await callTigo.post(`/api/gestion/${mine.body.actual.id}/devolver`, { observacion: 'Medicion: libera la gestion en curso' });
let taken = null;
const cycles = Math.min(TIMES, 10);
const take = [], save = [], beat = [], give = [];
for (let i = 0; i < cycles; i++) {
  const t = await callTigo.post('/api/queue/take-next');
  if (t.status !== 200) break;
  taken = t.body.solicitud.id;
  take.push(t);
  save.push(await callTigo.patch(`/api/gestion/${taken}`, { observacion: 'Avance de la medicion de tiempos' }));
  beat.push(await callTigo.post(`/api/gestion/${taken}/heartbeat`));
  give.push(await callTigo.post(`/api/gestion/${taken}/devolver`, { observacion: 'Medicion: vuelve a la cola' }));
}
const replay = (list) => (i) => Promise.resolve(list[i]);
await measure('Gestión', 'POST /api/queue/take-next (toma automática)', replay(take), { times: take.length });
await measure('Gestión', 'PATCH /api/gestion/{id} (guardar avance)', replay(save), { times: save.length });
await measure('Gestión', 'POST /api/gestion/{id}/heartbeat', replay(beat), { times: beat.length, expect: [204] });
await measure('Gestión', 'POST /api/gestion/{id}/devolver', replay(give), { times: give.length });

// ---- Búsqueda -----------------------------------------------------------------
const doc = uniqueDocument();
const known = await createSolicitud({ documento: doc, nombre: 'Zoraida Quintanilla Medicion' });
const q = (text, by) => `/api/search?q=${encodeURIComponent(text)}${by ? `&by=${by}` : ''}`;
await measure('Búsqueda', 'GET /api/search por documento', () => lider.get(q(doc, 'documento')));
await measure('Búsqueda', 'GET /api/search por teléfono', () => lider.get(q('3001234567', 'telefono')));
await measure('Búsqueda', 'GET /api/search por nombre poco común', () => lider.get(q('ZORAIDA QUINTANILLA', 'nombre')));
await measure('Búsqueda', 'GET /api/search por nombre muy común', () => lider.get(q('MARIA', 'nombre')));
await measure('Búsqueda', 'GET /api/search por nombre muy común (asesor de una entidad)', () => callTigo.get(q('RODRIGUEZ', 'nombre')));
await measure('Búsqueda', 'GET /api/search por nombre muy común (tienda de una regional)', () => supTienda.get(q('GOMEZ', 'nombre')));
await measure('Búsqueda', 'GET /api/search automática con número', () => lider.get(q(doc)));
await measure('Búsqueda', 'GET /api/search automática con texto', () => lider.get(q('CARLOS GOMEZ')));
await measure('Búsqueda', 'GET /api/search por ID', () => lider.get(q(String(known), 'id')));
await measure('Búsqueda', 'GET /api/search/solicitudes/{id}', () => lider.get(`/api/search/solicitudes/${known}`));

// ---- Informes -----------------------------------------------------------------
for (const range of ['today', '7d', '30d']) {
  await measure('Informes', `GET /api/reports/dashboard ${range} (Líder, todo)`, () => lider.get(`/api/reports/dashboard?range=${range}`));
}
const tigo = byCode(cat.OPERACION, 'TIGO').id;
await measure('Informes', 'GET /api/reports/dashboard 30d (Líder, filtro Tigo)', () => lider.get(`/api/reports/dashboard?range=30d&entidad=${tigo}`));
await measure('Informes', 'GET /api/reports/dashboard 30d (Supervisor Call, su entidad)', () => supCall.get('/api/reports/dashboard?range=30d'));
await measure('Informes', 'GET /api/reports/dashboard 30d (Supervisor Tienda, su regional)', () => supTienda.get('/api/reports/dashboard?range=30d'));
await measure('Informes', 'GET /api/gestion/agents-summary (Supervisor Call)', () => supCall.get('/api/gestion/agents-summary'));

// ---- Usuarios -----------------------------------------------------------------
await measure('Usuarios', 'GET /api/users (primera página)', () => admin.get('/api/users'));
await measure('Usuarios', 'GET /api/users?q= (por nombre)', () => admin.get('/api/users?q=carga%20call%2012'));
await measure('Usuarios', 'GET /api/users (Back de Accesos)', () => back.get('/api/users'));
await measure('Usuarios', 'GET /api/mesa-ayuda/bandeja (abiertos)', () => back.get('/api/mesa-ayuda/bandeja'));
await measure('Usuarios', 'GET /api/mesa-ayuda/bandeja (cerrados)', () => back.get('/api/mesa-ayuda/bandeja?estado=cerrados'));
await measure('Usuarios', 'GET /api/permissions', () => admin.get('/api/permissions'));
await measure('Usuarios', 'GET /api/permissions/audit', () => admin.get('/api/permissions/audit'));
await measure('Usuarios', 'GET /api/mfa/settings', () => admin.get('/api/mfa/settings'));
await measure('Usuarios', 'GET /api/mfa/users', () => admin.get('/api/mfa/users'));
await measure('Usuarios', 'GET /api/mfa/audit', () => admin.get('/api/mfa/audit'));

// ---- Catálogos ----------------------------------------------------------------
await measure('Catálogos', 'GET /api/catalogs/items?type=TIENDA', () => lider.get('/api/catalogs/items?type=TIENDA'));
await measure('Catálogos', 'GET /api/catalogs/items?type=MOTIVO_CANCELACION', () => lider.get('/api/catalogs/items?type=MOTIVO_CANCELACION'));

// ---- Resultado ------------------------------------------------------------------
const pad = (s, n) => String(s ?? '—').padEnd(n);
const num = (s, n) => String(s ?? '—').padStart(n);
console.log(`\nMedición contra ${BASE}, ${TIMES} veces cada endpoint\n`);
console.log(`${pad('Pantalla', 11)} ${pad('Endpoint', 62)} ${num('p50 ms', 8)} ${num('p95 ms', 8)} ${num('máx ms', 8)} ${num('KB', 7)}  Respuestas`);
for (const r of results) {
  console.log(`${pad(r.pantalla, 11)} ${pad(r.endpoint, 62)} ${num(r.p50, 8)} ${num(r.p95, 8)} ${num(r.max, 8)} ${num(r.kb, 7)}  ${r.respuestas}`);
}
const slow = results.filter((r) => r.p95 != null && r.p95 > 300 && !r.endpoint.includes('login'));
console.log(slow.length ? `\n${slow.length} endpoint(s) por encima de 300 ms en el percentil 95.` : '\nNingún endpoint por encima de 300 ms (sin contar la comprobación de la contraseña).');
if (OUT) writeFileSync(OUT, JSON.stringify({ base: BASE, veces: TIMES, fecha: new Date().toISOString(), resultados: results }, null, 2));
