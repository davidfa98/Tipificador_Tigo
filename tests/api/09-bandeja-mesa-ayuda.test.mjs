// Bandeja de la mesa de ayuda: donde el Administrador, el Líder y el Back de
// Accesos atienden los casos que llegan desde la pantalla de ingreso. Se
// prueba el recorrido completo: el caso llega, se toma, se restablece la
// contraseña y se cierra, y lo que nadie más puede hacer.

import assert from 'node:assert/strict';
import { test } from 'node:test';

import { ACCESOS, USERS, as, call, desactivar, login, nuevoAsesorCall, uniqueDocument } from '../lib/api.mjs';

const BANDEJA = '/api/mesa-ayuda/bandeja';

/** Envía un caso por el formulario público, como lo haría la persona. */
async function pedirAyuda(cedula, motivo = 'OLVIDE_CONTRASENA') {
  const res = await call('POST', '/api/mesa-ayuda/casos', {
    body: { motivo, cedula, nombre: 'Persona De Prueba', telefono: '3001234567', detalle: '' },
  });
  assert.equal(res.status, 201);
}

/** Busca en la bandeja el caso abierto (o cerrado) de esa cédula y motivo. */
async function buscarCaso(quien, cedula, motivo = 'OLVIDE_CONTRASENA', estado = 'abiertos') {
  const s = await as(quien);
  for (let page = 1; ; page++) {
    const res = await s.get(`${BANDEJA}?estado=${estado}&page=${page}&page_size=50`);
    assert.equal(res.status, 200);
    const caso = res.body.casos.find((c) => c.cedula === cedula && c.motivo === motivo);
    if (caso) return caso;
    if (res.body.casos.length === 0) return null;
  }
}

test('solo el Administrador, el Líder y el Back de Accesos ven la bandeja', async () => {
  for (const quien of ['supCallTigo', 'supTiendaBogota', 'asesorCallTigo', 'asesorTiendaBogota']) {
    const s = await as(quien);
    assert.equal((await s.get(BANDEJA)).status, 403, `${quien} no debe ver la bandeja`);
    assert.equal((await s.post(`${BANDEJA}/1/cerrar`, { resultado: 'RESUELTO', nota: 'Cerrado por otro' })).status, 403);
  }
  for (const quien of ['admin', 'lider', 'back']) {
    const res = await (await as(quien)).get(BANDEJA);
    assert.equal(res.status, 200, `${quien} debe ver la bandeja`);
    assert.ok(Number.isInteger(res.body.abiertos));
  }
  assert.equal((await call('GET', BANDEJA)).status, 401);
});

