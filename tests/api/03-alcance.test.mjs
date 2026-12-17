// Alcance de datos: nadie ve ni toca lo de otra entidad o de otra regional,
// aunque conozca el identificador y llame directo a la API.

import assert from 'node:assert/strict';
import { before, test } from 'node:test';

import { as, byCode, catalogs, createSolicitud } from '../lib/api.mjs';

let cat;
let tigo;
let coltel;
let deTigo;
let deColtel;

before(async () => {
  cat = await catalogs();
  tigo = byCode(cat.OPERACION, 'TIGO').id;
  coltel = byCode(cat.OPERACION, 'COLTEL').id;
  deTigo = await createSolicitud({ userKey: 'asesorTiendaBogota', operacion: 'TIGO', nombre: 'Alcance Entidad Tigo' });
  deColtel = await createSolicitud({ userKey: 'asesorTiendaBogota', operacion: 'COLTEL', nombre: 'Alcance Entidad Coltel' });
});

test('un asesor de call no ve ni toma solicitudes de otra entidad', async () => {
  const asesor = await as('asesorCallColtel');
  assert.equal(asesor.user.entidad_id, coltel);

  const cola = await asesor.get('/api/queue');
  assert.equal(cola.status, 200);
  assert.equal(cola.body.entidad_id, coltel);
  assert.ok(cola.body.items.length > 0);
  for (const s of cola.body.items) assert.equal(s.operacion_id, coltel, `la cola de Coltel trae la solicitud ${s.id} de otra entidad`);

  const ajena = `/api/search/solicitudes/${deTigo}`;
  const inexistente = '/api/search/solicitudes/999999999';
  const a = await asesor.get(ajena);
  const b = await asesor.get(inexistente);
  assert.equal(a.status, 404);
  // Igual que una que no existe: ni siquiera confirma que el identificador es real.
  assert.deepEqual(a.body, b.body);

  for (const [method, path, body] of [
    ['post', `/api/queue/${deTigo}/take`],
    ['post', `/api/gestion/${deTigo}/retomar`],
    ['post', `/api/gestion/${deTigo}/reopen`, { observacion: 'Intento desde otra entidad' }],
  ]) {
    const res = await asesor[method](path, body);
    assert.equal(res.status, 404, `${path} respondió ${res.status}`);
  }
  for (const q of [`q=${deTigo}&by=id`, 'q=ALCANCE ENTIDAD TIGO&by=nombre']) {
    const res = await asesor.get(`/api/search?${q}`);
    assert.equal(res.status, 200);
    assert.equal(res.body.items.some((s) => s.id === deTigo), false, 'la búsqueda trajo una solicitud de otra entidad');
    for (const s of res.body.items) assert.equal(s.operacion_id, coltel);
  }
  // La suya sí la encuentra.
  const propia = await asesor.get(`/api/search?q=${deColtel}&by=id`);
  assert.equal(propia.body.items.length, 1);
});

test('un rol de tienda no ve solicitudes de otra regional', async () => {
  const bogota = await as('asesorTiendaBogota');
  const medellin = await as('asesorTiendaMedellin');
  assert.notEqual(bogota.user.regional_id, medellin.user.regional_id, 'los usuarios de prueba están en regionales distintas');

  const detalle = await medellin.get(`/api/search/solicitudes/${deTigo}`);
  assert.equal(detalle.status, 404);
  const busqueda = await medellin.get(`/api/search?q=${deTigo}&by=id`);
  assert.equal(busqueda.body.items.length, 0);
  const porNombre = await medellin.get('/api/search?q=ALCANCE ENTIDAD&by=nombre');
  for (const s of porNombre.body.items) assert.equal(s.regional_id, medellin.user.regional_id);

  // Quien la registró y el supervisor de esa regional sí la consultan, en solo lectura.
  for (const quien of [bogota, await as('supTiendaBogota')]) {
    const res = await quien.get(`/api/search/solicitudes/${deTigo}`);
    assert.equal(res.status, 200);
    assert.equal(res.body.solicitud.datos_ocultos, true);
  }
});

