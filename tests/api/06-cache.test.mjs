// Caché y respuestas 304: lo que no cambió no se vuelve a calcular ni a enviar,
// y la copia en memoria nunca cruza de un alcance a otro.

import assert from 'node:assert/strict';
import { test } from 'node:test';

import { as, sleep } from '../lib/api.mjs';

async function revalida(s, path, politica) {
  const primera = await s.get(path);
  assert.equal(primera.status, 200, `${path}: ${primera.status}`);
  const etag = primera.headers.get('etag');
  assert.ok(etag, `${path} no trae ETag`);
  assert.match(primera.headers.get('cache-control'), politica, `${path}: ${primera.headers.get('cache-control')}`);
  const segunda = await s.get(path, undefined, { headers: { 'If-None-Match': etag } });
  return { primera, segunda, etag };
}

test('catálogos y reglas del formulario: ETag y 304', async () => {
  const s = await as('asesorTiendaBogota');
  for (const path of ['/api/catalogs', '/api/form/rules']) {
    const { segunda, etag } = await revalida(s, path, /private, no-cache/);
    assert.equal(segunda.status, 304, `${path} con If-None-Match respondió ${segunda.status}`);
    assert.equal(segunda.bytes, 0, 'un 304 no lleva cuerpo');
    assert.equal(segunda.headers.get('etag'), etag);
    // Con una versión vieja, o la del borde comprimido (W/), responde lo que toca.
    assert.equal((await s.get(path, undefined, { headers: { 'If-None-Match': '"otra-version"' } })).status, 200);
    assert.equal((await s.get(path, undefined, { headers: { 'If-None-Match': `"x", ${etag.replace('W/', '')}` } })).status, 304);
  }
  // Sin sesión, ni siquiera un 304.
  const sinSesion = await fetch(`${process.env.E2E_URL || 'http://localhost:8080'}/api/catalogs`, { headers: { 'If-None-Match': '*' } });
  assert.equal(sinSesion.status, 401);
});

test('la cola responde 304 mientras no cambie, sin guardarse en el navegador', async () => {
  const s = await as('asesorCallColtel');
  let ultimo;
  // Otra prueba pudo mover la cola justo en medio: se reintenta un par de veces.
  for (let i = 0; i < 3; i++) {
    ultimo = await revalida(s, '/api/queue', /no-store/);
    if (ultimo.segunda.status === 304) break;
  }
  assert.equal(ultimo.segunda.status, 304);
  assert.equal(ultimo.segunda.bytes, 0);
  const resumen = await revalida(s, '/api/gestion/agents-summary', /no-store/);
  assert.equal(resumen.segunda.status, 304);
  // "Mis gestiones" se consulta cada 30 segundos: tampoco se vuelve a enviar si no cambió.
  const mias = await revalida(s, '/api/gestion/mine', /no-store/);
  assert.equal(mias.segunda.status, 304);
  assert.equal(mias.segunda.bytes, 0);
});

test('el informe sale de memoria: no se recalcula en cada clic', async () => {
  const s = await as('supCallColtel');
  const { primera, segunda } = await revalida(s, '/api/reports/dashboard?range=30d', /no-store/);
  assert.equal(segunda.status, 304);
  const veces = [];
  for (let i = 0; i < 10; i++) veces.push(await s.get('/api/reports/dashboard?range=30d'));
  for (const res of veces) {
    assert.equal(res.status, 200);
    assert.equal(res.body.generado_en, primera.body.generado_en, 'diez clics seguidos reciben la misma copia');
  }
  const mediana = veces.map((r) => r.ms).sort((a, b) => a - b)[5];
  assert.ok(mediana < 100, `el informe en memoria tardó ${Math.round(mediana)} ms`);
});

test('la copia en memoria es por alcance y por rango', async () => {
  const coltel = await (await as('supCallColtel')).get('/api/reports/dashboard?range=7d');
  const tigo = await (await as('supCallTigo')).get('/api/reports/dashboard?range=7d');
  const lider = await (await as('lider')).get('/api/reports/dashboard?range=7d');
  const tienda = await (await as('supTiendaBogota')).get('/api/reports/dashboard?range=7d');
  const etags = new Set([coltel, tigo, lider, tienda].map((r) => r.headers.get('etag')));
  assert.equal(etags.size, 4, 'cada alcance tiene su propia copia');
  assert.notEqual(coltel.body.entidad_id, tigo.body.entidad_id);
  assert.equal(lider.body.entidad_id, null);
  assert.ok(tienda.body.regional_scope_id || tienda.body.tienda_scope_id);

  // El ETag del informe de otro no le sirve a nadie para recibir un 304 ajeno.
  const s = await as('supCallTigo');
  const conEtagAjeno = await s.get('/api/reports/dashboard?range=7d', undefined, { headers: { 'If-None-Match': coltel.headers.get('etag') } });
  assert.equal(conEtagAjeno.status, 200);
  assert.equal(conEtagAjeno.body.entidad_id, tigo.body.entidad_id);

  const hoy = await s.get('/api/reports/dashboard?range=today');
  assert.notEqual(hoy.headers.get('etag'), tigo.headers.get('etag'));
  assert.equal(hoy.body.range, 'today');
});

test('lo que alguien acaba de hacer se ve de inmediato en su cola', async () => {
  // La caché de la cola se vacía con cada cambio: no muestra una solicitud ya tomada.
  const s = await as('asesorCallColtel');
  const antes = await s.get('/api/queue');
  const primera = antes.body.items[0];
  const tomada = await s.post(`/api/queue/${primera.id}/take`);
  assert.equal(tomada.status, 200, JSON.stringify(tomada.body));
  try {
    const despues = await s.get('/api/queue');
    assert.equal(despues.body.items.some((x) => x.id === primera.id), false, 'la cola todavía muestra la solicitud que acabo de tomar');
    assert.equal(despues.body.total_pendientes, antes.body.total_pendientes - 1);
  } finally {
    const devuelta = await s.post(`/api/gestion/${primera.id}/devolver`, { observacion: 'Fin de la prueba de caché' });
    assert.equal(devuelta.status, 200);
  }
  await sleep(50);
  const alFinal = await s.get('/api/queue');
  assert.equal(alFinal.body.items[0].id, primera.id, 'al devolverla recupera su lugar: sigue siendo la más antigua');
});
