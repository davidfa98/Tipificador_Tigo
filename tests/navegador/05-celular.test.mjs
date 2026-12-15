// En un celular las pantallas de trabajo caben sin desplazamiento horizontal y
// el menú queda abajo, al alcance del pulgar.

import assert from 'node:assert/strict';
import { after, before, test } from 'node:test';

import { BASE } from '../lib/api.mjs';
import { chromium, contexto, pagina, reposo } from '../lib/navegador.mjs';

let browser;
before(async () => {
  browser = await chromium.launch();
}, { timeout: 60_000 });
after(() => browser?.close());

const CASOS = [
  { nombre: 'Formulario', user: 'asesorTiendaBogota', path: '/formulario', texto: 'Nueva solicitud de cancelación' },
  { nombre: 'Gestión', user: 'asesorCallTigo', path: '/gestion', texto: 'Cola de pendientes' },
  { nombre: 'Búsqueda', user: 'asesorTiendaBogota', path: '/busqueda' },
  { nombre: 'Informes', user: 'supCallTigo', path: '/informes', texto: 'Informes de supervisión' },
];

for (const c of CASOS) {
  test(`${c.nombre} en celular: cabe en la pantalla y muestra el menú inferior`, async () => {
    const context = await contexto(browser, { userKey: c.user, celular: true });
    const { page } = await pagina(context);
    const errores = [];
    page.on('pageerror', (e) => errores.push(String(e)));
    await page.goto(BASE + c.path);
    if (c.texto) await page.getByText(c.texto).first().waitFor();
    await reposo(page);
    const medidas = await page.evaluate(() => ({
      ancho: window.innerWidth,
      contenido: document.documentElement.scrollWidth,
      menu: [...document.querySelectorAll('.tt-bottomnav-item')].filter((a) => a.getBoundingClientRect().height > 0).length,
    }));
    assert.ok(medidas.contenido <= medidas.ancho + 1, `el contenido mide ${medidas.contenido} px en una pantalla de ${medidas.ancho} px`);
    assert.ok(medidas.menu >= 2, 'falta el menú inferior');
    assert.deepEqual(errores, []);
    await context.close();
  });
}
