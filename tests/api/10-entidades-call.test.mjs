// Entidades de Call Center (ABAI, Emtelco y la entidad general, Tigo): la cola
// es compartida, pero la gestión que toma un aliado ya no la ve ni la toca el
// otro, y cada Supervisor Call solo ve informes, agentes, búsquedas y usuarios
// de su entidad, aunque llame directo a la API o cambie los parámetros.

import assert from 'node:assert/strict';
import { after, before, test } from 'node:test';

import { ACCESOS, as, asesorCallDe, byCode, catalogs, createSolicitud, desactivar, nuevoAsesorCall, sleep } from '../lib/api.mjs';

// Los informes se guardan en memoria por alcance y filtros, y se renuevan cada
// minuto. Se pide un rango propio de esta prueba (ayer y hoy): en una
// plataforma recién levantada el informe se calcula en ese momento, ya con los
// asesores de la prueba.
const dia = (t) => new Intl.DateTimeFormat('en-CA', { timeZone: 'America/Bogota' }).format(new Date(t));
const RANGO = `range=custom&desde=${dia(Date.now() - 86_400_000)}&hasta=${dia(Date.now())}`;

/**
 * Pide un informe y, si la copia en memoria es anterior a los asesores de esta
 * prueba (pasa al repetir la prueba contra la misma plataforma), espera a que
 * se renueve. Lo que el informe no debe traer se revisa siempre, sin esperar.
 */
async function informe(s, filtro = '') {
  const con = (res) => res.status !== 200 || [asesorAbai, asesorEmtelco].some((a) => res.body.agentes.some((x) => x.agent_id === a.id));
  let res = await s.get(`/api/reports/dashboard?${RANGO}${filtro}`);
  for (let i = 0; i < 30 && !con(res); i++) {
    await sleep(3000);
    res = await s.get(`/api/reports/dashboard?${RANGO}${filtro}`);
  }
  return res;
}

let cat;
let abai;
let emtelco;
let general;
let tigo;
let coltel;
let asesorAbai;
let asesorEmtelco;
let deAbai;
let deEmtelco;
let libre;
const creados = [];

before(async () => {
  cat = await catalogs();
  abai = byCode(cat.ENTIDAD, 'ABAI').id;
  emtelco = byCode(cat.ENTIDAD, 'EMTELCO').id;
  general = cat.ENTIDAD.find((e) => e.alcance_general).id;
  tigo = byCode(cat.OPERACION, 'TIGO').id;
  coltel = byCode(cat.OPERACION, 'COLTEL').id;
  // Dos asesores de la misma operación (Tigo), uno de cada aliado.
  asesorAbai = await nuevoAsesorCall('TIGO', 'ABAI');
  asesorEmtelco = await nuevoAsesorCall('TIGO', 'EMTELCO');
  creados.push(asesorAbai.id, asesorEmtelco.id);
  deAbai = await createSolicitud({ operacion: 'TIGO', nombre: 'Reparto Aliado Abai' });
  deEmtelco = await createSolicitud({ operacion: 'TIGO', nombre: 'Reparto Aliado Emtelco' });
  libre = await createSolicitud({ operacion: 'TIGO', nombre: 'Reparto Aliado Libre' });
});

after(async () => {
  // Se devuelven a la cola las que quedaron tomadas y se desactivan los asesores.
  for (const [asesor, id] of [[asesorAbai, deAbai], [asesorEmtelco, deEmtelco]]) {
    if (asesor) await asesor.post(`/api/gestion/${id}/devolver`, { observacion: 'Fin de la prueba de entidades' });
  }
  await desactivar(ACCESOS, ...creados);
});

