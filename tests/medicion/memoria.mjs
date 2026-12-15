// Memoria de la pestaña durante un turno completo de un asesor de call center.
//
// Abre Gestión con una solicitud en curso y adelanta el reloj del navegador
// 8 horas en pasos de 10 segundos: se disparan los ~2 880 refrescos de la cola,
// los de "mis gestiones", el resumen por agente y la señal de vida de la
// gestión. Cada 5 minutos el asesor va a Búsqueda, consulta un cliente y
// vuelve, y cada 10 minutos entra una solicitud nueva a la cola. En cada hora
// se fuerza el recolector de memoria y se anota lo que queda vivo.
//
//   E2E_URL=http://127.0.0.1:4173 node medicion/memoria.mjs [--horas 8] [--celular] [--json salida.json]
//
// Termina con error si la memoria sigue creciendo después de la primera hora.

import { writeFileSync } from 'node:fs';

import { BASE, as, createSolicitud, sleep } from '../lib/api.mjs';
import { chromium, contexto, menu, pagina } from '../lib/navegador.mjs';

const flag = (name) => process.argv.includes(`--${name}`);
const arg = (name, def) => {
  const i = process.argv.indexOf(`--${name}`);
  return i > 0 ? process.argv[i + 1] : def;
};
const HORAS = Number(arg('horas', '8'));
const CELULAR = flag('celular');
const PASO_MS = 10_000;
const PASOS_POR_HORA = 3_600_000 / PASO_MS;

// El asesor arranca el turno con una solicitud en curso (así corre también la señal de vida).
const asesor = await as('asesorCallTigo');
let mine = await asesor.get('/api/gestion/mine');
let tomada = null;
if (!mine.body?.actual) {
  await createSolicitud({ nombre: 'Cliente Del Turno Simulado' });
  const toma = await asesor.post('/api/queue/take-next');
  if (toma.status !== 200) throw new Error(`no se pudo tomar una solicitud: ${toma.status} ${JSON.stringify(toma.body)}`);
  tomada = toma.body.solicitud.id;
}

const browser = await chromium.launch({ args: ['--js-flags=--expose-gc'] });
const context = await contexto(browser, { userKey: 'asesorCallTigo', celular: CELULAR });
// El celular se emula con su pantalla y su navegador; la red lenta no cambia la memoria.
const { page, cdp } = await pagina(context);
await cdp.send('Performance.enable');

const red = { peticiones: 0, sin_cambios: 0, con_datos: 0, errores: 0, kb: 0 };
const urls = new Map();
let enVuelo = 0;
cdp.on('Network.requestWillBeSent', (e) => {
  if (!new URL(e.request.url).pathname.startsWith('/api/')) return;
  urls.set(e.requestId, e.request.url);
  enVuelo += 1;
  red.peticiones += 1;
});
cdp.on('Network.responseReceived', (e) => {
  if (!urls.has(e.requestId)) return;
  if (e.response.status === 304) red.sin_cambios += 1;
  else if (e.response.status < 400) red.con_datos += 1;
  else red.errores += 1;
});
const termina = (e) => {
  if (!urls.delete(e.requestId)) return;
  enVuelo -= 1;
  red.kb += (e.encodedDataLength || 0) / 1024;
};
cdp.on('Network.loadingFinished', termina);
cdp.on('Network.loadingFailed', termina);
const erroresDePagina = [];
page.on('pageerror', (e) => erroresDePagina.push(String(e)));

/** Espera a que vuelvan las respuestas pendientes (reloj real, no el del navegador). */
async function quieta(max = 5000) {
  const fin = Date.now() + max;
  await sleep(2);
  while (enVuelo > 0 && Date.now() < fin) await sleep(2);
}

async function medir(hora) {
  await quieta();
  for (let i = 0; i < 3; i++) await cdp.send('HeapProfiler.collectGarbage');
  const { usedSize } = await cdp.send('Runtime.getHeapUsage');
  const { metrics } = await cdp.send('Performance.getMetrics');
  const m = Object.fromEntries(metrics.map((x) => [x.name, x.value]));
  return {
    hora,
    memoria_mb: Math.round((usedSize / 1048576) * 100) / 100,
    nodos: m.Nodes,
    oyentes: m.JSEventListeners,
    peticiones: red.peticiones,
    sin_cambios: red.sin_cambios,
    kb_descargados: Math.round(red.kb),
  };
}

