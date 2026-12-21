// El ingreso es un solo paso para todos los roles: cédula y contraseña. La
// verificación en dos pasos se retiró.

import assert from 'node:assert/strict';
import { after, before, test } from 'node:test';

import { BASE, PASSWORD, USERS } from '../lib/api.mjs';
import { chromium, contexto, pagina, reposo } from '../lib/navegador.mjs';

let browser;
before(async () => {
  browser = await chromium.launch();
}, { timeout: 60_000 });
after(() => browser?.close());

const salir = (page) => page.evaluate(() => fetch('/api/auth/logout', { method: 'POST', headers: { 'X-TT-Client': 'web' } }));

test('el asesor entra con cédula y contraseña en un solo paso', async () => {
  const context = await contexto(browser);
  const { page } = await pagina(context);
  await page.goto(BASE);
  await page.getByPlaceholder('Solo números, sin puntos').waitFor();
  // La pantalla de ingreso tiene los dos campos de siempre y un botón.
  assert.equal(await page.locator('form input:visible').count(), 2);
  assert.equal(await page.locator('form button[type="submit"]:visible').count(), 1);
  await page.getByPlaceholder('Solo números, sin puntos').fill(USERS.asesorCallTigo);
  await page.locator('input[type="password"]').fill(PASSWORD);
  await page.locator('button[type="submit"]').click();
  await page.waitForURL('**/gestion');
  await page.getByText('Cola de pendientes').first().waitFor();
  // El token vive en memoria: en el navegador solo queda la ruta de inicio.
  const guardado = await page.evaluate(() => ({ local: { ...localStorage }, sesion: { ...sessionStorage } }));
  assert.deepEqual(guardado.sesion, {});
  assert.deepEqual(Object.keys(guardado.local), ['tt:inicio']);
  assert.equal(guardado.local['tt:inicio'], '/gestion');
  await salir(page);
  await context.close();
});

test('una contraseña errada muestra el mismo aviso de siempre y no deja entrar', async () => {
  const context = await contexto(browser);
  const { page } = await pagina(context);
  await page.goto(BASE);
  await page.getByPlaceholder('Solo números, sin puntos').fill('88' + String(Date.now()).slice(-8));
  await page.locator('input[type="password"]').fill('NoEsLaClave1*');
  await page.locator('button[type="submit"]').click();
  await page.locator('.ui.error.message:visible').first().waitFor();
  assert.equal(new URL(page.url()).pathname, '/');
  assert.equal(await page.getByPlaceholder('Solo números, sin puntos').count(), 1);
  await context.close();
});

test('el Líder, que antes daba un código del celular, entra solo con su contraseña', async () => {
  const context = await contexto(browser);
  const { page } = await pagina(context);
  const segundoPaso = [];
  page.on('request', (r) => /\/api\/(auth\/)?mfa\//.test(r.url()) && segundoPaso.push(r.url()));
  await page.goto(BASE);
  await page.getByPlaceholder('Solo números, sin puntos').fill(USERS.lider);
  await page.locator('input[type="password"]').fill(PASSWORD);
  await page.locator('button[type="submit"]').click();
  await page.waitForURL('**/informes');
  await reposo(page);
  assert.equal(await page.getByText('Informes de operación').count(), 1);
  // Ni pantalla de código, ni QR, ni códigos de respaldo, ni llamadas al segundo paso.
  assert.equal(await page.getByPlaceholder('000000').count(), 0);
  assert.equal(await page.getByText(/verificación en dos pasos|código de respaldo/i).count(), 0);
  assert.deepEqual(segundoPaso, []);
  await salir(page);
  await context.close();
});
