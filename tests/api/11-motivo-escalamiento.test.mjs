// Motivo de escalamiento: obligatorio al registrar en tienda, del catálogo
// activo, con «¿Cuál otro motivo?» cuando se elige «Otro motivo». Se ve en la
// búsqueda, la cola, el detalle y el historial, y en Informes por motivo.

import assert from 'node:assert/strict';
import { before, test } from 'node:test';

import { as, byCode, catalogs, createSolicitud, solicitudDe } from '../lib/api.mjs';

// Rango propio de esta prueba (solo hoy): el informe se calcula después de
// registrar las solicitudes y no sale de una copia en memoria anterior.
const hoy = new Intl.DateTimeFormat('en-CA', { timeZone: 'America/Bogota' }).format(new Date());
const RANGO = `range=custom&desde=${hoy}&hasta=${hoy}`;

let cat;
before(async () => {
  cat = await catalogs();
});

test('el catálogo trae los motivos de escalamiento y la regla de «Otro motivo»', async () => {
  assert.deepEqual(
    cat.MOTIVO_ESCALAMIENTO.map((m) => m.label),
    [
      'La llamada se corta antes de elegir una opción',
      'El sistema no reconoce la opción marcada',
      'La llamada se corta al pasar con el asesor',
      'La llamada se corta después de hablar con el asesor',
      'El asesor no escucha al cliente',
      'La llamada se corta durante la conversación con el asesor',
      'Otro motivo',
    ],
  );
  const reglas = await (await as('asesorTiendaBogota')).get('/api/form/rules');
  assert.equal(reglas.status, 200);
  assert.equal(reglas.body.escalation_other_max_length, 200);
  assert.equal(reglas.body.escalation_other_code, 'OTRO_MOTIVO');
});

test('sin motivo, con uno fuera de catálogo o con «Otro motivo» sin decir cuál, no se registra', async () => {
  const otro = byCode(cat.MOTIVO_ESCALAMIENTO, 'OTRO_MOTIVO').id;
  for (const [caso, cambio, campo] of [
    ['sin motivo', { motivo_escalamiento_id: undefined }, 'motivo_escalamiento_id'],
    ['motivo en cero', { motivo_escalamiento_id: 0 }, 'motivo_escalamiento_id'],
    ['un motivo que no existe', { motivo_escalamiento_id: 999999999 }, 'motivo_escalamiento_id'],
    ['un valor de otro catálogo', { motivo_escalamiento_id: cat.MOTIVO_CANCELACION[0].id }, 'motivo_escalamiento_id'],
    ['«Otro motivo» sin texto', { motivo_escalamiento_id: otro }, 'motivo_escalamiento_otro'],
    ['«Otro motivo» con solo espacios', { motivo_escalamiento_id: otro, motivo_escalamiento_otro: '    ' }, 'motivo_escalamiento_otro'],
    ['«Otro motivo» con 201 caracteres', { motivo_escalamiento_id: otro, motivo_escalamiento_otro: 'a'.repeat(201) }, 'motivo_escalamiento_otro'],
  ]) {
    const { s, body } = await solicitudDe();
    const res = await s.post('/api/solicitudes', { ...body, ...cambio });
    assert.equal(res.status, 422, `${caso}: respondió ${res.status}`);
    assert.deepEqual(Object.keys(res.body.error.fields), [campo], caso);
    // Nada quedó guardado con ese documento.
    const guardada = await (await as('lider')).get(`/api/search?q=${body.numero_documento}&by=documento`);
    assert.equal(guardada.body.items?.length ?? 0, 0, `${caso}: la solicitud quedó guardada`);
  }
  // Un motivo que no es un número ni siquiera pasa la lectura del cuerpo.
  const { s, body } = await solicitudDe();
  const inyeccion = await s.post('/api/solicitudes', { ...body, motivo_escalamiento_id: "1; DROP TABLE solicitudes_cancelacion;--" });
  assert.equal(inyeccion.status, 400);
});

test('«Otro motivo» guarda el texto normalizado, y con cualquier otro motivo ese texto no se guarda', async () => {
  const lider = await as('lider');
  const conOtro = await createSolicitud({ motivo: 'OTRO_MOTIVO', otroMotivo: '   el   cliente no   oye el menú  ' });
  const detalle = await lider.get(`/api/search/solicitudes/${conOtro}`);
  assert.equal(detalle.body.solicitud.motivo_escalamiento, 'Otro motivo');
  assert.equal(detalle.body.solicitud.motivo_escalamiento_otro, 'El cliente no oye el menú');

  // Exactamente 200 caracteres sí caben. Y el texto viaja como dato, no como HTML.
  const largo = await createSolicitud({ motivo: 'OTRO_MOTIVO', otroMotivo: 'x'.repeat(200) });
  assert.equal((await lider.get(`/api/search/solicitudes/${largo}`)).body.solicitud.motivo_escalamiento_otro.length, 200);
  const html = await createSolicitud({ motivo: 'OTRO_MOTIVO', otroMotivo: '<img src=x onerror=alert(1)>' });
  const conHtml = await lider.get(`/api/search/solicitudes/${html}`);
  assert.match(conHtml.headers.get('content-type'), /^application\/json/);
  assert.equal(conHtml.body.solicitud.motivo_escalamiento_otro, '<img src=x onerror=alert(1)>');

  const sinOtro = await createSolicitud({ motivo: 'ASESOR_NO_ESCUCHA', otroMotivo: 'Texto que no aplica' });
  const limpio = await lider.get(`/api/search/solicitudes/${sinOtro}`);
  assert.equal(limpio.body.solicitud.motivo_escalamiento, 'El asesor no escucha al cliente');
  assert.equal(limpio.body.solicitud.motivo_escalamiento_otro, null);
});