test('la cola es compartida entre aliados de la misma operación y la gestión queda con quien la toma', async () => {
  // Sin tomar, la solicitud no es de ninguna entidad: la ven los dos aliados.
  const admin = await as('admin');
  const pendiente = await admin.get(`/api/search/solicitudes/${libre}`);
  assert.equal(pendiente.body.solicitud.entidad_call_id, null);
  for (const asesor of [asesorAbai, asesorEmtelco]) {
    const ids = [];
    // La cola viene paginada: se busca por id para no depender de su tamaño.
    for (const id of [deAbai, deEmtelco, libre]) {
      const res = await asesor.get(`/api/search?q=${id}&by=id`);
      assert.equal(res.status, 200);
      if (res.body.items.length === 1) ids.push(id);
    }
    assert.deepEqual(ids, [deAbai, deEmtelco, libre], 'cada aliado ve las pendientes de su operación');
  }
  // Un asesor de la otra operación no la ve: la regla de Tigo o Coltel sigue igual.
  const deColtel = await as('asesorCallColtel');
  assert.equal((await deColtel.get(`/api/search?q=${libre}&by=id`)).body.items.length, 0);
  assert.equal((await deColtel.post(`/api/queue/${libre}/take`)).status, 404);

  const tomaAbai = await asesorAbai.post(`/api/queue/${deAbai}/take`);
  assert.equal(tomaAbai.status, 200, JSON.stringify(tomaAbai.body));
  assert.equal(tomaAbai.body.solicitud.entidad_call_id, abai);
  assert.equal(tomaAbai.body.solicitud.entidad_call, 'ABAI');
  const tomaEmtelco = await asesorEmtelco.post(`/api/queue/${deEmtelco}/take`);
  assert.equal(tomaEmtelco.status, 200, JSON.stringify(tomaEmtelco.body));
  assert.equal(tomaEmtelco.body.solicitud.entidad_call_id, emtelco);
});

test('un asesor no ve ni toca la gestión que tiene el otro aliado, aunque conozca el identificador', async () => {
  const ajena = await asesorEmtelco.get(`/api/search/solicitudes/${deAbai}`);
  const inexistente = await asesorEmtelco.get('/api/search/solicitudes/999999999');
  assert.equal(ajena.status, 404);
  // Igual que una que no existe: ni siquiera confirma que el identificador es real.
  assert.deepEqual(ajena.body, inexistente.body);

  for (const [method, path, body] of [
    ['post', '/api/queue/ID/take'],
    ['post', '/api/gestion/ID/retomar'],
    ['post', '/api/gestion/ID/reopen', { observacion: 'Intento desde otro aliado' }],
    ['patch', '/api/gestion/ID', { observacion: 'Intento desde otro aliado' }],
    ['post', '/api/gestion/ID/close', { resultado_id: cat.RESULTADO_GESTION[0].id, observacion: 'Intento desde otro aliado' }],
    ['post', '/api/gestion/ID/devolver', { observacion: 'Intento desde otro aliado' }],
    ['post', '/api/gestion/ID/heartbeat'],
  ]) {
    const res = await asesorEmtelco[method](path.replace('ID', deAbai), body);
    const nada = await asesorEmtelco[method](path.replace('ID', '999999999'), body);
    assert.ok(res.status === 404 || res.status === 409, `${path} respondió ${res.status}`);
    assert.equal(res.status, nada.status, `${path} responde distinto para una gestión de otro aliado`);
    assert.deepEqual(res.body, nada.body, `${path} delata que la gestión existe`);
  }
  for (const q of [`q=${deAbai}&by=id`, 'q=REPARTO ALIADO ABAI&by=nombre']) {
    const res = await asesorEmtelco.get(`/api/search?${q}`);
    assert.equal(res.status, 200);
    assert.equal(res.body.items.some((s) => s.id === deAbai), false, 'la búsqueda trajo una gestión de otro aliado');
  }
  const pidiendoLaOtra = await asesorEmtelco.get(`/api/search?q=REPARTO ALIADO&by=nombre&entidad_call=${abai}`);
  assert.equal(pidiendoLaOtra.status, 403);
  assert.equal(pidiendoLaOtra.body.error.code, 'forbidden_scope');

  // La gestión sigue intacta, con su asesor y su entidad.
  const sigue = await asesorAbai.get(`/api/search/solicitudes/${deAbai}`);
  assert.equal(sigue.status, 200);
  assert.equal(sigue.body.solicitud.estado_gestion, 'EN_GESTION');
  assert.equal(sigue.body.solicitud.assigned_agent_id, asesorAbai.id);
  assert.equal(sigue.body.solicitud.entidad_call_id, abai);
  assert.equal(sigue.body.historial.some((h) => h.agent_id === asesorEmtelco.id), false);
  // Y el resumen por asesor de cada quien es el de su entidad.
  const resumen = await asesorEmtelco.get('/api/gestion/agents-summary');
  assert.equal(resumen.body.agentes.some((a) => a.agent_id === asesorAbai.id), false, 'el resumen trae a un asesor de otro aliado');
  assert.ok(resumen.body.agentes.some((a) => a.agent_id === asesorEmtelco.id));
});

