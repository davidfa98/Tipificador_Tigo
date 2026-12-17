// Datos personales (cédula y teléfonos del cliente): completos solo para el
// asesor que tiene tomada la solicitud. En todo lo demás, ocultos, y nunca en
// un mensaje de error.

import assert from 'node:assert/strict';
import { after, before, test } from 'node:test';

import { ACCESOS, USERS, as, byCode, call, catalogs, createSolicitud, desactivar, nuevoAsesorCall, uniqueDocument } from '../lib/api.mjs';

const DOCUMENTO = uniqueDocument();
const TELEFONO = '3001234567';
const QR = '3109876543';
let id;
let cat;
let gestor;

before(async () => {
  cat = await catalogs();
  id = await createSolicitud({ userKey: 'asesorTiendaBogota', operacion: 'TIGO', documento: DOCUMENTO, nombre: 'Persona Con Datos Reservados' });
  gestor = await nuevoAsesorCall('TIGO');
});
after(() => desactivar(ACCESOS, gestor.id));

/** Falla si el texto trae la cédula o un teléfono completos. */
function sinDatosCompletos(texto, donde) {
  for (const dato of [DOCUMENTO, TELEFONO, QR]) {
    assert.equal(texto.includes(dato), false, `${donde} deja ver el dato completo ${dato.slice(0, 3)}…`);
  }
}

function oculta(s, donde) {
  assert.equal(s.datos_ocultos, true, `${donde}: datos_ocultos`);
  for (const campo of ['numero_documento', 'numero_contacto_1', 'numero_qr']) {
    assert.match(s[campo], /^\*+\d{3}$/, `${donde}: ${campo} = ${s[campo]}`);
  }
  assert.notEqual(s.nombre_cliente, 'PERSONA CON DATOS RESERVADOS', `${donde}: el nombre va parcial`);
}

test('quien registra la solicitud la recibe con los datos ocultos', async () => {
  const tienda = await as('asesorTiendaBogota');
  const res = await tienda.get(`/api/search/solicitudes/${id}`);
  assert.equal(res.status, 200);
  oculta(res.body.solicitud, 'detalle para la tienda');
  sinDatosCompletos(JSON.stringify(res.body), 'el detalle para la tienda');
});

test('la búsqueda y el detalle van ocultos para todos los roles, también para el Administrador', async () => {
  for (const rol of ['admin', 'lider', 'supCallTigo', 'supTiendaBogota', 'asesorCallTigo', 'asesorTiendaBogota']) {
    const s = await as(rol);
    for (const path of [`/api/search?q=${DOCUMENTO}&by=documento`, `/api/search?q=${DOCUMENTO}`, `/api/search?q=${id}&by=id`, `/api/search/solicitudes/${id}`]) {
      const res = await s.get(path);
      assert.equal(res.status, 200, `${rol} ${path}: ${res.status}`);
      const lista = res.body.items || [res.body.solicitud];
      assert.equal(lista.length, 1, `${rol} ${path} trajo ${lista.length}`);
      oculta(lista[0], `${rol} ${path}`);
      sinDatosCompletos(JSON.stringify(res.body), `${rol} ${path}`);
    }
  }
});

test('la cola y las solicitudes por retomar van ocultas', async () => {
  const asesor = await as('asesorCallTigo');
  const cola = await asesor.get('/api/queue');
  assert.ok(cola.body.items.length > 0);
  for (const s of cola.body.items) {
    assert.equal(s.datos_ocultos, true);
    assert.match(s.numero_documento, /^\*+.{3}$/);
    assert.match(s.numero_contacto_1, /^\*+\d{3}$/);
  }
  const mias = await asesor.get('/api/gestion/mine');
  for (const s of mias.body.por_retomar) assert.equal(s.datos_ocultos, true);
});

test('los datos completos solo los ve el asesor mientras tiene tomada la solicitud', async () => {
  const tomada = await gestor.post(`/api/queue/${id}/take`);
  assert.equal(tomada.status, 200, JSON.stringify(tomada.body));
  try {
    assert.equal(tomada.body.solicitud.datos_ocultos, false);
    assert.equal(tomada.body.solicitud.numero_documento, DOCUMENTO);
    assert.equal(tomada.body.solicitud.numero_contacto_1, TELEFONO);

    // Otro asesor de la misma entidad, su supervisor y el Administrador siguen sin verlos.
    for (const rol of ['asesorCallTigo', 'supCallTigo', 'admin', 'lider']) {
      const res = await (await as(rol)).get(`/api/search/solicitudes/${id}`);
      oculta(res.body.solicitud, `${rol} mientras otro la gestiona`);
      sinDatosCompletos(JSON.stringify(res.body), `${rol} mientras otro la gestiona`);
    }
    // Y otro asesor no puede quitársela ni escribir en ella.
    const otro = await as('asesorCallTigo');
    assert.equal((await otro.post(`/api/queue/${id}/take`)).status, 409);
    for (const res of [
      await otro.patch(`/api/gestion/${id}`, { observacion: 'Escribo en la gestión de otro' }),
      await otro.post(`/api/gestion/${id}/close`, { resultado_id: cat.RESULTADO_GESTION[0].id, observacion: 'Cierro la gestión de otro' }),
      await otro.post(`/api/gestion/${id}/devolver`, { observacion: 'Devuelvo la gestión de otro' }),
      await otro.post(`/api/gestion/${id}/heartbeat`),
    ]) {
      assert.ok([403, 404, 409].includes(res.status), `otro asesor obtuvo ${res.status} sobre una gestión ajena`);
    }
  } finally {
    const devuelta = await gestor.post(`/api/gestion/${id}/devolver`, { observacion: 'Fin de la prueba de datos reservados' });
    assert.equal(devuelta.status, 200);
  }
  // Al soltarla, vuelve a verla oculta.
  const despues = await gestor.get(`/api/search/solicitudes/${id}`);
  oculta(despues.body.solicitud, 'el asesor después de devolverla');
});

