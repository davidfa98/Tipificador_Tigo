// La mesa de ayuda del ingreso: un botón aparte del formulario de ingreso que
// abre un formulario corto y lo envía sin sesión.

import assert from 'node:assert/strict';
import { after, before, test } from 'node:test';

import { BASE, uniqueDocument } from '../lib/api.mjs';
import { chromium, contexto, pagina } from '../lib/navegador.mjs';

let browser;
before(async () => {
  browser = await chromium.launch();
}, { timeout: 60_000 });
after(() => browser?.close());

test('desde el ingreso se pide ayuda sin iniciar sesión', async () => {
  const cedula = uniqueDocument();
  const context = await contexto(browser);
  const { page } = await pagina(context);
  const ingresos = [];
  page.on('request', (r) => r.url().endsWith('/api/auth/login') && ingresos.push(r.url()));

  await page.goto(BASE);
  await page.getByPlaceholder('Solo números, sin puntos').fill(cedula);
  await page.getByRole('button', { name: 'Mesa de ayuda' }).click();
  await page.locator('#tt-ayuda-motivo').waitFor();
  // La cédula ya escrita en el ingreso no se vuelve a pedir.
  assert.equal(await page.locator('#tt-ayuda-cedula').inputValue(), cedula);

  // Un celular incompleto se avisa de inmediato y no se envía.
  await page.locator('#tt-ayuda-motivo').click();
  await page.getByRole('option', { name: 'Mi usuario está bloqueado' }).click();
  await page.locator('#tt-ayuda-nombre').fill('Persona De Prueba');
  await page.locator('#tt-ayuda-telefono').fill('30012');
  await page.getByText('Debe tener exactamente 10 dígitos.').waitFor();

  // Enter dentro del formulario envía el caso, no el ingreso que está detrás.
  await page.locator('#tt-ayuda-telefono').fill('3001234567');
  const [respuesta] = await Promise.all([
    page.waitForResponse((r) => r.url().endsWith('/api/mesa-ayuda/casos')),
    page.locator('#tt-ayuda-telefono').press('Enter'),
  ]);
  assert.equal(respuesta.status(), 201);
  assert.deepEqual(respuesta.request().postDataJSON(), {
    motivo: 'USUARIO_BLOQUEADO',
    cedula,
    nombre: 'Persona De Prueba',
    telefono: '3001234567',
    detalle: '',
  });
  await page.getByText('Recibimos tu solicitud').waitFor();
  // Le dice a dónde llega el número de caso, sin decir si la cédula existe.
  await page.getByText('Si tu usuario tiene un correo registrado').waitFor();

  // Sigue en el ingreso y sin sesión: pedir ayuda no intenta entrar.
  await page.getByRole('button', { name: 'Cerrar' }).click();
  await page.locator('.ui.modal.visible').waitFor({ state: 'detached' });
  assert.equal(new URL(page.url()).pathname, '/');
  assert.deepEqual(ingresos, []);
  assert.equal(await page.locator('form input:visible').count(), 2);
  await context.close();
});