test('el Supervisor Call solo recibe informes de su entidad', async () => {
  const sup = await as('supCallColtel');
  const propio = await sup.get('/api/reports/dashboard?range=7d');
  assert.equal(propio.status, 200);
  assert.equal(propio.body.entidad_id, coltel);
  assert.equal(propio.body.entidad_fija, true);
  assert.deepEqual(propio.body.cola_por_entidad.map((c) => c.entidad_id), [coltel]);
  for (const a of propio.body.agentes) {
    if (a.entidad_id !== null) assert.equal(a.entidad_id, coltel, `el informe de Coltel trae al asesor ${a.agent_id} de otra entidad`);
  }

  const ajeno = await sup.get(`/api/reports/dashboard?range=7d&entidad=${tigo}`);
  assert.equal(ajeno.status, 403);
  assert.equal(ajeno.body.error.code, 'forbidden_scope');

  // La copia en memoria es por alcance: al otro supervisor le llega la de su entidad.
  const otro = await (await as('supCallTigo')).get('/api/reports/dashboard?range=7d');
  assert.equal(otro.body.entidad_id, tigo);
  assert.notEqual(otro.headers.get('etag'), propio.headers.get('etag'));
  // Y el Líder, sin filtro, recibe el de todas.
  const lider = await (await as('lider')).get('/api/reports/dashboard?range=7d');
  assert.equal(lider.body.entidad_id, null);
  // Cada copia se calcula en su momento (la del Líder puede tener hasta un
  // minuto), así que no se exige la suma exacta: basta con que abarque más que
  // la de cualquier entidad sola.
  const mayor = Math.max(propio.body.general.creadas_en_rango, otro.body.general.creadas_en_rango);
  assert.ok(lider.body.general.creadas_en_rango >= mayor, `Líder ${lider.body.general.creadas_en_rango}, entidad ${mayor}`);
});

test('el Supervisor Tienda solo recibe informes de su regional', async () => {
  // Para que haya algo que dejar por fuera aunque la base esté recién creada,
  // se registra una solicitud en una tienda de otra regional.
  await createSolicitud({ userKey: 'asesorTiendaMedellin' });
  const sup = await as('supTiendaBogota');
  const res = await sup.get('/api/reports/dashboard?range=30d');
  assert.equal(res.status, 200);
  const alcance = res.body.regional_scope_id ?? res.body.tienda_scope_id;
  assert.ok(alcance, 'el informe dice a qué alcance está limitado');
  const tiendas = new Map(cat.TIENDA.map((t) => [t.id, t.parent_id]));
  for (const t of res.body.tiendas) {
    assert.equal(tiendas.get(t.tienda_id) ?? sup.user.regional_id, sup.user.regional_id, `trae la tienda ${t.tienda} de otra regional`);
  }
  const lider = await (await as('lider')).get('/api/reports/dashboard?range=30d');
  assert.ok(lider.body.tiendas.length > res.body.tiendas.length, 'el Líder ve más tiendas que un supervisor de una regional');
  // La cifra general sale solo de sus tiendas: coincide con la suma de sus
  // filas. Se compara dentro de la misma copia, porque la del Líder se calcula
  // en otro momento y puede tener hasta un minuto.
  const deSusTiendas = res.body.tiendas.reduce((n, t) => n + t.creadas, 0);
  assert.equal(res.body.general.creadas_en_rango, deSusTiendas, 'el total general cuenta solicitudes de fuera de su regional');
});

