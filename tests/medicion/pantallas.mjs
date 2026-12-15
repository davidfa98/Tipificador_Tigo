// Mide cada pantalla en un navegador real: el peso de la carga inicial (JS,
// CSS, fuentes, imágenes), el tiempo del ingreso y el tiempo de cada pantalla
// desde el clic en el menú hasta que sus datos están pintados y la pantalla
// deja de cambiar.
//
//   E2E_URL=http://127.0.0.1:4173 node medicion/pantallas.mjs [--veces 5] [--celular] [--json salida.json]
//
// --celular emula un celular de gama media con datos lentos (150 ms de
// latencia, 1,6 Mbps de bajada y un procesador 4 veces más lento).

import { writeFileSync } from 'node:fs';

import { BASE, PASSWORD, USERS } from '../lib/api.mjs';
import { chromium, conTope, contexto, mediana, menu, pagina, reposo, ultimoCambio } from '../lib/navegador.mjs';

const flag = (name) => process.argv.includes(`--${name}`);
const arg = (name, def) => {
  const i = process.argv.indexOf(`--${name}`);
  return i > 0 ? process.argv[i + 1] : def;
};
const VECES = Number(arg('veces', '5'));
const CELULAR = flag('celular');
const LIMITE_MS = 300;

/** Pantallas: quién la abre, por dónde entra y qué respuesta trae sus datos. */
const PANTALLAS = [
  { nombre: 'Formulario', user: 'asesorTiendaBogota', path: '/formulario', otra: '/busqueda', api: '/api/catalogs' },
  { nombre: 'Gestión', user: 'asesorCallTigo', path: '/gestion', otra: '/busqueda', api: '/api/queue' },
  { nombre: 'Búsqueda', user: 'asesorTiendaBogota', path: '/busqueda', otra: '/formulario', buscar: 'MARIA', api: '/api/search' },
  { nombre: 'Informes', user: 'lider', path: '/informes', otra: '/busqueda', api: '/api/reports/dashboard' },
  { nombre: 'Usuarios', user: 'lider', path: '/usuarios', otra: '/busqueda', api: '/api/users' },
  { nombre: 'Catálogos', user: 'lider', path: '/catalogos', otra: '/busqueda', api: '/api/catalogs/items' },
];

/** La respuesta que trae los datos de la pantalla, ya descargada completa. */
const respuesta = async (page, api) => {
  const r = await page.waitForResponse((x) => new URL(x.url()).pathname.startsWith(api) && x.status() < 400, { timeout: 30000 });
  // Un 304 no trae cuerpo: con las cabeceras ya llegó completa.
  if (r.status() !== 304) await conTope(r.finished(), 15000, `la respuesta de ${api}`);
};

/** Carga inicial sin nada en caché: tiempo hasta ver el ingreso y peso por tipo. */
async function cargaInicial(browser) {
  const tiempos = [];
  const fcps = [];
  let peso = null;
  for (let i = 0; i < VECES; i++) {
    const context = await contexto(browser, { celular: CELULAR });
    const { page, cdp } = await pagina(context, { celular: CELULAR });
    const urls = new Map();
    const bytes = {};
    const externas = new Set();
    let peticiones = 0;
    // El peso se clasifica por lo que es cada archivo, no por cómo se pidió
    // (el logo se descarga una vez con fetch y se deja en memoria).
    const clase = (url) => {
      const path = new URL(url).pathname;
      if (path.startsWith('/api/')) return 'api';
      if (/\.m?js$/.test(path)) return 'js';
      if (/\.css$/.test(path)) return 'css';
      if (/\.(woff2?|ttf|eot|otf)$/.test(path)) return 'fuentes';
      if (/\.(png|jpe?g|gif|svg|webp|ico)$/.test(path)) return 'imagenes';
      return 'html';
    };
    cdp.on('Network.requestWillBeSent', (e) => {
      const url = new URL(e.request.url);
      if (!url.protocol.startsWith('http')) return;
      peticiones += 1;
      urls.set(e.requestId, e.request.url);
      if (url.host !== new URL(BASE).host) externas.add(url.host);
    });
    cdp.on('Network.loadingFinished', (e) => {
      const url = urls.get(e.requestId);
      if (!url) return;
      const t = clase(url);
      bytes[t] = (bytes[t] || 0) + e.encodedDataLength;
    });
    const quieta = reposo(page, 600);
    await page.goto(BASE, { waitUntil: 'commit' });
    await page.getByPlaceholder('Solo números, sin puntos').waitFor({ state: 'visible' });
    tiempos.push(await ultimoCambio(page));
    await quieta;
    await page.evaluate(() => document.fonts.ready);
    await reposo(page, 300);
    fcps.push(await page.evaluate(() => performance.getEntriesByName('first-contentful-paint')[0]?.startTime ?? 0));
    peso = { peticiones, externas: [...externas], bytes: { ...bytes } };
    if (process.env.DEPURAR) console.error(peso);
    await context.close();
  }
  const kb = (t) => Math.round(((peso.bytes[t] || 0) / 1024) * 10) / 10;
  return {
    ms: mediana(tiempos),
    primer_pintado_ms: mediana(fcps),
    peticiones: peso.peticiones,
    peticiones_a_terceros: peso.externas,
    kb: {
      html: kb('html'), js: kb('js'), css: kb('css'), fuentes: kb('fuentes'), imagenes: kb('imagenes'), api: kb('api'),
      total: Math.round((Object.values(peso.bytes).reduce((a, b) => a + b, 0) / 1024) * 10) / 10,
    },
  };
}

