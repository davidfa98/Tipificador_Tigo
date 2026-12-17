// Autogestión de la contraseña desde el ingreso, vista por fuera: pedir el
// enlace responde siempre lo mismo (no sirve para adivinar usuarios) y un
// enlace inventado no cambia nada. El ciclo completo con el correo (un solo
// uso, vencimiento, desbloqueo, verificación en dos pasos, cierre de sesiones
// y límites) está en las pruebas del servicio:
// services/gateway-auth-service/clave_autogestion_integration_test.go.

import assert from 'node:assert/strict';
import { randomBytes } from 'node:crypto';
import { after, before, test } from 'node:test';

import { ACCESOS, BASE, USERS, call, cedulaNueva, desactivar, forgetSessions, login, nuevoAsesorCall } from '../lib/api.mjs';

const PEDIR = '/api/auth/password/forgot';
const VALIDAR = '/api/auth/password/reset/validate';
const CAMBIAR = '/api/auth/password/reset';

let conCorreo;
before(async () => {
  // Los usuarios de prueba no tienen correo; el que crea la prueba sí.
  conCorreo = await nuevoAsesorCall('TIGO');
});
after(() => desactivar(ACCESOS, conCorreo.id));

test('pedir el enlace responde igual para una cédula con correo, una sin correo y una que no existe', async () => {
  const respuestas = [];
  for (const cedula of [conCorreo.username, USERS.asesorTiendaBogota, cedulaNueva(), USERS.admin]) {
    const res = await call('POST', PEDIR, { body: { cedula } });
    assert.equal(res.status, 200, `${cedula}: ${res.status}`);
    assert.deepEqual(Object.keys(res.body), ['message'], 'la respuesta solo trae el mensaje');
    assert.equal(res.headers.get('set-cookie'), null, 'pedir el enlace no abre sesión');
    respuestas.push(JSON.stringify(res.body));
  }
  assert.equal(new Set(respuestas).size, 1, 'la respuesta distingue una cédula de otra');
  const mensaje = JSON.parse(respuestas[0]).message;
  assert.match(mensaje, /^Si la cédula tiene un correo registrado, te llegará un enlace/);
  assert.match(mensaje, /15 minutos/);
  assert.match(mensaje, /mesa de ayuda/, 'quien no tiene correo sabe a dónde acudir');
  // El mensaje no repite la cédula ni dice nada de la cuenta.
  for (const dato of [conCorreo.username, conCorreo.email, 'Usuario De Prueba']) assert.equal(mensaje.includes(dato), false);
});

test('pasado el límite de solicitudes la respuesta sigue siendo la misma', async () => {
  // El límite (3 por hora por cédula y por dirección) corta el envío, no la
  // respuesta: si cambiara, serviría para saber qué cédulas existen.
  const primera = await call('POST', PEDIR, { body: { cedula: conCorreo.username } });
  for (let i = 0; i < 5; i++) {
    const res = await call('POST', PEDIR, { body: { cedula: conCorreo.username } });
    assert.equal(res.status, 200);
    assert.deepEqual(res.body, primera.body);
  }
  // Pedir enlaces no bloquea ni cambia la cuenta: su dueño entra como siempre.
  forgetSessions();
  const sesion = await login(conCorreo.username, conCorreo.password);
  assert.ok(sesion.token);
});

test('una petición que no viene de la interfaz se rechaza', async () => {
  // Un formulario de otra página web no puede poner la cabecera X-TT-Client.
  for (const [ruta, body] of [
    [PEDIR, { cedula: conCorreo.username }],
    [VALIDAR, { token: randomBytes(32).toString('base64url') }],
    [CAMBIAR, { token: randomBytes(32).toString('base64url'), new_password: 'ClaveNueva2026x' }],
  ]) {
    const res = await fetch(BASE + ruta, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
    assert.equal(res.status, 400, `${ruta}: ${res.status}`);
    assert.equal((await res.json()).error.code, 'invalid_request');
  }
});

test('una cédula mal escrita o un cuerpo con campos de más no llega a la base', async () => {
  for (const cedula of ['', '12ab', '123', "1' OR '1'='1", '1000000001; DROP TABLE users;--', '9'.repeat(40)]) {
    const res = await call('POST', PEDIR, { body: { cedula } });
    assert.equal(res.status, 422, `cédula ${JSON.stringify(cedula)}: ${res.status}`);
    assert.deepEqual(Object.keys(res.body.error.fields), ['cedula']);
  }
  for (const body of [{ cedula: USERS.admin, email: 'otro@correo.com' }, { cedula: USERS.admin, user_id: 1 }, { cedula: 1000000001 }]) {
    const res = await call('POST', PEDIR, { body });
    assert.equal(res.status, 400, `${JSON.stringify(body)}: ${res.status}`);
  }
  // Tampoco se puede indicar a qué correo enviar el enlace: va solo al registrado.
  const res = await call('POST', CAMBIAR, { body: { token: randomBytes(32).toString('base64url'), new_password: 'ClaveNueva2026x', username: USERS.admin } });
  assert.equal(res.status, 400);
});

test('un enlace inventado no sirve, no cambia la contraseña y la respuesta no da pistas', async () => {
  const respuestas = new Set();
  for (const token of [randomBytes(32).toString('base64url'), randomBytes(32).toString('hex'), 'abc', '', "x' OR '1'='1' --" + 'a'.repeat(20), 'a'.repeat(400)]) {
    const validar = await call('POST', VALIDAR, { body: { token } });
    assert.equal(validar.status, 400, `validar ${token.slice(0, 12)}: ${validar.status}`);
    assert.equal(validar.body.error.code, 'invalid_reset_token');
    const cambiar = await call('POST', CAMBIAR, { body: { token, new_password: 'ClaveNueva2026x', code: '123456' } });
    assert.equal(cambiar.status, 400, `cambiar ${token.slice(0, 12)}: ${cambiar.status}`);
    assert.equal(cambiar.body.error.code, 'invalid_reset_token');
    assert.equal(cambiar.headers.get('set-cookie'), null);
    respuestas.add(JSON.stringify(validar.body)).add(JSON.stringify(cambiar.body));
  }
  assert.equal(respuestas.size, 1, 'todas las respuestas a un enlace que no sirve son idénticas');
  // La contraseña de siempre sigue sirviendo y la sesión abierta sigue viva.
  assert.equal((await call('GET', '/api/auth/me', { token: conCorreo.token })).status, 200);
  forgetSessions();
  assert.ok((await login(conCorreo.username, conCorreo.password)).token);
});
