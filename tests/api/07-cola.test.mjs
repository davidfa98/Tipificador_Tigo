// La cola: orden FIFO estricto, toma automática sin colisiones aunque varios
// asesores pulsen al mismo tiempo, y el ciclo completo de una gestión.

import assert from 'node:assert/strict';
import { after, before, test } from 'node:test';

import { as, catalogs, createSolicitud, desactivar, nuevoUsuario } from '../lib/api.mjs';

const ASESORES = 8;
let asesores = [];
let cat;

before(async () => {
  cat = await catalogs();
  for (let i = 0; i < ASESORES; i++) asesores.push(await nuevoUsuario('supCallColtel', 'ASESOR_CALL'));
  // En una base recién creada la cola está vacía: se registran las pendientes
  // que faltan para que cada asesor tenga una que tomar y sobre una, que es la
  // que no debe poder tomar quien ya tiene una gestión en curso.
  const cola = await asesores[0].get('/api/queue');
  for (let i = cola.body.items.length; i < ASESORES + 1; i++) {
    await createSolicitud({ userKey: 'asesorTiendaBogota', operacion: 'COLTEL' });
  }
});
after(() => desactivar('supCallColtel', ...asesores.map((a) => a.id)));

test('la cola va de la solicitud más antigua a la más reciente', async () => {
  const cola = await asesores[0].get('/api/queue');
  assert.equal(cola.status, 200);
  assert.ok(cola.body.items.length >= ASESORES, 'hay suficientes pendientes para la prueba');
  assert.ok(cola.body.items.length <= 50, 'la cola viene paginada');
  for (let i = 1; i < cola.body.items.length; i++) {
    assert.ok(cola.body.items[i - 1].created_at <= cola.body.items[i].created_at, 'orden FIFO por fecha de creación');
  }
  assert.ok(cola.body.total_pendientes >= cola.body.items.length);
});

test(`toma automática: ${ASESORES} asesores a la vez reciben ${ASESORES} solicitudes distintas, las más antiguas`, async () => {
  const antes = (await asesores[0].get('/api/queue')).body.items.slice(0, ASESORES).map((s) => s.id);
  const tomas = await Promise.all(asesores.map((a) => a.post('/api/queue/take-next')));
  const ids = [];
  try {
    for (const t of tomas) {
      assert.equal(t.status, 200, JSON.stringify(t.body));
      assert.equal(t.body.solicitud.estado_gestion, 'EN_GESTION');
      ids.push(t.body.solicitud.id);
    }
    assert.equal(new Set(ids).size, ASESORES, `dos asesores recibieron la misma solicitud: ${ids}`);
    assert.deepEqual([...ids].sort((a, b) => a - b), [...antes].sort((a, b) => a - b), 'se tomaron exactamente las más antiguas de la cola');
    tomas.forEach((t, i) => assert.equal(t.body.solicitud.assigned_agent_id, asesores[i].id));

    // Con una gestión en curso no se toma otra, ni automática ni manual.
    const segunda = await asesores[0].post('/api/queue/take-next');
    assert.equal(segunda.status, 409);
    assert.equal(segunda.body.error.code, 'already_managing');
    // Y nadie toma a mano la que ya tiene otro.
    const ajena = await asesores[1].post(`/api/queue/${ids[0]}/take`);
    assert.equal(ajena.status, 409);
  } finally {
    // Se devuelven: recuperan su lugar original en la cola.
    await Promise.all(tomas.map((t, i) => t.status === 200
      ? asesores[i].post(`/api/gestion/${t.body.solicitud.id}/devolver`, { observacion: 'Fin de la prueba de toma automática' })
      : null));
  }
  const despues = (await asesores[0].get('/api/queue')).body.items.slice(0, ASESORES).map((s) => s.id);
  assert.deepEqual(despues, antes, 'las devueltas vuelven al frente, en su orden');
});

test('toma manual simultánea de la misma solicitud: solo uno la consigue', async () => {
  const id = await createSolicitud({ userKey: 'asesorTiendaBogota', operacion: 'COLTEL' });
  const intentos = await Promise.all(asesores.map((a) => a.post(`/api/queue/${id}/take`)));
  const ganadores = intentos.filter((r) => r.status === 200);
  assert.equal(ganadores.length, 1, `la tomaron ${ganadores.length} asesores a la vez`);
  for (const r of intentos) assert.ok([200, 409].includes(r.status), `respondió ${r.status}`);
  const ganador = asesores[intentos.findIndex((r) => r.status === 200)];
  const devuelta = await ganador.post(`/api/gestion/${id}/devolver`, { observacion: 'Fin de la prueba de toma manual' });
  assert.equal(devuelta.status, 200);
});

test('ciclo completo: registrar, tomar, guardar avance, cerrar y consultar desde tienda', async () => {
  const id = await createSolicitud({ userKey: 'asesorTiendaBogota', operacion: 'COLTEL', nombre: 'Ciclo Completo De Gestion' });
  const asesor = asesores[2];
  const tomada = await asesor.post(`/api/queue/${id}/take`);
  assert.equal(tomada.status, 200, JSON.stringify(tomada.body));
  assert.equal(tomada.body.solicitud.datos_ocultos, false);

  const avance = await asesor.patch(`/api/gestion/${id}`, { observacion: 'Cliente pide que lo llamen en la tarde.' });
  assert.equal(avance.status, 200);
  assert.equal((await asesor.post(`/api/gestion/${id}/heartbeat`)).status, 204);

  const sinObservacion = await asesor.post(`/api/gestion/${id}/close`, { resultado_id: cat.RESULTADO_GESTION[0].id, observacion: '' });
  assert.equal(sinObservacion.status, 422, 'no se cierra sin observación');
  const resultadoFalso = await asesor.post(`/api/gestion/${id}/close`, { resultado_id: cat.PRODUCTO[0].id, observacion: 'Con un resultado que no es del catálogo.' });
  assert.equal(resultadoFalso.status, 422, 'el resultado debe ser del catálogo de resultados');

  const cierre = cat.RESULTADO_GESTION.find((r) => r.estado_resultante === 'GESTIONADO');
  const cerrar = await asesor.post(`/api/gestion/${id}/close`, {
    resultado_id: cierre.id, motivo_id: cat.MOTIVO_CANCELACION[0].id, observacion: 'Se cancela el servicio a solicitud del cliente.',
  });
  assert.equal(cerrar.status, 200, JSON.stringify(cerrar.body));
  assert.equal(cerrar.body.solicitud.estado_gestion, 'GESTIONADO');
  assert.equal(cerrar.body.solicitud.datos_ocultos, true, 'al cerrarla deja de ver los datos completos');

  // La tienda consulta el estado, en solo lectura, con el historial de la gestión.
  const tienda = await as('asesorTiendaBogota');
  const detalle = await tienda.get(`/api/search/solicitudes/${id}`);
  assert.equal(detalle.status, 200);
  assert.equal(detalle.body.solicitud.estado_gestion, 'GESTIONADO');
  assert.equal(detalle.body.solicitud.resultado, cierre.label);
  const acciones = detalle.body.historial.map((h) => h.accion);
  for (const accion of ['CREACION', 'TOMA_MANUAL', 'CIERRE']) assert.ok(acciones.includes(accion), `falta ${accion} en el historial`);

  // Cerrada, ya no se puede seguir escribiendo en ella.
  assert.equal((await asesor.patch(`/api/gestion/${id}`, { observacion: 'Sigo escribiendo después de cerrar.' })).status, 409);
  assert.equal((await asesor.post(`/api/queue/${id}/take`)).status, 409);
});
