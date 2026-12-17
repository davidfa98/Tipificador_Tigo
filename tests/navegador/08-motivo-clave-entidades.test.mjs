// Las tres novedades vistas en el navegador, en escritorio y en celular: el
// motivo de escalamiento en el formulario, la recuperación de la contraseña
// desde el ingreso y las entidades de Call Center en Informes y Catálogos.

import assert from 'node:assert/strict';
import { randomBytes } from 'node:crypto';
import { after, before, test } from 'node:test';

import { BASE, USERS, as, cedulaNueva, uniqueDocument } from '../lib/api.mjs';
import { chromium, contexto, pagina, reposo } from '../lib/navegador.mjs';

let browser;
before(async () => {
  browser = await chromium.launch();
}, { timeout: 60_000 });
after(() => browser?.close());

/** El contenido cabe en el ancho de la pantalla, sin desplazamiento horizontal. */
async function cabe(page, que) {
  const m = await page.evaluate(() => ({ ancho: window.innerWidth, contenido: document.documentElement.scrollWidth }));
  assert.ok(m.contenido <= m.ancho + 1, `${que}: el contenido mide ${m.contenido} px en una pantalla de ${m.ancho} px`);
}

/** Elige una opción de un desplegable de Semantic UI. */
async function elegir(page, id, texto) {
  await page.locator(id).click();
  const opcion = texto ? page.locator(`${id} [role="option"]`, { hasText: texto }) : page.locator(`${id} [role="option"]`);
  await opcion.first().click();
}