test('el Back de Accesos atiende el caso de punta a punta', async () => {
  const asesor = await nuevoAsesorCall('TIGO');
  try {
    await pedirAyuda(asesor.username);
    const back = await as(ACCESOS);
    const caso = await buscarCaso(ACCESOS, asesor.username);
    assert.ok(caso, 'el caso llega a la bandeja');
    assert.equal(caso.estado, 'ABIERTO');
    assert.equal(caso.motivo_label, 'Olvidé mi contraseña');
    assert.equal(caso.cuenta.administrable, true);
    assert.equal(caso.cuenta.id, asesor.id);
    // Quien atiende ve el celular (se guarda cifrado), el correo registrado del
    // usuario de la cédula y el aviso de recibido en cola. Sin proveedor
    // configurado, el aviso espera.
    assert.equal(caso.telefono, '3001234567');
    assert.equal(caso.correo, asesor.email);
    assert.deepEqual(caso.avisos.map((a) => [a.tipo, a.estado]), [['RECIBIDO', 'PENDIENTE']]);
    assert.equal(typeof (await back.get(BANDEJA)).body.correo_activo, 'boolean');

    // Lo toma: el Líder ve que ya tiene quién lo atienda.
    const tomado = await back.post(`${BANDEJA}/${caso.id}/atender`);
    assert.equal(tomado.status, 200);
    assert.equal(tomado.body.caso.estado, 'EN_PROCESO');
    const otro = await (await as('lider')).post(`${BANDEJA}/${caso.id}/atender`);
    assert.equal(otro.status, 409);
    assert.equal(otro.body.error.code, 'case_taken');

    // Restablece: la persona entra con la temporal y su sesión anterior se cierra.
    const reset = await back.post(`${BANDEJA}/${caso.id}/restablecer-contrasena`);
    assert.equal(reset.status, 200);
    assert.equal(reset.body.username, asesor.username);
    assert.ok(reset.body.temporary_password);
    const ingreso = await call('POST', '/api/auth/login', {
      body: { username: asesor.username, password: reset.body.temporary_password },
    });
    assert.equal(ingreso.status, 200);
    assert.equal(ingreso.body.user.must_change_password, true);
    let anterior;
    for (let i = 0; i < 30; i++) {
      anterior = await asesor.get('/api/auth/me');
      if (anterior.status === 401) break;
      await new Promise((r) => setTimeout(r, 1000));
    }
    assert.equal(anterior.status, 401, 'la sesión de antes del restablecimiento ya no sirve');

    // Cierra con nota y pasa a cerrados.
    const sinNota = await back.post(`${BANDEJA}/${caso.id}/cerrar`, { resultado: 'RESUELTO', nota: '' });
    assert.equal(sinNota.status, 422);
    const cierre = await back.post(`${BANDEJA}/${caso.id}/cerrar`, {
      resultado: 'RESUELTO',
      nota: 'Contraseña entregada por llamada.',
    });
    assert.equal(cierre.status, 200);
    assert.equal(cierre.body.caso.estado, 'RESUELTO');
    assert.equal(await buscarCaso(ACCESOS, asesor.username), null);
    const cerrado = await buscarCaso(ACCESOS, asesor.username, 'OLVIDE_CONTRASENA', 'cerrados');
    assert.equal(cerrado?.nota, 'Contraseña entregada por llamada.');
    // Cerrado ya no se toca.
    const tarde = await back.post(`${BANDEJA}/${caso.id}/restablecer-contrasena`);
    assert.equal(tarde.status, 409);
  } finally {
    await desactivar(ACCESOS, asesor.id);
  }
});

test('el Back de Accesos no cambia cuentas que no administra', async () => {
  await pedirAyuda(USERS.lider);
  const back = await as(ACCESOS);
  const caso = await buscarCaso(ACCESOS, USERS.lider);
  assert.deepEqual(caso.cuenta, { administrable: false, role: 'LIDER' }, 'de un Líder solo ve el rol');
  const res = await back.post(`${BANDEJA}/${caso.id}/restablecer-contrasena`);
  assert.equal(res.status, 403, 'restablecer-contrasena');
  // Reiniciar la verificación en dos pasos ya no existe.
  const retirada = await back.post(`${BANDEJA}/${caso.id}/reiniciar-verificacion`);
  assert.ok([404, 405].includes(retirada.status), `reiniciar-verificacion respondió ${retirada.status}`);
  // El Líder sigue entrando con su contraseña de siempre.
  assert.ok((await login(USERS.lider)).token);
  const cierre = await back.post(`${BANDEJA}/${caso.id}/cerrar`, { resultado: 'DESCARTADO', nota: 'Se lo pasé al Administrador.' });
  assert.equal(cierre.status, 200);
});

test('un caso de una cédula sin cuenta solo se puede cerrar', async () => {
  const cedula = uniqueDocument();
  await pedirAyuda(cedula, 'USUARIO_BLOQUEADO');
  const back = await as(ACCESOS);
  const caso = await buscarCaso(ACCESOS, cedula, 'USUARIO_BLOQUEADO');
  assert.equal(caso.cuenta, null);
  const reset = await back.post(`${BANDEJA}/${caso.id}/restablecer-contrasena`);
  assert.equal(reset.status, 409);
  assert.equal(reset.body.error.code, 'no_account');
  const cierre = await back.post(`${BANDEJA}/${caso.id}/cerrar`, { resultado: 'DESCARTADO', nota: 'No trabaja en la operación.' });
  assert.equal(cierre.status, 200);
  assert.equal(cierre.body.caso.estado, 'DESCARTADO');
});