test('el Supervisor Call de un aliado solo ve informes, agentes y gestiones de su entidad', async () => {
  const sup = await as('supCallTigo');
  assert.equal(sup.user.entidad_call_id, emtelco, 'el supervisor de prueba de Tigo es de Emtelco');
  assert.equal(sup.user.entidad_call_general, false);

  const propio = await informe(sup);
  assert.equal(propio.status, 200);
  assert.equal(propio.body.entidad_call_id, emtelco);
  assert.equal(propio.body.entidad_call_fija, true);
  assert.ok(propio.body.agentes.some((a) => a.agent_id === asesorEmtelco.id), 'el informe trae a su asesor');
  for (const a of propio.body.agentes) {
    assert.equal(a.entidad_call, 'Emtelco', `el informe de Emtelco trae al asesor ${a.agent_id} de ${a.entidad_call}`);
  }
  // Pidiendo otra entidad (un aliado o la general) responde 403, sin datos.
  for (const otra of [abai, general]) {
    const ajeno = await sup.get(`/api/reports/dashboard?${RANGO}&entidad_call=${otra}`);
    assert.equal(ajeno.status, 403);
    assert.equal(ajeno.body.error.code, 'forbidden_scope');
    assert.equal(ajeno.body.agentes, undefined);
  }
  // La copia en memoria es por alcance: al supervisor general le llega otra.
  const delGeneral = await (await as('supCallGeneral')).get(`/api/reports/dashboard?${RANGO}`);
  assert.notEqual(delGeneral.headers.get('etag'), propio.headers.get('etag'));

  // Búsqueda y detalle: la gestión de ABAI no existe para él; la de Emtelco sí.
  assert.equal((await sup.get(`/api/search/solicitudes/${deAbai}`)).status, 404);
  assert.equal((await sup.get(`/api/search?q=${deAbai}&by=id`)).body.items.length, 0);
  assert.equal((await sup.get(`/api/search?q=REPARTO ALIADO&by=nombre&entidad_call=${abai}`)).status, 403);
  const suya = await sup.get(`/api/search/solicitudes/${deEmtelco}`);
  assert.equal(suya.status, 200);
  assert.equal(suya.body.solicitud.entidad_call_id, emtelco);
  const porNombre = await sup.get('/api/search?q=REPARTO ALIADO&by=nombre');
  for (const s of porNombre.body.items) {
    assert.ok(s.entidad_call_id === null || s.entidad_call_id === emtelco, `la búsqueda trae la gestión ${s.id} de otra entidad`);
  }

  // Usuarios: ve a su asesor y no al de ABAI, y solo crea asesores de Emtelco y Tigo.
  const usuarios = await sup.get('/api/users?page_size=100');
  assert.ok(usuarios.body.users.some((u) => u.id === asesorEmtelco.id));
  assert.equal(usuarios.body.users.some((u) => u.id === asesorAbai.id), false, 've a un asesor de ABAI');
  assert.equal((await sup.get(`/api/users?q=${asesorAbai.username}`)).body.users.length, 0);
  for (const [caso, operacion, entidad] of [
    ['de ABAI', 'TIGO', 'ABAI'],
    ['de la entidad general', 'TIGO', 'TIGO'],
    ['de Emtelco pero de Coltel', 'COLTEL', 'EMTELCO'],
  ]) {
    const res = await sup.post('/api/users', await asesorCallDe(operacion, entidad));
    assert.equal(res.status, 403, `creó un asesor ${caso} (${res.status})`);
    assert.equal(res.body.error.code, 'forbidden_scope');
  }
  const propioAsesor = await sup.post('/api/users', await asesorCallDe('TIGO', 'EMTELCO'));
  assert.equal(propioAsesor.status, 201, JSON.stringify(propioAsesor.body));
  assert.equal(propioAsesor.body.user.entidad_call_id, emtelco);
  assert.equal(propioAsesor.body.user.entidad_id, tigo);
  creados.push(propioAsesor.body.user.id);
});