test('el motivo se ve en Búsqueda, en la cola de Gestión y en el historial', async () => {
  const id = await createSolicitud({ operacion: 'TIGO', nombre: 'Motivo Visible', motivo: 'OTRO_MOTIVO', otroMotivo: 'La línea queda muda' });
  const motivo = byCode(cat.MOTIVO_ESCALAMIENTO, 'OTRO_MOTIVO').id;
  // Tienda (quien la registró), Call Center y supervisión lo ven igual.
  for (const quien of ['asesorTiendaBogota', 'supTiendaBogota', 'asesorCallTigo', 'supCallTigo', 'lider']) {
    const s = await as(quien);
    const busqueda = await s.get(`/api/search?q=${id}&by=id`);
    assert.equal(busqueda.body.items.length, 1, `${quien} encuentra la solicitud`);
    assert.equal(busqueda.body.items[0].motivo_escalamiento_id, motivo);
    assert.equal(busqueda.body.items[0].motivo_escalamiento, 'Otro motivo');
    assert.equal(busqueda.body.items[0].motivo_escalamiento_otro, 'La línea queda muda');
    const detalle = await s.get(`/api/search/solicitudes/${id}`);
    assert.equal(detalle.body.solicitud.motivo_escalamiento_otro, 'La línea queda muda');
    const creacion = detalle.body.historial.find((h) => h.accion === 'CREACION');
    assert.equal(creacion.observacion, 'Solicitud registrada en tienda. Motivo de escalamiento: Otro motivo (La línea queda muda)');
  }
  // Al tomarla, el asesor la recibe con el motivo.
  const asesor = await as('asesorCallTigo');
  const toma = await asesor.post(`/api/queue/${id}/take`);
  assert.equal(toma.status, 200, JSON.stringify(toma.body));
  try {
    assert.equal(toma.body.solicitud.motivo_escalamiento, 'Otro motivo');
    assert.equal(toma.body.solicitud.motivo_escalamiento_otro, 'La línea queda muda');
    const mias = await asesor.get('/api/gestion/mine');
    assert.equal(JSON.stringify(mias.body).includes('La línea queda muda'), true, 'la gestión en curso trae el motivo');
  } finally {
    await asesor.post(`/api/gestion/${id}/devolver`, { observacion: 'Fin de la prueba del motivo' });
  }
  const enCola = (await asesor.get('/api/queue')).body.items.find((s) => s.id === id);
  if (enCola) assert.equal(enCola.motivo_escalamiento, 'Otro motivo');
});

test('Informes trae la distribución por motivo de escalamiento y filtra por motivo', async () => {
  const corte = byCode(cat.MOTIVO_ESCALAMIENTO, 'CORTE_AL_PASAR_A_ASESOR');
  await createSolicitud({ motivo: corte.code });
  await createSolicitud({ motivo: corte.code });
  await createSolicitud({ motivo: 'OPCION_NO_RECONOCIDA' });
  const lider = await as('lider');
  const todo = await lider.get(`/api/reports/dashboard?${RANGO}`);
  assert.equal(todo.status, 200);
  assert.equal(todo.body.motivo_escalamiento_id, null);
  const porMotivo = new Map(todo.body.por_motivo_escalamiento.map((m) => [m.id, m.cantidad]));
  assert.ok(porMotivo.get(corte.id) >= 2, `distribución: ${JSON.stringify(todo.body.por_motivo_escalamiento)}`);
  assert.ok(porMotivo.get(byCode(cat.MOTIVO_ESCALAMIENTO, 'OPCION_NO_RECONOCIDA').id) >= 1);
  for (const m of todo.body.por_motivo_escalamiento) assert.ok(m.motivo && m.cantidad > 0);
  // Todas las de hoy tienen motivo: la distribución suma lo radicado.
  const suma = todo.body.por_motivo_escalamiento.reduce((n, m) => n + m.cantidad, 0);
  assert.equal(suma, todo.body.general.creadas_en_rango);

  const filtrado = await lider.get(`/api/reports/dashboard?${RANGO}&motivo_escalamiento=${corte.id}`);
  assert.equal(filtrado.status, 200);
  assert.equal(filtrado.body.motivo_escalamiento_id, corte.id);
  assert.equal(filtrado.body.motivo_escalamiento, corte.label);
  assert.ok(filtrado.body.general.creadas_en_rango >= 2);
  assert.ok(filtrado.body.general.creadas_en_rango < todo.body.general.creadas_en_rango, 'el filtro deja por fuera los otros motivos');

  // El filtro solo admite un motivo del catálogo: lo demás se rechaza, no se ignora.
  for (const malo of [cat.MOTIVO_CANCELACION[0].id, 999999999, 'abc', `${corte.id} OR 1=1`]) {
    const res = await lider.get(`/api/reports/dashboard?${RANGO}&motivo_escalamiento=${encodeURIComponent(malo)}`);
    assert.equal(res.status, 400, `motivo_escalamiento=${malo} respondió ${res.status}`);
  }
  // Cada supervisor recibe la distribución de su alcance, nunca más que el Líder.
  for (const quien of ['supTiendaBogota', 'supCallTigo']) {
    const res = await (await as(quien)).get(`/api/reports/dashboard?${RANGO}&motivo_escalamiento=${corte.id}`);
    assert.equal(res.status, 200, `${quien}: ${res.status}`);
    assert.ok(res.body.general.creadas_en_rango <= filtrado.body.general.creadas_en_rango + 5);
  }
});
