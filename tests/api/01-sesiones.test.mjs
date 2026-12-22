// Sesiones y tokens, vistos como los vería un atacante: sin token, con un token
// alterado, con uno que ya no debería servir y probando contraseñas.

import assert from 'node:assert/strict';
import { createHmac } from 'node:crypto';
import { after, test } from 'node:test';

import { ACCESOS, USERS, PASSWORD, as, asesorCallDe, call, cedulaNueva, desactivar, nuevoAsesorCall, sleep } from '../lib/api.mjs';

const creados = [];
after(() => desactivar(ACCESOS, ...creados));

const PROTEGIDAS = [
  ['GET', '/api/auth/me'],
  ['POST', '/api/auth/change-password'],
  ['GET', '/api/users'],
  ['POST', '/api/users'],
  ['PATCH', '/api/users/1'],
  ['POST', '/api/users/1/reset-password'],
  ['POST', '/api/users/emails'],
  ['GET', '/api/permissions'],
  ['PUT', '/api/permissions'],
  ['GET', '/api/permissions/audit'],
  ['GET', '/api/catalogs'],
  ['GET', '/api/catalogs/items?type=TIENDA'],
  ['POST', '/api/catalogs/items'],
  ['PATCH', '/api/catalogs/items/1'],
  ['GET', '/api/form/rules'],
  ['POST', '/api/solicitudes'],
  ['GET', '/api/solicitudes/abierta?tipo_documento_id=1&numero_documento=123456'],
  ['GET', '/api/queue'],
  ['POST', '/api/queue/take-next'],
  ['POST', '/api/queue/1/take'],
  ['GET', '/api/gestion/mine'],
  ['PATCH', '/api/gestion/1'],
  ['POST', '/api/gestion/1/close'],
  ['POST', '/api/gestion/1/devolver'],
  ['POST', '/api/gestion/1/retomar'],
  ['POST', '/api/gestion/1/reopen'],
  ['POST', '/api/gestion/1/heartbeat'],
  ['GET', '/api/gestion/agents-summary'],
  ['GET', '/api/search?q=123456'],
  ['GET', '/api/search/solicitudes/1'],
  ['GET', '/api/reports/dashboard'],
];

test('sin token, ninguna ruta protegida responde', async () => {
  for (const [method, path] of PROTEGIDAS) {
    const res = await call(method, path, method === 'GET' ? {} : { body: {} });
    assert.equal(res.status, 401, `${method} ${path} sin token respondió ${res.status}`);
  }
});

const b64 = (v) => Buffer.from(typeof v === 'string' ? v : JSON.stringify(v)).toString('base64url');

test('un token alterado o firmado por otro no sirve', async () => {
  const asesor = await as('asesorTiendaBogota');
  const [header, payload, firma] = asesor.token.split('.');
  const claims = JSON.parse(Buffer.from(payload, 'base64url').toString());

  // 1. El mismo token, pero diciendo que es Administrador.
  const subido = `${header}.${b64({ ...claims, role: 'ADMINISTRADOR' })}.${firma}`;
  // 2. Sin firma (alg none).
  const sinFirma = `${b64({ alg: 'none', typ: 'JWT' })}.${b64({ ...claims, role: 'ADMINISTRADOR' })}.`;
  // 3. Firmado con una llave que no es la del servidor.
  const cuerpo = `${b64({ alg: 'HS256', typ: 'JWT' })}.${b64({ ...claims, role: 'ADMINISTRADOR' })}`;
  const otraLlave = `${cuerpo}.${createHmac('sha256', 'llave-de-un-atacante-000000000000').update(cuerpo).digest('base64url')}`;
  // 4. Con otro algoritmo.
  const hs512 = `${b64({ alg: 'HS512', typ: 'JWT' })}.${payload}`;
  const otroAlg = `${hs512}.${createHmac('sha512', 'x').update(hs512).digest('base64url')}`;

  for (const [nombre, token] of Object.entries({ subido, sinFirma, otraLlave, otroAlg, basura: 'abc.def.ghi', vacio: '' })) {
    for (const path of ['/api/users', '/api/permissions', '/api/queue', '/api/reports/dashboard', '/api/catalogs']) {
      const res = await call('GET', path, { token: token || undefined, headers: token ? {} : { Authorization: 'Bearer ' } });
      assert.equal(res.status, 401, `token ${nombre} en ${path} respondió ${res.status}`);
    }
  }
});