test('la lista de usuarios completa solo la ven quienes administran los accesos', async () => {
  const operativos = ['SUPERVISOR_CALL', 'SUPERVISOR_TIENDA', 'ASESOR_CALL', 'ASESOR_TIENDA'];
  // El Supervisor Tienda y los asesores no listan usuarios, ni los de su alcance.
  for (const quien of ['supTiendaBogota', 'asesorCallTigo', 'asesorTiendaBogota']) {
    const s = await as(quien);
    for (const filtro of ['page_size=100', 'role=ASESOR_CALL', `entidad=${tigo}`, 'q=asesor']) {
      const res = await s.get(`/api/users?${filtro}`);
      assert.equal(res.status, 403, `${quien} listó usuarios con ${filtro}`);
      assert.equal(res.body.users, undefined);
    }
  }
  // El Supervisor Call solo ve a los Asesores Call de su entidad de Call
  // Center y de su operación, pida el filtro que pida.
  for (const quien of ['supCallTigo', 'supCallColtel']) {
    const s = await as(quien);
    const otraOperacion = s.user.entidad_id === tigo ? coltel : tigo;
    const otraEntidad = cat.ENTIDAD.find((e) => !e.alcance_general && e.id !== s.user.entidad_call_id).id;
    for (const filtro of ['page_size=100', 'role=SUPERVISOR_CALL', 'role=ASESOR_TIENDA', `entidad=${otraOperacion}`, `entidad_call=${otraEntidad}`, 'estado=inactivos', 'q=asesor']) {
      const res = await s.get(`/api/users?${filtro}`);
      assert.equal(res.status, 200, `${quien} ${filtro}: ${res.status}`);
      for (const u of res.body.users) {
        assert.equal(u.role, 'ASESOR_CALL', `${quien} ve a un ${u.role} con ${filtro}`);
        assert.equal(u.entidad_call_id, s.user.entidad_call_id, `${quien} ve a ${u.username}, de otra entidad, con ${filtro}`);
        assert.equal(u.entidad_id, s.user.entidad_id, `${quien} ve a ${u.username}, de otra operación, con ${filtro}`);
      }
    }
    const propios = await s.get('/api/users?page_size=100');
    assert.ok(propios.body.users.length > 0, `${quien} ve a los asesores de su entidad`);
  }
  // El Líder y el Back de Accesos ven a supervisores y asesores de todas las
  // entidades y regionales, y a nadie que administre usuarios.
  for (const quien of ['lider', 'back']) {
    const s = await as(quien);
    const entidades = new Set();
    const regionales = new Set();
    for (const filtro of [`entidad=${tigo}`, `entidad=${coltel}`, 'role=ASESOR_TIENDA', 'role=SUPERVISOR_TIENDA']) {
      const res = await s.get(`/api/users?page_size=100&${filtro}`);
      assert.equal(res.status, 200, `${quien} ${filtro}: ${res.status}`);
      assert.ok(res.body.users.length > 0, `${quien} no ve usuarios con ${filtro}`);
      for (const u of res.body.users) {
        assert.ok(operativos.includes(u.role), `${quien} ve a un ${u.role}`);
        if (u.entidad_id != null) entidades.add(u.entidad_id);
        if (u.regional_id != null) regionales.add(u.regional_id);
      }
    }
    assert.ok(entidades.has(tigo) && entidades.has(coltel), `${quien} ve las dos entidades`);
    assert.ok(regionales.size > 1, `${quien} ve más de una regional`);
  }
});

test('el resumen por asesor es el de la entidad de quien lo consulta', async () => {
  const deTigoRes = await (await as('asesorCallTigo')).get('/api/gestion/agents-summary');
  const deColtelRes = await (await as('asesorCallColtel')).get('/api/gestion/agents-summary');
  for (const a of deTigoRes.body.agentes) if (a.entidad_id !== null) assert.equal(a.entidad_id, tigo);
  for (const a of deColtelRes.body.agentes) if (a.entidad_id !== null) assert.equal(a.entidad_id, coltel);
  assert.notEqual(deTigoRes.headers.get('etag'), deColtelRes.headers.get('etag'));
});