/** Ingreso con cédula y contraseña, desde el clic hasta ver la primera pantalla con datos. */
async function ingreso(browser) {
  const tiempos = [];
  for (let i = 0; i < VECES; i++) {
    const context = await contexto(browser, { celular: CELULAR });
    const { page } = await pagina(context, { celular: CELULAR });
    await page.goto(BASE);
    await page.getByPlaceholder('Solo números, sin puntos').fill(USERS.asesorCallTigo);
    await page.locator('input[type="password"]').fill(PASSWORD);
    const datos = respuesta(page, '/api/queue');
    const t0 = await page.evaluate(() => performance.now());
    await page.locator('button[type="submit"]').click();
    await datos;
    tiempos.push((await ultimoCambio(page)) - t0);
    // Se cierra la sesión para no dejar sesiones abiertas de la medición.
    await page.evaluate(() => fetch('/api/auth/logout', { method: 'POST', headers: { 'X-TT-Client': 'web' } }));
    await context.close();
  }
  return { ms: mediana(tiempos) };
}

async function pantalla(browser, p) {
  const context = await contexto(browser, { userKey: p.user, celular: CELULAR });
  const { page } = await pagina(context, { celular: CELULAR });
  const errores = [];
  page.on('console', (m) => m.type() === 'error' && errores.push(m.text()));
  page.on('pageerror', (e) => errores.push(String(e)));

  const abrir = async () => {
    if (!p.buscar) return;
    const campo = page.getByPlaceholder(/Ej\.: 1032456789/);
    await campo.fill(p.buscar);
    await campo.press('Enter');
  };

  // 1. Abrir la pantalla escribiendo su dirección (con los archivos ya en caché).
  const directo = [];
  for (let i = 0; i < VECES + 1; i++) {
    const datos = respuesta(page, p.api);
    await page.goto(BASE + p.path, { waitUntil: 'commit' });
    if (p.buscar) await page.getByPlaceholder(/Ej\.: 1032456789/).waitFor();
    const t0 = p.buscar ? await page.evaluate(() => performance.now()) : 0;
    await abrir();
    await datos;
    const t = (await ultimoCambio(page)) - t0;
    if (i > 0) directo.push(t); // la primera llena la caché del navegador
  }

  // 2. Llegar desde otra pantalla con un clic en el menú, que es lo habitual.
  const clic = [];
  for (let i = 0; i < VECES; i++) {
    await menu(page, p.otra).click();
    await page.waitForURL(`**${p.otra}`);
    await reposo(page);
    await ultimoCambio(page);
    const datos = respuesta(page, p.api);
    const t0 = await page.evaluate(() => performance.now());
    await menu(page, p.path).click();
    await abrir();
    await datos;
    clic.push((await ultimoCambio(page)) - t0);
  }
  await reposo(page);
  const nodos = await page.evaluate(() => document.querySelectorAll('*').length);
  await context.close();
  return { directo_ms: mediana(directo), clic_ms: mediana(clic), nodos, errores };
}

const browser = await chromium.launch();
const resultado = { url: BASE, celular: CELULAR, veces: VECES, fecha: new Date().toISOString(), pantallas: {} };
resultado.carga_inicial = await cargaInicial(browser);
resultado.ingreso = await ingreso(browser);
for (const p of PANTALLAS) resultado.pantallas[p.nombre] = await pantalla(browser, p);
await browser.close();

const r = (n) => String(Math.round(n)).padStart(6);
const c = resultado.carga_inicial;
console.log(`\nMedición en navegador contra ${BASE}${CELULAR ? ' (celular con datos lentos)' : ''}, mediana de ${VECES}\n`);
console.log(`Carga inicial (Ingreso, sin caché): ${Math.round(c.ms)} ms hasta ver el formulario; primer pintado a los ${Math.round(c.primer_pintado_ms)} ms`);
console.log(`  ${c.peticiones} peticiones, ${c.kb.total} KB en total: JS ${c.kb.js} KB, CSS ${c.kb.css} KB, fuentes ${c.kb.fuentes} KB, logo e imágenes ${c.kb.imagenes} KB, HTML ${c.kb.html} KB`);
console.log(`  Peticiones a terceros: ${c.peticiones_a_terceros.length ? c.peticiones_a_terceros.join(', ') : 'ninguna'}`);
console.log(`Ingreso (clic en Ingresar hasta ver la cola): ${Math.round(resultado.ingreso.ms)} ms\n`);
console.log('Pantalla      Clic en el menú ms   Abrir directo ms   Nodos');
let lentas = 0;
for (const [nombre, m] of Object.entries(resultado.pantallas)) {
  const lenta = m.clic_ms > LIMITE_MS;
  if (lenta) lentas += 1;
  console.log(`${nombre.padEnd(12)} ${r(m.clic_ms)}${lenta ? ' !' : '  '}             ${r(m.directo_ms)}          ${r(m.nodos)}${m.errores.length ? `   errores: ${m.errores.length}` : ''}`);
  for (const e of m.errores.slice(0, 3)) console.log(`    ${e.slice(0, 160)}`);
}
console.log(lentas ? `\n${lentas} pantalla(s) por encima de ${LIMITE_MS} ms.` : `\nNinguna pantalla por encima de ${LIMITE_MS} ms.`);
const json = arg('json', '');
if (json) writeFileSync(json, JSON.stringify(resultado, null, 2));
