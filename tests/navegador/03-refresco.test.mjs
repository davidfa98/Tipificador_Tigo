// El refresco automático de la cola: una petición cada 10 segundos, nunca dos
// a la vez, y lo que no cambió no se vuelve a descargar.

import assert from 'node:assert/strict';
import { after, before, test } from 'node:test';

import { BASE, sleep } from '../lib/api.mjs';
import { chromium, contexto, pagina, reposo } from '../lib/navegador.mjs';

let browser;
before(async () => {
  browser = await chromium.launch();
}, { timeout: 60_000 });
after(() => browser?.close());

const esCola = (url) => new URL(url).pathname === '/api/queue';

test('la cola se refresca cada 10 segundos y responde 304 cuando no cambió', async () => {
  const context = await contexto(browser, { userKey: 'asesorCallTigo' });
  const { page } = await pagina(context);
  await page.clock.install();
  const primera = page.waitForResponse((r) => esCola(r.url()));
  await page.goto(`${BASE}/gestion`);
  assert.equal((await primera).status(), 200);
  await reposo(page);

  const estados = [];
  page.on('response', (r) => esCola(r.url()) && estados.push(r.status()));
  for (let i = 0; i < 6; i++) {
    await page.clock.runFor(10_000);
    await reposo(page, 150);
  }
  // Un minuto: 6 refrescos, ni más ni menos.
  assert.equal(estados.length, 6, `refrescos de la cola en un minuto: ${estados.length}`);
  // Nadie tocó la cola: el servidor contesta "sin cambios" y no viaja el cuerpo.
  assert.ok(estados.filter((s) => s === 304).length >= 5, `respuestas: ${estados.join(', ')}`);
  await context.close();
});

test('con la red lenta los refrescos no se acumulan', async () => {
  const context = await contexto(browser, { userKey: 'asesorCallTigo' });
  const { page } = await pagina(context);
  await page.clock.install();
  await page.goto(`${BASE}/gestion`);
  await page.getByText('Cola de pendientes').first().waitFor();
  await reposo(page);

  // Desde aquí la cola tarda en responder: se retiene hasta soltarla.
  let soltar;
  const retenida = new Promise((r) => (soltar = r));
  let pedidas = 0;
  await page.route(
    (url) => esCola(url.href),
    async (route) => {
      pedidas += 1;
      await retenida;
      await route.continue();
    },
  );
  // Pasa un minuto con la primera petición sin volver: 6 turnos de refresco.
  for (let i = 0; i < 6; i++) {
    await page.clock.runFor(10_000);
    await sleep(50);
  }
  assert.equal(pedidas, 1, `peticiones de la cola en vuelo a la vez: ${pedidas}`);
  soltar();
  await reposo(page);
  // Cuando la red vuelve, el refresco sigue.
  await page.clock.runFor(10_000);
  await reposo(page);
  assert.equal(pedidas, 2);
  await context.close();
});

test('al salir de Gestión se detiene el refresco de la cola', async () => {
  const context = await contexto(browser, { userKey: 'asesorCallTigo' });
  const { page } = await pagina(context);
  await page.clock.install();
  await page.goto(`${BASE}/gestion`);
  await page.getByText('Cola de pendientes').first().waitFor();
  await page.locator('a[href="/busqueda"]:visible').first().click();
  await page.getByPlaceholder(/Ej\.: 1032456789/).waitFor();
  await reposo(page);
  let pedidas = 0;
  page.on('request', (r) => esCola(r.url()) && (pedidas += 1));
  await page.clock.runFor(60_000);
  await reposo(page, 150);
  assert.equal(pedidas, 0);
  await context.close();
});
