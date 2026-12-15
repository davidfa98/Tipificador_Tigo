// Seguridad vista desde el navegador: el menú y las rutas de cada rol, texto
// malicioso que se muestra como texto, y la plataforma metida en un marco.

import assert from 'node:assert/strict';
import { after, before, test } from 'node:test';

import { BASE, as, createSolicitud } from '../lib/api.mjs';
import { chromium, contexto, pagina, reposo } from '../lib/navegador.mjs';

let browser;
before(async () => {
  browser = await chromium.launch();
}, { timeout: 60_000 });
after(() => browser?.close());

const enlaces = (page) => page.evaluate(() => [...new Set([...document.querySelectorAll('a[href^="/"]')].map((a) => a.getAttribute('href')))].filter((h) => h !== '/').sort());

test('el asesor de tienda no ve Gestión, ni por el menú ni por la dirección', async () => {
  const context = await contexto(browser, { userKey: 'asesorTiendaBogota' });
  const { page } = await pagina(context);
  const gestion = [];
  page.on('request', (r) => /\/api\/(queue|gestion)/.test(r.url()) && gestion.push(r.url()));
  await page.goto(`${BASE}/formulario`);
  await page.getByText('Nueva solicitud de cancelación').waitFor();
  assert.deepEqual(await enlaces(page), ['/busqueda', '/formulario']);
  for (const ruta of ['/gestion', '/informes', '/usuarios', '/catalogos']) {
    await page.goto(BASE + ruta);
    await page.waitForURL('**/formulario');
  }
  await reposo(page);
  assert.deepEqual(gestion, [], 'la pantalla de un asesor de tienda no llama a la cola ni a la gestión');
  await context.close();
});

test('el supervisor de tienda consulta e informa, pero no gestiona ni ve catálogos', async () => {
  const context = await contexto(browser, { userKey: 'supTiendaBogota' });
  const { page } = await pagina(context);
  await page.goto(`${BASE}/informes`);
  await page.getByText('Informes de supervisión').waitFor();
  assert.deepEqual(await enlaces(page), ['/busqueda', '/informes', '/usuarios']);
  for (const ruta of ['/gestion', '/catalogos']) {
    await page.goto(BASE + ruta);
    await page.waitForURL('**/informes');
  }
  await context.close();
});

test('el asesor de call center no ve Informes, Usuarios ni Catálogos', async () => {
  const context = await contexto(browser, { userKey: 'asesorCallTigo' });
  const { page } = await pagina(context);
  await page.goto(`${BASE}/gestion`);
  await page.getByText('Cola de pendientes').first().waitFor();
  assert.deepEqual(await enlaces(page), ['/busqueda', '/gestion']);
  for (const ruta of ['/informes', '/usuarios', '/catalogos', '/formulario']) {
    await page.goto(BASE + ruta);
    await page.waitForURL('**/gestion');
  }
  await context.close();
});

test('una observación con HTML se muestra como texto y no se ejecuta', async () => {
  const asesor = await as('asesorCallTigo');
  let mine = await asesor.get('/api/gestion/mine');
  let tomada = null;
  if (!mine.body.actual) {
    await createSolicitud({ nombre: 'Cliente De La Prueba De Texto' });
    const toma = await asesor.post('/api/queue/take-next');
    assert.equal(toma.status, 200);
    tomada = toma.body.solicitud.id;
  }
  const id = tomada ?? mine.body.actual.id;
  const ataque = '<img src=x onerror="window.__xss=1"> <script>window.__xss=2</script> Cliente pide llamada.';
  try {
    const guardado = await asesor.patch(`/api/gestion/${id}`, { observacion: ataque });
    assert.equal(guardado.status, 200);
    const context = await contexto(browser, { userKey: 'asesorCallTigo' });
    const { page } = await pagina(context);
    await page.goto(`${BASE}/gestion`);
    const campo = page.locator('#tt-gestion-observaciones-de-la-gestion');
    await campo.waitFor();
    await reposo(page);
    assert.match(await campo.inputValue(), /<img src=x onerror=/);
    assert.equal(await page.locator('img[src="x"]').count(), 0);
    assert.equal(await page.evaluate(() => window.__xss), undefined);
    await context.close();
  } finally {
    if (tomada) await asesor.post(`/api/gestion/${tomada}/devolver`, { observacion: 'Fin de la prueba de texto' });
  }
});

test('la plataforma no se deja mostrar dentro de un marco de otra página', async () => {
  const context = await contexto(browser);
  const { page } = await pagina(context);
  // Una página ajena que intenta mostrar el ingreso dentro de un marco.
  await page.route('http://pagina-ajena.test/', (route) =>
    route.fulfill({ contentType: 'text/html', body: `<html><body><iframe id="marco" src="${BASE}/" width="900" height="700"></iframe></body></html>` }),
  );
  await page.goto('http://pagina-ajena.test/');
  const marco = await (await page.waitForSelector('#marco')).contentFrame();
  await marco.waitForLoadState('load').catch(() => undefined);
  await page.waitForTimeout(1500);
  // O el navegador lo bloquea (cabecera del servidor) o la interfaz se niega a pintar.
  assert.equal(await marco.getByPlaceholder('Solo números, sin puntos').count(), 0);
  assert.equal(await marco.locator('input').count(), 0);
  await context.close();
});