test('la entidad general, el Líder y el Administrador ven todas las entidades y filtran por entidad', async () => {
  for (const quien of ['supCallGeneral', 'lider', 'admin']) {
    const s = await as(quien);
    const todo = await informe(s);
    assert.equal(todo.status, 200, `${quien}: ${todo.status}`);
    assert.equal(todo.body.entidad_call_id, null);
    assert.equal(todo.body.entidad_call_fija, false);
    const ids = todo.body.agentes.map((a) => a.agent_id);
    assert.ok(ids.includes(asesorAbai.id) && ids.includes(asesorEmtelco.id), `${quien} ve a los asesores de los dos aliados`);

    for (const [entidad, suyo, ajeno, nombre] of [
      [abai, asesorAbai, asesorEmtelco, 'ABAI'],
      [emtelco, asesorEmtelco, asesorAbai, 'Emtelco'],
    ]) {
      const filtrado = await informe(s, `&entidad_call=${entidad}`);
      assert.equal(filtrado.status, 200);
      assert.equal(filtrado.body.entidad_call_id, entidad);
      assert.equal(filtrado.body.entidad_call, nombre);
      assert.ok(filtrado.body.agentes.some((a) => a.agent_id === suyo.id));
      assert.equal(filtrado.body.agentes.some((a) => a.agent_id === ajeno.id), false, `${quien}: el filtro por ${nombre} trae a un asesor del otro aliado`);
      for (const a of filtrado.body.agentes) assert.equal(a.entidad_call, nombre);

      const busqueda = await s.get(`/api/search?q=REPARTO ALIADO&by=nombre&entidad_call=${entidad}`);
      assert.equal(busqueda.status, 200);
      assert.ok(busqueda.body.items.length > 0, `${quien} encuentra gestiones de ${nombre}`);
      for (const g of busqueda.body.items) assert.equal(g.entidad_call_id, entidad);
    }
    for (const id of [deAbai, deEmtelco, libre]) {
      assert.equal((await s.get(`/api/search/solicitudes/${id}`)).status, 200, `${quien} consulta la solicitud ${id}`);
    }
    // Un filtro que no es una entidad del catálogo se rechaza, no se ignora.
    for (const malo of [tigo, 999999999, 'abc', `${abai} OR 1=1`]) {
      const res = await s.get(`/api/reports/dashboard?${RANGO}&entidad_call=${encodeURIComponent(malo)}`);
      assert.equal(res.status, 400, `${quien}: entidad_call=${malo} respondió ${res.status}`);
    }
  }
  // El supervisor de la entidad general sigue limitado a su operación (Tigo).
  const sup = await as('supCallGeneral');
  assert.equal(sup.user.entidad_call_general, true);
  const usuarios = await sup.get('/api/users?page_size=100');
  assert.ok(usuarios.body.users.some((u) => u.id === asesorAbai.id) && usuarios.body.users.some((u) => u.id === asesorEmtelco.id));
  for (const u of usuarios.body.users) assert.equal(u.entidad_id, tigo, `ve a ${u.username}, de otra operación`);
  const soloAbai = await sup.get(`/api/users?page_size=100&entidad_call=${abai}`);
  for (const u of soloAbai.body.users) assert.equal(u.entidad_call_id, abai);
  const otraOperacion = await sup.get(`/api/reports/dashboard?${RANGO}&entidad=${coltel}`);
  assert.equal(otraOperacion.status, 403);
});

test('si a un asesor lo pasan de aliado, sus gestiones abiertas pasan con él y el alcance cambia de inmediato', async () => {
  const back = await as(ACCESOS);
  const mover = await back.patch(`/api/users/${asesorAbai.id}`, { entidad_call_id: emtelco });
  assert.equal(mover.status, 200, JSON.stringify(mover.body));
  try {
    // Con el mismo token: la gestión que tenía ahora es de Emtelco.
    const suya = await asesorAbai.get(`/api/search/solicitudes/${deAbai}`);
    assert.equal(suya.status, 200);
    assert.equal(suya.body.solicitud.entidad_call_id, emtelco);
    assert.equal(suya.body.solicitud.assigned_agent_id, asesorAbai.id);
    // El Supervisor de Emtelco ya la ve; el de la entidad general, también.
    assert.equal((await (await as('supCallTigo')).get(`/api/search/solicitudes/${deAbai}`)).status, 200);
    assert.equal((await (await as('supCallGeneral')).get(`/api/search/solicitudes/${deAbai}`)).status, 200);
  } finally {
    const volver = await back.patch(`/api/users/${asesorAbai.id}`, { entidad_call_id: abai });
    assert.equal(volver.status, 200);
  }
  assert.equal((await asesorAbai.get(`/api/search/solicitudes/${deAbai}`)).body.solicitud.entidad_call_id, abai);
  assert.equal((await (await as('supCallTigo')).get(`/api/search/solicitudes/${deAbai}`)).status, 404);
});
