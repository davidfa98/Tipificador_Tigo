// Páginas legales y cookies: se leen sin tener cuenta, se llega a ellas desde
// el ingreso, y lo que declara la página de cookies es lo que la plataforma
// guarda de verdad en el navegador.

import assert from 'node:assert/strict';
import { after, before, test } from 'node:test';

import { BASE, PASSWORD, USERS } from '../lib/api.mjs';
import { chromium, contexto, pagina, reposo } from '../lib/navegador.mjs';

let browser;
before(async () => {
  browser = await chromium.launch();
}, { timeout: 60_000 });
after(() => browser?.close());

const PAGINAS = [
  ['/legal/privacidad', 'Tratamiento de datos personales'],
  ['/legal/cookies', 'Cookies'],
  ['/legal/terminos', 'Condiciones de uso'],
];

test('las páginas legales se abren sin sesión y sin guardar nada en el navegador', async () => {
  const context = await contexto(browser);
  const { page } = await pagina(context);
  const externas = [];
  page.on('request', (r) => {
    const u = new URL(r.url());
    if (u.protocol.startsWith('http') && u.host !== new URL(BASE).host) externas.push(r.url());
  });
  for (const [ruta, titulo] of PAGINAS) {
    await page.goto(BASE + ruta);
    await page.getByRole('heading', { level: 1, name: titulo }).waitFor();
    assert.equal(new URL(page.url()).pathname, ruta);
    // Entre documentos se pasa por el menú, sin recargar.
    assert.equal(await page.locator('.tt-legal-nav a').count(), PAGINAS.length);
  }
  await reposo(page);
  assert.deepEqual(await context.cookies(), [], 'leer una página legal no deja cookies');
  assert.deepEqual(await page.evaluate(() => Object.keys(localStorage)), []);
  assert.deepEqual(externas, [], 'no se pide nada a terceros');
  await context.close();
});

test('desde el ingreso se ve el aviso de cookies y se llega a cada página', async () => {
  const context = await contexto(browser);
  const { page } = await pagina(context);
  await page.goto(BASE);
  const legal = page.getByRole('navigation', { name: 'Información legal' });
  await legal.getByText(/solo usa una cookie técnica/).waitFor();
  for (const [enlace, titulo] of [['Cookies', 'Cookies'], ['Datos personales', 'Tratamiento de datos personales'], ['Condiciones de uso', 'Condiciones de uso']]) {
    await legal.getByRole('link', { name: enlace, exact: true }).click();
    await page.getByRole('heading', { level: 1, name: titulo }).waitFor();
    await page.getByRole('link', { name: 'Volver', exact: true }).click();
    await page.getByPlaceholder('Solo números, sin puntos').waitFor();
  }
  await context.close();
});

test('la página de cookies declara todo lo que la plataforma guarda, y nada más', async () => {
  const context = await contexto(browser);
  const { page } = await pagina(context);
  await page.goto(`${BASE}/legal/cookies`);
  await page.getByRole('heading', { level: 1, name: 'Cookies' }).waitFor();
  const declaradas = (await page.locator('.tt-legal-table tbody td:first-child code').allTextContents()).sort();

  await page.goto(BASE);
  await page.getByPlaceholder('Solo números, sin puntos').fill(USERS.asesorTiendaBogota);
  await page.locator('input[type="password"]').fill(PASSWORD);
  await page.locator('button[type="submit"]').click();
  await page.waitForURL('**/formulario');
  await reposo(page);
  const cookies = await context.cookies();
  const guardado = await page.evaluate(() => [...Object.keys(localStorage), ...Object.keys(sessionStorage)]);
  assert.deepEqual([...cookies.map((c) => c.name), ...guardado].sort(), declaradas);
  // La cookie de sesión es como dice la página: el código no la lee ni viaja a otros sitios.
  assert.equal(cookies[0].httpOnly, true);
  assert.equal(cookies[0].sameSite, 'Strict');

  await page.evaluate(() => fetch('/api/auth/logout', { method: 'POST', headers: { 'X-TT-Client': 'web' } }));
  assert.deepEqual(await context.cookies(), [], 'al cerrar sesión la cookie se elimina');
  await context.close();
});

test('la política identifica al responsable o avisa que falta, y el formulario enlaza a ella', async () => {
  const context = await contexto(browser, { userKey: 'asesorTiendaBogota' });
  const { page } = await pagina(context);
  await page.goto(`${BASE}/legal/privacidad`);
  await page.getByRole('heading', { level: 1 }).waitFor();
  // Sin configurar no se inventa un responsable: se dice que está pendiente.
  const datos = await page.locator('.tt-legal-data').count();
  const pendiente = await page.locator('.tt-legal-pending').count();
  assert.equal(datos + pendiente, 1);
  // Los plazos de ley para responder.
  const texto = await page.locator('.tt-legal-doc').innerText();
  assert.match(texto, /10 días hábiles/);
  assert.match(texto, /15 días hábiles/);
  assert.match(texto, /Superintendencia de Industria y Comercio/);

  await page.goto(`${BASE}/formulario`);
  const enlace = page.getByRole('link', { name: 'política de tratamiento de datos' });
  await enlace.waitFor();
  assert.equal(await enlace.getAttribute('href'), '/legal/privacidad');
  assert.equal(await enlace.getAttribute('target'), '_blank', 'abre aparte para no perder lo escrito');
  await context.close();
});

test('en celular las páginas legales caben a lo ancho', async () => {
  const context = await contexto(browser, { celular: true });
  const { page } = await pagina(context);
  for (const [ruta] of [...PAGINAS, ['/']]) {
    await page.goto(BASE + ruta);
    await page.locator(ruta === '/' ? '.tt-login-legal' : '.tt-legal-doc').waitFor();
    const sobra = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
    assert.ok(sobra <= 0, `${ruta} se desborda ${sobra} px`);
  }
  await context.close();
});