test('la verificación en dos pasos se retiró: todos ingresan en un solo paso y sus rutas ya no existen', async () => {
  // Quienes antes debían dar el código de su app reciben la sesión de una vez.
  for (const quien of ['admin', 'lider', 'back']) {
    const res = await call('POST', '/api/auth/login', { body: { username: USERS[quien], password: PASSWORD } });
    assert.equal(res.status, 200, `ingreso de ${quien}`);
    assert.ok(res.body.access_token, `${quien} recibe el token de acceso con solo la contraseña`);
    assert.equal(res.body.mfa_required, undefined);
    assert.equal(res.body.mfa, undefined);
    assert.equal(res.body.backup_codes, undefined);
    assert.match(res.headers.get('set-cookie') || '', /^tt_refresh=/);
    await call('POST', '/api/auth/logout', { headers: { Cookie: (res.headers.get('set-cookie') || '').split(';')[0] } });
  }
  const admin = await as('admin');
  for (const [method, path] of [
    ['POST', '/api/auth/mfa/verify'],
    ['POST', '/api/auth/mfa/enroll'],
    ['GET', '/api/mfa/settings'],
    ['PUT', '/api/mfa/roles'],
    ['GET', '/api/mfa/users'],
    ['POST', '/api/mfa/exclusions'],
    ['POST', `/api/mfa/users/${admin.user.id}/reset`],
    ['GET', '/api/mfa/audit'],
  ]) {
    const res = await call(method, path, { token: admin.token, body: method === 'GET' ? undefined : {} });
    assert.equal(res.status, 404, `${method} ${path} respondió ${res.status}`);
  }
});

test('la cookie de sesión no la puede leer JavaScript ni viaja a otros sitios', async () => {
  const nuevo = await nuevoAsesorCall();
  creados.push(nuevo.id);
  const res = await call('POST', '/api/auth/login', { body: { username: nuevo.username, password: nuevo.password } });
  const cookie = res.headers.get('set-cookie') || '';
  assert.match(cookie, /HttpOnly/i);
  assert.match(cookie, /SameSite=Strict/i);
  assert.match(cookie, /Path=\/api\/auth/i);
  assert.equal(JSON.stringify(res.body).includes(cookie.split(';')[0].split('=')[1]), false, 'la cookie no va en el cuerpo');
});

test('renovar la sesión exige la cabecera propia de la interfaz (anti CSRF)', async () => {
  const nuevo = await nuevoAsesorCall();
  creados.push(nuevo.id);
  const sinCabecera = await call('POST', '/api/auth/refresh', { headers: { Cookie: nuevo.cookie, 'X-TT-Client': '' } });
  assert.equal(sinCabecera.status, 401);
  const sinCookie = await call('POST', '/api/auth/refresh');
  assert.equal(sinCookie.status, 401);
});

/** Espera hasta que la ruta responda 401, como mucho el tiempo indicado. */
async function dejaDeServir(path, token, maxMs = 15000) {
  const start = Date.now();
  for (;;) {
    const res = await call('GET', path, { token });
    if (res.status === 401) return Date.now() - start;
    if (Date.now() - start > maxMs) return -1;
    await sleep(500);
  }
}

test('al cerrar sesión el token deja de servir, sin esperar a que venza', async () => {
  const nuevo = await nuevoAsesorCall();
  creados.push(nuevo.id);
  assert.equal((await nuevo.get('/api/auth/me')).status, 200);
  assert.equal((await nuevo.get('/api/queue')).status, 200);
  const salida = await call('POST', '/api/auth/logout', { headers: { Cookie: nuevo.cookie } });
  assert.equal(salida.status, 204);
  assert.equal((await nuevo.get('/api/auth/me')).status, 401, 'el gateway lo rechaza de inmediato');
  for (const path of ['/api/queue', '/api/catalogs', '/api/search?q=123456']) {
    assert.notEqual(await dejaDeServir(path, nuevo.token), -1, `${path} siguió aceptando un token con la sesión cerrada`);
  }
  const renovar = await call('POST', '/api/auth/refresh', { headers: { Cookie: nuevo.cookie } });
  assert.equal(renovar.status, 401, 'la sesión cerrada no se puede renovar');
});

