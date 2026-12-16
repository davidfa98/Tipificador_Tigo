// Mesa de ayuda del ingreso: la única ruta que recibe datos sin sesión. Guarda
// el caso y nada más: responde igual exista o no la cédula, no devuelve número
// de caso (le llega a la persona por correo), no cambia ninguna cuenta y solo
// atiende a la interfaz.

import assert from 'node:assert/strict';
import { test } from 'node:test';

import { BASE, USERS, call, login, uniqueDocument } from '../lib/api.mjs';

const RUTA = '/api/mesa-ayuda/casos';
const RECIBIDO = { recibido: true };

// Cada caso con su propio correo: hay tope de avisos por dirección al día.
const caso = (extra = {}) => {
  const cedula = extra.cedula ?? uniqueDocument();
  return {
    motivo: 'OLVIDE_CONTRASENA',
    cedula,
    nombre: 'Persona De Prueba',
    telefono: '3001234567',
    correo: `persona.${cedula}@correo.com`,
    detalle: '',
    ...extra,
  };
};

test('los motivos se leen sin sesión y son las causas comunes de soporte', async () => {
  const res = await call('GET', '/api/mesa-ayuda/motivos');
  assert.equal(res.status, 200);
  assert.deepEqual(
    res.body.motivos.map((m) => m.code),
    ['OLVIDE_CONTRASENA', 'USUARIO_BLOQUEADO', 'CODIGO_DOS_PASOS', 'ERROR_APLICACION', 'OTRO'],
  );
  for (const m of res.body.motivos) assert.ok(m.label, `el motivo ${m.code} trae su texto`);
  assert.ok(res.body.detalle_min > 0 && res.body.detalle_max >= res.body.detalle_min);
});

test('responde igual para una cédula con cuenta y para una que no existe', async () => {
  const conCuenta = await call('POST', RUTA, { body: caso({ cedula: USERS.asesorCallTigo }) });
  const sinCuenta = await call('POST', RUTA, { body: caso() });
  for (const res of [conCuenta, sinCuenta]) {
    assert.equal(res.status, 201);
    // Ni número de caso ni nada que distinga una cédula de otra.
    assert.deepEqual(res.body, RECIBIDO);
    assert.equal(res.headers.get('set-cookie'), null, 'pedir ayuda no abre sesión');
  }
  // El caso no bloqueó ni cambió la cuenta: su dueño entra como siempre.
  const sesion = await login(USERS.asesorCallTigo);
  assert.ok(sesion.token);
});

test('repetir el mismo caso responde igual que la primera vez', async () => {
  const body = caso({ motivo: 'USUARIO_BLOQUEADO' });
  for (let i = 0; i < 2; i++) {
    const res = await call('POST', RUTA, { body });
    assert.equal(res.status, 201);
    assert.deepEqual(res.body, RECIBIDO);
  }
});

test('una petición que no viene de la interfaz se rechaza', async () => {
  // Un formulario de otra página web no puede poner la cabecera X-TT-Client.
  const res = await fetch(BASE + RUTA, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(caso()) });
  assert.equal(res.status, 400);
  assert.equal((await res.json()).error.code, 'invalid_request');
});

test('los datos mal escritos se devuelven campo por campo y no se guardan', async () => {
  const res = await call('POST', RUTA, {
    body: caso({
      motivo: "OTRO'; DROP TABLE users;--",
      cedula: '12ab',
      nombre: '<script>alert(1)</script>',
      telefono: '300',
      correo: 'persona@correo.com\r\nBcc: otra@correo.com',
    }),
  });
  assert.equal(res.status, 422);
  assert.deepEqual(Object.keys(res.body.error.fields).sort(), ['cedula', 'correo', 'motivo', 'nombre', 'telefono']);

  // El correo es obligatorio: ahí llegan el número de caso y la respuesta.
  const sinCorreo = await call('POST', RUTA, { body: caso({ correo: '' }) });
  assert.equal(sinCorreo.status, 422);
  assert.deepEqual(Object.keys(sinCorreo.body.error.fields), ['correo']);

  // "Otro" y "error en la aplicación" piden contar qué pasó.
  const sinDetalle = await call('POST', RUTA, { body: caso({ motivo: 'OTRO' }) });
  assert.equal(sinDetalle.status, 422);
  assert.deepEqual(Object.keys(sinDetalle.body.error.fields), ['detalle']);

  // No se aceptan campos que la interfaz no envía (por ejemplo, un estado).
  const conExtra = await call('POST', RUTA, { body: { ...caso(), estado: 'RESUELTO' } });
  assert.equal(conExtra.status, 400);
});