for (const celular of [false, true]) {
  const donde = celular ? 'en celular' : 'en escritorio';

  test(`recuperar la contraseña ${donde}: solo pide la cédula y responde igual exista o no`, async () => {
    const context = await contexto(browser, { celular });
    const { page } = await pagina(context);
    const errores = [];
    page.on('pageerror', (e) => errores.push(String(e)));
    const respuestas = [];
    for (const cedula of [USERS.asesorTiendaBogota, cedulaNueva()]) {
      await page.goto(BASE);
      await page.getByRole('button', { name: '¿Olvidaste tu contraseña o estás bloqueado?' }).click();
      await page.getByRole('heading', { name: 'Recupera tu acceso' }).waitFor();
      // Solo la cédula: ni contraseña, ni correo, ni nombre.
      assert.equal(await page.locator('form input:visible').count(), 1);
      assert.equal(await page.locator('input[type="password"]').count(), 0);
      const enviar = page.getByRole('button', { name: 'Enviar enlace' });
      assert.equal(await enviar.isDisabled(), true, 'sin cédula no se envía');
      // El campo deja solo los dígitos, aunque se pegue con puntos.
      await page.locator('#tt-clave-cedula').fill(cedula.replace(/(\d{3})(?=\d)/g, '$1.'));
      assert.equal(await page.locator('#tt-clave-cedula').inputValue(), cedula);
      await cabe(page, 'pedir el enlace');
      await enviar.click();
      await page.getByRole('heading', { name: 'Revisa tu correo' }).waitFor();
      respuestas.push(await page.locator('.tt-login-box').innerText());
      await cabe(page, 'la respuesta');
    }
    assert.equal(respuestas[0], respuestas[1], 'la pantalla distingue una cédula con cuenta de una que no existe');
    assert.match(respuestas[0], /Si la cédula tiene un correo registrado, te llegará un enlace/);
    assert.match(respuestas[0], /mesa de ayuda/);
    // Desde ahí se vuelve al ingreso de siempre.
    await page.getByRole('button', { name: 'Volver al ingreso' }).click();
    await page.locator('#tt-login-contrasena').waitFor();
    assert.deepEqual(errores, []);
    await context.close();
  });

  test(`un enlace que no sirve ${donde}: lo dice, no pide contraseña y no deja el token a la vista`, async () => {
    const context = await contexto(browser, { celular });
    const { page } = await pagina(context);
    const token = randomBytes(32).toString('base64url');
    const pedidas = [];
    page.on('request', (r) => pedidas.push(r.url()));
    await page.goto(`${BASE}/restablecer#token=${token}`);
    await page.locator('#tt-clave-enlace-invalido').waitFor();
    assert.match(await page.locator('#tt-clave-enlace-invalido').innerText(), /no es válido o ya venció/);
    assert.equal(await page.locator('input').count(), 0, 'con un enlace que no sirve no se pide nada');
    // El token se quita de la barra de direcciones y nunca viaja en una dirección.
    assert.equal(page.url(), `${BASE}/restablecer`);
    assert.equal(pedidas.some((u) => u.includes(token)), false, 'el token viajó en la dirección de una petición');
    const guardado = await page.evaluate(() => JSON.stringify({ ...localStorage, ...sessionStorage }));
    assert.equal(guardado.includes(token), false, 'el token quedó guardado en el navegador');
    await cabe(page, 'el enlace que no sirve');
    // Sin token en la dirección tampoco se muestra el formulario.
    await page.goto(`${BASE}/restablecer`);
    await page.locator('#tt-clave-enlace-invalido').waitFor();
    assert.equal(await page.locator('input').count(), 0);
    await page.getByRole('button', { name: 'Ir al ingreso' }).click();
    await page.locator('#tt-login-usuario').waitFor();
    await context.close();
  });

  test(`el formulario ${donde} exige el motivo de escalamiento y, con «Otro motivo», cuál`, async () => {
    const context = await contexto(browser, { userKey: 'asesorTiendaBogota', celular });
    const { page } = await pagina(context);
    const errores = [];
    page.on('pageerror', (e) => errores.push(String(e)));
    await page.goto(`${BASE}/formulario`);
    await page.getByText('Nueva solicitud de cancelación').waitFor();
    const documento = uniqueDocument();
    await elegir(page, '#tt-formulario-operacion', 'Tigo');
    await elegir(page, '#tt-formulario-producto');
    await page.locator('#tt-formulario-nombre-del-cliente').fill('cliente del motivo');
    await elegir(page, '#tt-formulario-tipo-de-documento', 'Cedula');
    await page.locator('#tt-formulario-numero-de-documento').fill(documento);
    await page.locator('#tt-formulario-numero-de-contacto-1').fill('3001234567');
    await page.locator('#tt-formulario-numero-desde-donde-se-escaneo-el-qr').fill('3109876543');

    // El catálogo completo, en su orden.
    await page.locator('#tt-formulario-motivo-de-escalamiento').click();
    const opciones = (await page.locator('#tt-formulario-motivo-de-escalamiento [role="option"]').allInnerTexts()).map((o) => o.trim());
    assert.equal(opciones.length, 7);
    assert.equal(opciones[0], 'La llamada se corta antes de elegir una opción');
    assert.equal(opciones[6], 'Otro motivo');
    // Con un motivo de la lista no se pregunta nada más.
    await page.locator('#tt-formulario-motivo-de-escalamiento [role="option"]', { hasText: 'El asesor no escucha al cliente' }).click();
    assert.equal(await page.locator('#tt-formulario-cual-otro-motivo').count(), 0);
    // Con «Otro motivo» aparece el campo, obligatorio y de máximo 200 caracteres.
    await elegir(page, '#tt-formulario-motivo-de-escalamiento', 'Otro motivo');
    const otro = page.locator('#tt-formulario-cual-otro-motivo');
    await otro.waitFor();
    assert.equal(await otro.getAttribute('maxlength'), '200');
    await otro.fill('x'.repeat(250));
    assert.equal((await otro.inputValue()).length, 200, 'el campo no deja pasar de 200 caracteres');
    await otro.fill('');
    await page.getByRole('button', { name: 'Registrar solicitud' }).click();
    await page.locator('.field.error', { has: otro }).waitFor();
    assert.equal(await page.getByText(/Solicitud #\d+ registrada/).count(), 0, 'se registró sin decir cuál otro motivo');
    await cabe(page, 'el formulario con «Otro motivo»');

    await otro.fill('  la   línea queda muda  ');
    await page.getByRole('button', { name: 'Registrar solicitud' }).click();
    await page.getByText(/Solicitud #\d+ registrada/).first().waitFor();
    // Quedó guardada con el texto normalizado, y así la ve el Call Center.
    const guardada = await (await as('lider')).get(`/api/search?q=${documento}&by=documento`);
    assert.equal(guardada.body.items.length, 1);
    assert.equal(guardada.body.items[0].motivo_escalamiento, 'Otro motivo');
    assert.equal(guardada.body.items[0].motivo_escalamiento_otro, 'La línea queda muda');
    assert.deepEqual(errores, []);
    await context.close();

    // En Búsqueda se ve el motivo en los resultados y en el detalle.
    const lider = await contexto(browser, { userKey: 'lider', celular });
    const { page: busqueda } = await pagina(lider);
    await busqueda.goto(`${BASE}/busqueda?q=${guardada.body.items[0].id}`);
    const campo = busqueda.getByPlaceholder(/Ej\.: 1032456789/);
    await campo.fill(String(documento));
    await campo.press('Enter');
    await busqueda.getByText('La línea queda muda').first().waitFor();
    await cabe(busqueda, 'los resultados de la búsqueda');
    await busqueda.getByRole('button', { name: 'Ver' }).first().click();
    await busqueda.locator('.tt-escalamiento').waitFor();
    assert.match(await busqueda.locator('.tt-escalamiento').innerText(), /Otro motivo: La línea queda muda/);
    assert.match(await busqueda.locator('.tt-historial, .tt-timeline, body').first().innerText(), /Motivo de escalamiento: Otro motivo \(La línea queda muda\)/);
    await lider.close();
  });

  test(`Informes ${donde}: distribución por motivo y filtro por entidad solo para quien ve todas`, async () => {
    // El Líder ve todas las entidades: tiene el filtro por entidad y por motivo.
    const lider = await contexto(browser, { userKey: 'lider', celular });
    const { page } = await pagina(lider);
    await page.goto(`${BASE}/informes`);
    await page.getByText('Por motivo de escalamiento').first().waitFor();
    const entidades = (await page.locator('#tt-informes-entidad-call option').allInnerTexts()).map((o) => o.trim());
    assert.ok(entidades.includes('ABAI') && entidades.includes('Emtelco') && entidades.includes('Tigo'), `entidades del filtro: ${entidades}`);
    assert.equal(await page.locator('#tt-informes-motivo-escalamiento option').count(), 8, 'Todos más los siete motivos');
    await page.locator('#tt-informes-entidad-call').selectOption({ label: 'ABAI' });
    await page.waitForResponse((r) => /entidad_call=\d+/.test(r.url()) && r.status() === 200);
    await page.locator('#tt-informes-motivo-escalamiento').selectOption({ label: 'Otro motivo' });
    await page.waitForResponse((r) => /motivo_escalamiento=\d+/.test(r.url()) && r.status() === 200);
    await reposo(page);
    await cabe(page, 'Informes del Líder');
    await lider.close();

    // El Supervisor Call de un aliado tiene la entidad fija: sin filtro para cambiarla.
    const sup = await contexto(browser, { userKey: 'supCallTigo', celular });
    const { page: suya } = await pagina(sup);
    const pedidas = [];
    suya.on('request', (r) => /\/api\/reports\/dashboard/.test(r.url()) && pedidas.push(r.url()));
    await suya.goto(`${BASE}/informes`);
    await suya.getByText('Por motivo de escalamiento').first().waitFor();
    await suya.getByText(/Solo Emtelco/).first().waitFor();
    assert.equal(await suya.locator('#tt-informes-entidad-call').count(), 0, 'un aliado no elige otra entidad');
    assert.equal(await suya.locator('#tt-informes-motivo-escalamiento').count(), 1);
    assert.equal(pedidas.some((u) => u.includes('entidad_call=')), false);
    await cabe(suya, 'Informes del Supervisor Call');
    await sup.close();
  });
}

test('Catálogos: las entidades las cambia solo el Administrador; el Líder las consulta', async () => {
  const lider = await contexto(browser, { userKey: 'lider' });
  const { page } = await pagina(lider);
  const cambios = [];
  page.on('request', (r) => r.method() !== 'GET' && /\/api\/catalogs/.test(r.url()) && cambios.push(`${r.method()} ${r.url()}`));
  await page.goto(`${BASE}/catalogos`);
  // Los motivos de escalamiento se administran como cualquier catálogo.
  await page.getByText('Motivos de escalamiento').first().click();
  await page.getByText('La llamada se corta antes de elegir una opción').waitFor();
  assert.equal(await page.getByRole('button', { name: 'Agregar' }).count(), 1);
  // Las entidades, no: el Líder las ve, sin formulario, sin Editar y sin poder apagarlas.
  await page.getByText('Entidades de Call Center').first().click();
  await page.getByText('Aliado: solo ve lo suyo').first().waitFor();
  await page.getByRole('cell', { name: 'General: ve a todas' }).waitFor();
  await page.getByText('las crea y las edita solo el Administrador').waitFor();
  assert.equal(await page.getByRole('button', { name: 'Agregar' }).count(), 0);
  assert.equal(await page.getByRole('button', { name: 'Editar' }).count(), 0);
  assert.equal(await page.locator('table .ui.checkbox:not(.disabled)').count(), 0, 'el Líder puede apagar una entidad');
  await reposo(page);
  assert.deepEqual(cambios, []);
  await lider.close();

  const admin = await contexto(browser, { userKey: 'admin' });
  const { page: suya } = await pagina(admin);
  await suya.goto(`${BASE}/catalogos`);
  await suya.getByText('Entidades de Call Center').first().click();
  await suya.getByRole('cell', { name: 'General: ve a todas' }).waitFor();
  assert.equal(await suya.getByRole('button', { name: 'Agregar' }).count(), 1);
  assert.equal(await suya.getByText('Entidad general: ve a todas las entidades').count(), 1);
  assert.ok((await suya.getByRole('button', { name: 'Editar' }).count()) >= 3);
  await admin.close();
});
