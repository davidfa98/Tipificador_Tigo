// La bandeja de la mesa de ayuda en Usuarios: el Back de Accesos abre el caso,
// restablece la contraseña desde ahí mismo y lo cierra. La bandeja solo se
// consulta al abrirla: no queda preguntando sola.

import assert from 'node:assert/strict';
import { after, before, test } from 'node:test';

import { ACCESOS, BASE, call, desactivar, nuevoAsesorCall } from '../lib/api.mjs';
import { chromium, contexto, pagina, reposo } from '../lib/navegador.mjs';

let browser;
before(async () => {
  browser = await chromium.launch();
}, { timeout: 60_000 });
after(() => browser?.close());

test('el Back de Accesos atiende un caso desde Usuarios', async () => {
  const asesor = await nuevoAsesorCall('TIGO');
  const context = await contexto(browser, { userKey: ACCESOS });
  try {
    const pedido = await call('POST', '/api/mesa-ayuda/casos', {
      body: { motivo: 'USUARIO_BLOQUEADO', cedula: asesor.username, nombre: 'Persona De Prueba', telefono: '3001234567', correo: `persona.${asesor.username}@correo.com`, detalle: '' },
    });
    assert.equal(pedido.status, 201);

    const { page } = await pagina(context);
    const consultas = [];
    page.on('request', (r) => r.url().includes('/api/mesa-ayuda/bandeja') && r.method() === 'GET' && consultas.push(r.url()));
    await page.goto(`${BASE}/usuarios`);
    await page.getByRole('tab', { name: 'Usuarios' }).waitFor();
    await reposo(page);
    assert.equal(consultas.length, 0, 'la bandeja no se consulta hasta abrirla');

    await page.getByRole('tab', { name: 'Mesa de ayuda' }).click();
    const fila = page.getByRole('row').filter({ hasText: `Cédula ${asesor.username}` });
    await fila.waitFor();
    assert.match(await fila.innerText(), /Mi usuario está bloqueado/);
    await fila.getByRole('button', { name: 'Atender' }).click();

    const modal = page.locator('.ui.modal.visible');
    await modal.getByText('Cuenta en la plataforma').waitFor();
    // El correo de la persona y cómo va su aviso de recibido.
    await modal.getByText(`persona.${asesor.username}@correo.com`).waitFor();
    await modal.getByText('Aviso de recibido').waitFor();
    // El encabezado lleva el número de caso que la persona recibió.
    assert.match(await modal.locator('.header').first().innerText(), /Caso MA-\d{6}/);
    await modal.getByText('Antes de cambiar algo confirma que es la persona').waitFor();
    await modal.getByRole('button', { name: /^Restablecer contraseña/ }).click();
    await page.locator('.ui.modal.visible').getByRole('button', { name: 'Restablecer', exact: true }).click();
    await modal.getByText('Contraseña temporal').waitFor();
    const temporal = (await modal.locator('.tt-credentials code').nth(1).innerText()).trim();
    assert.ok(temporal.length >= 8);
    // La nota de cierre queda escrita con lo que se hizo.
    assert.match(await page.locator('#tt-ayuda-nota').inputValue(), /Contraseña restablecida/);

    const [cierre] = await Promise.all([
      page.waitForResponse((r) => r.url().endsWith('/cerrar')),
      modal.getByRole('button', { name: 'Cerrar caso' }).click(),
    ]);
    assert.equal(cierre.status(), 200);
    await modal.getByText('Nota de cierre').waitFor();
    await modal.getByRole('button', { name: 'Salir' }).click();
    await page.locator('.ui.modal.visible').waitFor({ state: 'detached' });
    await fila.waitFor({ state: 'detached' });

    // Con la bandeja abierta tampoco pregunta sola.
    const antes = consultas.length;
    await page.waitForTimeout(3000);
    assert.equal(consultas.length, antes, 'la bandeja solo se actualiza con el botón');

    // La persona entra con la contraseña que se le dictó.
    const ingreso = await call('POST', '/api/auth/login', { body: { username: asesor.username, password: temporal } });
    assert.equal(ingreso.status, 200);
  } finally {
    await context.close();
    await desactivar(ACCESOS, asesor.id);
  }
});
