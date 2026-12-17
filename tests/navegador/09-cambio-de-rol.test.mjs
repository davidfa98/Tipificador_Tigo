// Cambio de rol de un usuario que ya existe, visto desde el navegador: solo el
// Administrador tiene el selector de rol al editar, y al elegir otro rol la
// pantalla pide lo que ese rol necesita.

import assert from 'node:assert/strict';
import { after, before, test } from 'node:test';

import { BASE, desactivar, nuevoAsesorCall } from '../lib/api.mjs';
import { chromium, contexto, pagina } from '../lib/navegador.mjs';

let browser;
const creados = [];
before(async () => {
  browser = await chromium.launch();
}, { timeout: 60_000 });
after(async () => {
  await browser?.close();
  await desactivar('admin', ...creados);
});

/** Abre Usuarios, busca la cédula y abre la edición de ese usuario. */
async function editar(page, cedula) {
  await page.goto(`${BASE}/usuarios`);
  await page.locator('#tt-usuarios-buscar').fill(cedula);
  const fila = page.locator('tr', { hasText: cedula });
  await fila.getByRole('button', { name: 'Editar' }).click();
  await page.locator('#tt-usuarios-editar-nombre').waitFor();
  return fila;
}

const elegir = async (page, campo, texto) => {
  await page.locator(campo).click();
  await page.locator(`${campo} [role="option"]`, { hasText: texto }).first().click();
};

test('el Administrador cambia el rol al editar un usuario', async () => {
  const persona = await nuevoAsesorCall('TIGO');
  creados.push(persona.id);
  const context = await contexto(browser, { userKey: 'admin' });
  const { page } = await pagina(context);
  const guardar = page.getByRole('button', { name: 'Guardar cambios' });

  // El selector muestra el rol actual y ofrece todos los roles.
  const fila = await editar(page, persona.username);
  assert.equal((await page.locator('#tt-usuarios-editar-rol .divider.text').innerText()).trim(), 'Asesor Call Center');
  assert.equal(await page.locator('#tt-usuarios-editar-aviso-rol').count(), 0, 'sin cambiar el rol no hay aviso');
  await page.locator('#tt-usuarios-editar-rol').click();
  assert.deepEqual(
    (await page.locator('#tt-usuarios-editar-rol [role="option"]').allInnerTexts()).map((r) => r.trim()),
    ['Administrador', 'Líder', 'Back de Accesos', 'Supervisor Call', 'Supervisor Tienda', 'Asesor Call Center', 'Asesor Tienda'],
  );
  // De Asesor Call a Supervisor Call: conserva entidad y operación, y avisa lo que pasa.
  await page.locator('#tt-usuarios-editar-rol [role="option"]', { hasText: 'Supervisor Call' }).click();
  const aviso = await page.locator('#tt-usuarios-editar-aviso-rol').innerText();
  assert.match(aviso, /de Asesor Call Center a Supervisor Call/);
  assert.match(aviso, /Se cierran sus sesiones/);
  assert.equal((await page.locator('#tt-usuarios-editar-entidad-call .divider.text').innerText()).trim(), 'Emtelco');
  assert.equal((await page.locator('#tt-usuarios-editar-entidad .divider.text').innerText()).trim(), 'Tigo');
  await guardar.click();
  await page.locator('#tt-usuarios-editar-nombre').waitFor({ state: 'detached' });
  await fila.getByText('Supervisor Call', { exact: true }).waitFor();

  // A un rol de tienda: pide regional y tienda, y no deja guardar sin ellas.
  await fila.getByRole('button', { name: 'Editar' }).click();
  await elegir(page, '#tt-usuarios-editar-rol', 'Asesor Tienda');
  await page.locator('#tt-usuarios-editar-regional').waitFor();
  assert.equal(await page.locator('#tt-usuarios-editar-entidad-call, #tt-usuarios-editar-entidad').count(), 0, 'un rol de tienda no lleva entidad');
  assert.ok(await guardar.isDisabled(), 'sin tienda no se puede guardar');
  await elegir(page, '#tt-usuarios-editar-regional', 'Bogota');
  if (await guardar.isDisabled()) {
    await page.locator('#tt-usuarios-editar-tienda').click();
    await page.locator('#tt-usuarios-editar-tienda [role="option"]').first().click();
  }
  await guardar.click();
  await page.locator('#tt-usuarios-editar-nombre').waitFor({ state: 'detached' });
  await fila.getByText('Asesor Tienda', { exact: true }).waitFor();
  assert.match(await fila.innerText(), /Regional Bogota/);

  // De vuelta a Call Center: pide entidad y operación.
  await fila.getByRole('button', { name: 'Editar' }).click();
  await elegir(page, '#tt-usuarios-editar-rol', 'Asesor Call Center');
  await page.locator('#tt-usuarios-editar-entidad-call').waitFor();
  assert.equal(await page.locator('#tt-usuarios-editar-regional').count(), 0);
  assert.ok(await guardar.isDisabled(), 'sin entidad ni operación no se puede guardar');
  // Un Asesor Call no puede quedar en la entidad general.
  await page.locator('#tt-usuarios-editar-entidad-call').click();
  const entidades = (await page.locator('#tt-usuarios-editar-entidad-call [role="option"]').allInnerTexts()).map((e) => e.trim());
  assert.ok(entidades.includes('ABAI') && !entidades.some((e) => e.startsWith('Tigo')), `entidades para un asesor: ${entidades}`);
  await page.locator('#tt-usuarios-editar-entidad-call [role="option"]', { hasText: 'ABAI' }).click();
  await elegir(page, '#tt-usuarios-editar-entidad', 'Coltel');
  await guardar.click();
  await page.locator('#tt-usuarios-editar-nombre').waitFor({ state: 'detached' });
  await fila.getByText('Asesor Call Center', { exact: true }).waitFor();
  assert.match(await fila.innerText(), /ABAI/);
  await context.close();
});

test('el Líder y el Back de Accesos editan usuarios sin el selector de rol', async () => {
  const persona = await nuevoAsesorCall('TIGO');
  creados.push(persona.id);
  for (const quien of ['lider', 'back']) {
    const context = await contexto(browser, { userKey: quien });
    const { page } = await pagina(context);
    await editar(page, persona.username);
    await page.locator('#tt-usuarios-editar-entidad-call').waitFor();
    assert.equal(await page.locator('#tt-usuarios-editar-rol').count(), 0, `${quien} no cambia el rol`);
    await context.close();
  }
});