test('los mensajes de error no repiten la cédula ni los teléfonos', async () => {
  const tienda = await as('asesorTiendaBogota');
  const t = cat.TIENDA.find((x) => x.id === tienda.user.tienda_id);
  const base = {
    regional_id: t.parent_id, tienda_id: t.id, operacion_id: byCode(cat.OPERACION, 'TIGO').id,
    producto_id: cat.PRODUCTO[0].id, nombre_cliente: 'Persona Con Datos Reservados',
    tipo_documento_id: byCode(cat.TIPO_DOCUMENTO, 'CC').id, numero_documento: DOCUMENTO,
    numero_contacto_1: TELEFONO, numero_contacto_2: '', numero_qr: QR,
    motivo_escalamiento_id: cat.MOTIVO_ESCALAMIENTO[0].id,
  };
  const repetida = await tienda.post('/api/solicitudes', base);
  assert.equal(repetida.status, 409, 'el cliente ya tiene una solicitud abierta');
  sinDatosCompletos(JSON.stringify(repetida.body), 'el aviso de solicitud repetida');

  const invalida = await tienda.post('/api/solicitudes', { ...base, numero_contacto_2: '123' });
  assert.equal(invalida.status, 422);
  sinDatosCompletos(JSON.stringify(invalida.body), 'el error de validación');

  const abierta = await tienda.get(`/api/solicitudes/abierta?tipo_documento_id=${base.tipo_documento_id}&numero_documento=${DOCUMENTO}`);
  assert.equal(abierta.status, 200);
  sinDatosCompletos(JSON.stringify(abierta.body), 'la consulta de solicitud abierta');
  assert.deepEqual(Object.keys(abierta.body.abierta).sort(), ['created_at', 'estado_gestion', 'id']);
});

test('las listas de usuarios no entregan contraseñas ni secretos', async () => {
  const admin = await as('admin');
  for (const path of ['/api/users?page_size=100', '/api/mfa/users?page_size=100', '/api/auth/me', '/api/permissions/audit', '/api/mfa/audit']) {
    const res = await admin.get(path);
    assert.equal(res.status, 200, path);
    const texto = JSON.stringify(res.body);
    assert.equal(/password_hash|"password"|temporary_password|\$2[aby]\$\d\d\$|mfa_secret|totp_secret|enc:v1:|refresh_token/i.test(texto), false, `${path} trae un campo reservado`);
  }
});

test('todas las respuestas llevan las cabeceras de seguridad, una sola vez', async () => {
  const admin = await as('admin');
  const respuestas = [
    await call('GET', '/api/auth/config'),
    await call('POST', '/api/auth/login', { body: { username: 'x', password: 'x' } }),
    await call('GET', '/api/users'),
    await admin.get('/api/users'),
    await admin.get('/api/queue'),
    await admin.get('/api/catalogs'),
    await admin.get(`/api/search?q=${id}&by=id`),
    await admin.get('/api/reports/dashboard'),
    await admin.get('/api/no-existe'),
  ];
  for (const res of respuestas) {
    assert.equal(res.headers.get('x-content-type-options'), 'nosniff');
    assert.equal(res.headers.get('x-frame-options'), 'DENY');
    assert.equal(res.headers.get('referrer-policy'), 'no-referrer');
    assert.match(res.headers.get('content-security-policy'), /default-src 'none'/);
    assert.equal(res.headers.get('x-powered-by'), null);
    // Lo que va delante (nginx en Docker Compose, el borde de la plataforma en
    // DigitalOcean) puede decir su nombre, pero nunca su versión.
    assert.doesNotMatch(res.headers.get('server') || '', /\d/, 'no anuncia la versión del servidor');
    assert.equal(res.headers.get('access-control-allow-origin'), null, 'la API no se abre a otros sitios');
    assert.match(res.headers.get('cache-control') || '', /no-store|no-cache/);
  }
});

test('la API no acepta peticiones de otros sitios (CORS)', async () => {
  const admin = await as('admin');
  const pre = await call('OPTIONS', '/api/users', { headers: { Origin: 'https://sitio-ajeno.example', 'Access-Control-Request-Method': 'GET', 'Access-Control-Request-Headers': 'authorization' } });
  assert.equal(pre.headers.get('access-control-allow-origin'), null);
  const res = await admin.get('/api/users', undefined, { headers: { Origin: 'https://sitio-ajeno.example' } });
  assert.equal(res.headers.get('access-control-allow-origin'), null);
  assert.equal(res.headers.get('access-control-allow-credentials'), null);
});

test('el token no viaja en la dirección ni queda donde otro lo lea', async () => {
  const admin = await as('admin');
  const porUrl = await call('GET', `/api/users?access_token=${admin.token}&token=${admin.token}`);
  assert.equal(porUrl.status, 401, 'un token en la dirección no abre nada');
  const porCookie = await call('GET', '/api/users', { headers: { Cookie: `access_token=${admin.token}; token=${admin.token}` } });
  assert.equal(porCookie.status, 401);
  assert.equal(USERS.admin.length, 10);
});
