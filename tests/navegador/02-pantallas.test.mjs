// Cada pantalla abre para su rol, con sus datos y sus estilos, sin errores y
// dentro del tiempo límite.

import assert from 'node:assert/strict';
import { after, before, test } from 'node:test';

import { BASE } from '../lib/api.mjs';
import { chromium, conTope, contexto, mediana, menu, pagina, reposo, ultimoCambio } from '../lib/navegador.mjs';

/** Tiempo máximo de una pantalla, del clic en el menú a quedar completa. */
const LIMITE_MS = Number(process.env.E2E_LIMITE_MS || 300);

const PANTALLAS = [
  { nombre: 'Formulario', user: 'asesorTiendaBogota', path: '/formulario', otra: '/busqueda', api: '/api/catalogs', texto: 'Nueva solicitud de cancelación' },
  { nombre: 'Gestión', user: 'asesorCallTigo', path: '/gestion', otra: '/busqueda', api: '/api/queue', texto: 'Cola de pendientes' },
  { nombre: 'Búsqueda', user: 'asesorTiendaBogota', path: '/busqueda', otra: '/formulario', api: '/api/search', buscar: '3001234567' },
  { nombre: 'Informes', user: 'lider', path: '/informes', otra: '/busqueda', api: '/api/reports/dashboard', texto: 'Informes de supervisión' },
  { nombre: 'Usuarios', user: 'lider', path: '/usuarios', otra: '/busqueda', api: '/api/users', texto: 'Nuevo usuario' },
  { nombre: 'Catálogos', user: 'lider', path: '/catalogos', otra: '/busqueda', api: '/api/catalogs/items' },
];

let browser;
before(async () => {
  browser = await chromium.launch();
}, { timeout: 60_000 });
after(() => browser?.close());

const datos = async (page, api) => {
  const r = await page.waitForResponse((x) => new URL(x.url()).pathname.startsWith(api) && x.status() < 400);
  // Un 304 no trae cuerpo: con las cabeceras ya llegó completa. Además, hay
  // máquinas (los ejecutores de GitHub) donde el navegador nunca avisa que esa
  // descarga terminó, aunque la página la recibe y sigue trabajando.
  if (r.status() !== 304) await conTope(r.finished(), 15000, `la respuesta de ${api}`);
};

for (const p of PANTALLAS) {
  test(`${p.nombre}: abre con sus datos, sin errores y en menos de ${LIMITE_MS} ms`, async (t) => {
    const context = await contexto(browser, { userKey: p.user });
    // Pase o falle, la pestaña se cierra: abierta seguiría refrescando la cola.
    t.after(() => context.close());
    const { page } = await pagina(context);
    const errores = [];
    const terceros = new Set();
    page.on('pageerror', (e) => errores.push(String(e)));
    page.on('console', (m) => m.type() === 'error' && !m.text().startsWith('Failed to load resource') && errores.push(m.text()));
    page.on('request', (r) => {
      const url = new URL(r.url());
      if (url.protocol.startsWith('http') && url.host !== new URL(BASE).host) terceros.add(url.host);
    });
    const abrir = async () => {
      if (!p.buscar) return;
      const campo = page.getByPlaceholder(/Ej\.: 1032456789/);
      await campo.fill(p.buscar);
      await campo.press('Enter');
    };

    await page.goto(BASE + p.otra);
    await reposo(page);
    const tiempos = [];
    for (let i = 0; i < 3; i++) {
      const llegaron = datos(page, p.api);
      const t0 = await conTope(page.evaluate(() => performance.now()), 15000, `${p.nombre}: leer el reloj de la página`);
      await menu(page, p.path).click();
      await abrir();
      await llegaron;
      tiempos.push((await ultimoCambio(page)) - t0);
      await menu(page, p.otra).click();
      await reposo(page);
      await ultimoCambio(page);
    }
    await menu(page, p.path).click();
    await abrir();
    await reposo(page);
    if (p.texto) assert.ok((await page.getByText(p.texto).count()) > 0, `falta "${p.texto}" en la pantalla`);

    // La interfaz no pide nada a terceros (ni fuentes ni scripts).
    assert.deepEqual([...terceros], []);
    assert.deepEqual(errores, []);
    // Los estilos de Semantic UI que usa la pantalla están en el paquete.
    const estilos = await page.evaluate(() => {
      const css = (sel, prop) => {
        const el = document.querySelector(sel);
        return el ? getComputedStyle(el)[prop] : null;
      };
      return {
        fuente: getComputedStyle(document.body).fontFamily,
        menu: css('.ui.menu', 'display'),
        boton: css('.ui.button:not(.disabled)', 'cursor'),
        icono: css('i.icon', 'fontFamily'),
        tabla: css('table.ui.table', 'borderCollapse'),
        desplegable: css('.ui.dropdown:not(.disabled)', 'cursor'),
      };
    });
    assert.match(estilos.fuente, /Lato/);
    assert.equal(estilos.menu, 'flex');
    if (estilos.boton !== null) assert.equal(estilos.boton, 'pointer');
    if (estilos.icono !== null) assert.match(estilos.icono, /Icons/i);
    if (estilos.tabla !== null) assert.equal(estilos.tabla, 'separate');
    if (estilos.desplegable !== null) assert.equal(estilos.desplegable, 'pointer');
    // Ninguna tabla pinta más de 100 filas de una vez.
    const filas = await page.evaluate(() => Math.max(0, ...[...document.querySelectorAll('tbody')].map((t) => t.querySelectorAll(':scope > tr').length)));
    assert.ok(filas <= 101, `una tabla pinta ${filas} filas`);

    const ms = Math.round(mediana(tiempos));
    assert.ok(ms < LIMITE_MS, `${p.nombre} tardó ${ms} ms (límite ${LIMITE_MS} ms)`);
  });
}

test('las fuentes y los íconos se sirven desde la plataforma y cargan', async () => {
  const context = await contexto(browser, { userKey: 'asesorCallTigo' });
  const { page } = await pagina(context);
  await page.goto(`${BASE}/gestion`);
  await reposo(page);
  const fuentes = await page.evaluate(async () => {
    await document.fonts.ready;
    return [...document.fonts].filter((f) => f.status === 'loaded').map((f) => f.family.replace(/["']/g, ''));
  });
  assert.ok(fuentes.includes('Lato'), `fuentes cargadas: ${fuentes.join(', ')}`);
  assert.ok(fuentes.some((f) => /Icons/i.test(f)), `fuentes cargadas: ${fuentes.join(', ')}`);
  await context.close();
});

test('las ventanas emergentes abren con su fondo y su formulario (Usuarios > Nuevo usuario)', async () => {
  const context = await contexto(browser, { userKey: 'lider' });
  const { page } = await pagina(context);
  await page.goto(`${BASE}/usuarios`);
  await page.getByRole('button', { name: 'Nuevo usuario' }).click();
  const modal = page.locator('.ui.modal.visible.active');
  await modal.waitFor();
  const estilo = await page.evaluate(() => ({
    fondo: getComputedStyle(document.querySelector('.ui.dimmer.visible.active')).position,
    ancho: document.querySelector('.ui.modal.visible.active').getBoundingClientRect().width,
  }));
  assert.equal(estilo.fondo, 'fixed');
  assert.ok(estilo.ancho > 300 && estilo.ancho < 1366, `ancho de la ventana: ${estilo.ancho}`);
  // El desplegable del rol abre su lista.
  await modal.locator('.ui.dropdown').first().click();
  await modal.locator('.ui.dropdown .menu.visible').first().waitFor();
  await context.close();
});