test('a un usuario desactivado el token le deja de servir', async () => {
  const nuevo = await nuevoAsesorCall();
  assert.equal((await nuevo.get('/api/queue')).status, 200);
  await desactivar(ACCESOS, nuevo.id);
  assert.equal((await nuevo.get('/api/auth/me')).status, 401);
  assert.notEqual(await dejaDeServir('/api/queue', nuevo.token), -1, 'la cola siguió atendiendo a un usuario desactivado');
  const ingreso = await call('POST', '/api/auth/login', { body: { username: nuevo.username, password: nuevo.password } });
  assert.equal(ingreso.status, 403);
  assert.equal(ingreso.body.error.code, 'user_inactive');
});

test('restablecer la contraseña cierra las sesiones abiertas del usuario', async () => {
  const nuevo = await nuevoAsesorCall();
  creados.push(nuevo.id);
  const accesos = await as(ACCESOS);
  const reset = await accesos.post(`/api/users/${nuevo.id}/reset-password`);
  assert.equal(reset.status, 200);
  assert.equal((await nuevo.get('/api/auth/me')).status, 401);
  assert.notEqual(await dejaDeServir('/api/gestion/mine', nuevo.token), -1);
});

test('con la contraseña temporal no se puede usar ningún módulo', async () => {
  const accesos = await as(ACCESOS);
  const cuerpo = await asesorCallDe('TIGO');
  const { username } = cuerpo;
  const creado = await accesos.post('/api/users', cuerpo);
  assert.equal(creado.status, 201);
  creados.push(creado.body.user.id);
  const ingreso = await call('POST', '/api/auth/login', { body: { username, password: creado.body.temporary_password } });
  assert.equal(ingreso.status, 200);
  for (const path of ['/api/queue', '/api/search?q=123456', '/api/catalogs']) {
    const res = await call('GET', path, { token: ingreso.body.access_token });
    assert.equal(res.status, 403, path);
    assert.equal(res.body.error.code, 'password_change_required');
  }
});

test('fuerza bruta: la cuenta se bloquea y una cédula que no existe responde igual', async () => {
  const real = await nuevoAsesorCall();
  creados.push(real.id);
  const fantasma = cedulaNueva();

  const intentos = async (username) => {
    const vistos = [];
    for (let i = 0; i < 6; i++) {
      const res = await call('POST', '/api/auth/login', { body: { username, password: `Errada${i}xyz` } });
      vistos.push(`${res.status} ${res.body?.error?.code} ${res.body?.error?.message}`);
    }
    return vistos;
  };
  const conCuenta = await intentos(real.username);
  const sinCuenta = await intentos(fantasma);

  assert.match(conCuenta[3], /^401 invalid_credentials/);
  assert.match(conCuenta[4], /^423 account_locked/, 'el quinto intento errado bloquea la cuenta');
  assert.match(conCuenta[5], /^423 account_locked/);
  // Quien prueba cédulas no puede saber cuáles existen: las respuestas son las mismas.
  assert.deepEqual(sinCuenta, conCuenta);

  const conLaCorrecta = await call('POST', '/api/auth/login', { body: { username: real.username, password: real.password } });
  assert.equal(conLaCorrecta.status, 423, 'bloqueada, ni la contraseña correcta entra');
});

test('el ingreso no dice si falló la cédula o la contraseña', async () => {
  const a = await call('POST', '/api/auth/login', { body: { username: cedulaNueva(), password: 'NoImporta123' } });
  const b = await call('POST', '/api/auth/login', { body: { username: 'no-es-cedula', password: 'NoImporta123' } });
  assert.equal(a.status, 401);
  assert.equal(b.status, 401);
  assert.deepEqual(a.body, b.body);
});
