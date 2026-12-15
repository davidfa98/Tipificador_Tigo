// Ayudas para las pruebas y mediciones en el navegador (Playwright).

import { createRequire } from 'node:module';

import { BASE, USERS, login } from './api.mjs';

const require = createRequire(import.meta.url);
/** Playwright: el instalado en tests/node_modules o el global de la máquina. */
export const { chromium, devices } = require('playwright');

/** Red y procesador de un celular de gama media con datos (4G lento). */
export const CELULAR = {
  device: devices['Pixel 7'],
  network: { offline: false, latency: 150, downloadThroughput: (1.6 * 1024 * 1024) / 8, uploadThroughput: (750 * 1024) / 8 },
  cpu: 4,
};

/**
 * Abre un contexto del navegador. Con userKey queda con la sesión de ese
 * usuario de prueba: se le entrega la cookie de sesión de un ingreso hecho por
 * la API (incluida la verificación en dos pasos), y la interfaz la renueva
 * sola al cargar, como cuando alguien vuelve a abrir la pestaña.
 */
export async function contexto(browser, { userKey, celular = false } = {}) {
  const context = await browser.newContext(celular ? { ...CELULAR.device } : { viewport: { width: 1366, height: 768 } });
  if (userKey) {
    const session = await login(USERS[userKey] || userKey);
    const [name, ...rest] = session.cookie.split('=');
    await context.addCookies([{ name, value: rest.join('='), url: `${BASE}/api/auth`, httpOnly: true, sameSite: 'Strict' }]);
  }
  return context;
}

/**
 * Abre una pestaña y devuelve { page, cdp }. Con celular: true le aplica la red
 * y el procesador de un celular. Todo lo que no sea la plataforma (por ejemplo
 * Google Fonts) se corta para que el resultado no dependa de la red de esta
 * máquina; se corta por CDP y no con page.route porque route apaga la caché
 * del navegador y las recargas dejarían de parecerse a las de un usuario.
 */
export async function pagina(context, { celular = false } = {}) {
  const page = await context.newPage();
  // Anota cuándo quedó pintado el último cambio de la pantalla (ver ultimoCambio):
  // el segundo cuadro después de tocar el DOM, cuando el navegador ya calculó
  // estilos, acomodó y pintó.
  await page.addInitScript(() => {
    const w = window;
    w.__cambio = 0;
    w.__pintado = 0;
    w.__pintando = false;
    new MutationObserver((cambios) => {
      w.__cambio = performance.now();
      // Qué fue lo último que cambió, para decirlo si la pantalla no se aquieta.
      const c = cambios[cambios.length - 1];
      const el = c.target.nodeType === 1 ? c.target : c.target.parentElement;
      w.__ultimo = `${c.type}${c.attributeName ? ` ${c.attributeName}` : ''} en <${el?.tagName?.toLowerCase() ?? '?'} class="${el?.className ?? ''}">`;
      if (w.__pintando) return;
      w.__pintando = true;
      requestAnimationFrame(() =>
        requestAnimationFrame(() => {
          w.__pintando = false;
          w.__pintado = performance.now();
        }),
      );
    }).observe(document, { subtree: true, childList: true, attributes: true, characterData: true });
  });
  const cdp = await context.newCDPSession(page);
  await cdp.send('Network.enable');
  await cdp.send('Network.setBlockedURLs', { urls: ['*fonts.googleapis.com*', '*fonts.gstatic.com*', '*challenges.cloudflare.com*'] });
  if (celular) {
    await cdp.send('Network.emulateNetworkConditions', CELULAR.network);
    await cdp.send('Emulation.setCPUThrottlingRate', { rate: CELULAR.cpu });
  }
  return { page, cdp };
}

/**
 * Espera a que la pantalla deje de cambiar (`quieto` ms sin tocar el DOM) y
 * devuelve el instante, en el reloj de la página, en que quedó pintado el
 * último cambio. Sirve para medir "hasta que la pantalla está completa" sin
 * depender de qué muestra cada una. Si en `max` ms no se aquieta, falla
 * diciendo por qué.
 */
export async function ultimoCambio(page, quieto = 150, max = 15000) {
  const estado = page.evaluate(
    ({ q, tope }) =>
      new Promise((resolve) => {
        const w = window;
        const t0 = performance.now();
        const revisar = () => {
          const ahora = performance.now();
          if (!w.__pintando && ahora - w.__cambio >= q) return resolve({ pintado: w.__pintado });
          // Nunca se espera para siempre: se dice qué la mantiene cambiando.
          if (ahora - t0 >= tope) {
            return resolve({
              motivo: w.__pintando
                ? `el navegador no pinta cuadros (pestaña ${document.visibilityState})`
                : `lo último que cambió, hace ${Math.round(ahora - w.__cambio)} ms: ${w.__ultimo}`,
            });
          }
          setTimeout(revisar, 16);
        };
        revisar();
      }),
    { q: quieto, tope: max },
  );
  // Si la página dejó de responder, la consulta de arriba tampoco vuelve.
  const r = await conTope(estado, max + 5000, `la pantalla ${new URL(page.url()).pathname} dejó de responder: consultar su estado`);
  if (r.motivo) throw new Error(`la pantalla ${new URL(page.url()).pathname} no se aquietó en ${max} ms: ${r.motivo}`);
  return r.pintado;
}

/**
 * Espera a que la página deje de pedir cosas: pasa `ms` sin peticiones nuevas
 * y sin respuestas pendientes. (No se usa "networkidle" porque una respuesta
 * que la página no lee nunca cuenta como terminada.)
 */
export function reposo(page, ms = 400, max = 15000) {
  return new Promise((resolve) => {
    let pendientes = 0;
    let timer = null;
    const fin = () => {
      clearTimeout(timer);
      clearTimeout(tope);
      page.off('request', alPedir);
      page.off('response', alResponder);
      page.off('requestfailed', alResponder);
      resolve();
    };
    const armar = () => {
      clearTimeout(timer);
      if (pendientes <= 0) timer = setTimeout(fin, ms);
    };
    const alPedir = () => { pendientes += 1; clearTimeout(timer); };
    const alResponder = () => { pendientes -= 1; armar(); };
    const tope = setTimeout(fin, max);
    page.on('request', alPedir);
    page.on('response', alResponder);
    page.on('requestfailed', alResponder);
    armar();
  });
}

/** Espera lo que tarde la promesa, pero nunca más de `ms`: pasado ese tiempo falla diciendo qué no terminó. */
export function conTope(promesa, ms, que) {
  let timer;
  const tope = new Promise((_, rechazar) => {
    timer = setTimeout(() => rechazar(new Error(`${que} no terminó en ${ms} ms`)), ms);
  });
  return Promise.race([promesa, tope]).finally(() => clearTimeout(timer));
}

/** Enlace del menú visible (arriba en escritorio, abajo en celular). */
export function menu(page, path) {
  return page.locator(`a[href="${path}"]:visible`).first();
}

export const mediana = (xs) => {
  const s = [...xs].sort((a, b) => a - b);
  return s.length ? s[Math.floor(s.length / 2)] : 0;
};