await page.clock.install();
const cola = page.waitForResponse((r) => new URL(r.url()).pathname === '/api/queue');
await page.goto(`${BASE}/gestion`);
await cola;
await quieta();

const puntos = [await medir(0)];
const t0 = Date.now();
for (let hora = 1; hora <= HORAS; hora++) {
  for (let paso = 1; paso <= PASOS_POR_HORA; paso++) {
    await page.clock.runFor(PASO_MS);
    await quieta();
    // El asesor sigue trabajando: mueve el ratón (o toca la pantalla).
    if (paso % 6 === 0) await page.mouse.move(100 + (paso % 50), 200 + (paso % 30));
    if (paso % 30 === 0) {
      await menu(page, '/busqueda').click();
      const campo = page.getByPlaceholder(/Ej\.: 1032456789/);
      await campo.fill(paso % 60 === 0 ? 'MARIA' : '3001234567');
      const hallados = page.waitForResponse((r) => new URL(r.url()).pathname.startsWith('/api/search'));
      await campo.press('Enter');
      await hallados;
      await quieta();
      const otraVez = page.waitForResponse((r) => new URL(r.url()).pathname === '/api/queue');
      await menu(page, '/gestion').click();
      await otraVez;
      await quieta();
    }
    if (paso % 60 === 0) await createSolicitud({ nombre: 'Cliente Del Turno Simulado' });
  }
  puntos.push(await medir(hora));
}
const duracion = Math.round((Date.now() - t0) / 1000);
const sesionViva = await menu(page, '/gestion').isVisible();
await browser.close();
if (tomada) await asesor.post(`/api/gestion/${tomada}/devolver`, { observacion: 'Fin del turno simulado' });

console.log(`\nMemoria de la pestaña en un turno de ${HORAS} horas${CELULAR ? ' (celular)' : ''} contra ${BASE}\n`);
console.log('Hora   Memoria MB   Nodos   Oyentes   Peticiones   Sin cambios (304)   KB descargados');
for (const p of puntos) {
  console.log(
    `${String(p.hora).padStart(4)}   ${p.memoria_mb.toFixed(2).padStart(10)}   ${String(p.nodos).padStart(5)}   ${String(p.oyentes).padStart(7)}   ${String(p.peticiones).padStart(10)}   ${String(p.sin_cambios).padStart(17)}   ${String(p.kb_descargados).padStart(14)}`,
  );
}
// La primera hora incluye el calentamiento (código compilado, cachés). Desde
// ahí la memoria no debe subir: se compara la hora 1 con la última.
const base = puntos[Math.min(1, puntos.length - 1)];
const fin = puntos[puntos.length - 1];
const crecimiento = fin.memoria_mb - base.memoria_mb;
const porHora = crecimiento / Math.max(1, fin.hora - base.hora);
const estable = porHora < 0.15 && fin.nodos <= base.nodos * 1.1 && fin.oyentes <= base.oyentes * 1.1;
console.log(`\nDe la hora ${base.hora} a la ${fin.hora}: ${crecimiento >= 0 ? '+' : ''}${crecimiento.toFixed(2)} MB (${porHora.toFixed(3)} MB por hora), nodos ${base.nodos} → ${fin.nodos}, oyentes ${base.oyentes} → ${fin.oyentes}.`);
console.log(`Peticiones del turno: ${red.peticiones} (${red.sin_cambios} sin cambios, ${red.errores} con error), ${Math.round(red.kb)} KB descargados. Simulado en ${duracion} s.`);
if (erroresDePagina.length) console.log(`Errores de la página: ${erroresDePagina.length}\n  ${erroresDePagina.slice(0, 3).join('\n  ')}`);
if (!sesionViva) console.log('La sesión no llegó viva al final del turno.');
console.log(estable && sesionViva ? 'Memoria estable.' : 'LA MEMORIA NO ES ESTABLE.');
const json = arg('json', '');
if (json) writeFileSync(json, JSON.stringify({ url: BASE, celular: CELULAR, horas: HORAS, puntos, red, estable }, null, 2));
process.exit(estable && sesionViva && !erroresDePagina.length ? 0 : 1);
