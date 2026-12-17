// Seguridad vista desde el navegador: el menú y las rutas de cada rol, texto
// malicioso que se muestra como texto, y la plataforma metida en un marco.

import assert from 'node:assert/strict';
import { after, before, test } from 'node:test';

import { BASE, as, createSolicitud } from '../lib/api.mjs';
import { chromium, contexto, pagina, reposo } from '../lib/navegador.mjs';

let browser;
before(async () => {
  browser = await chromium.launch();
}, { timeout: 60_000 });
after(() => browser?.close());

const enlaces = (page) => page.evaluate(() => [...new Set([...document.querySelectorAll('a[href^="/"]')].map((a) => a.getAttribute('href')))].filter((h) => h !== '/').sort());

test('el asesor de tienda no ve Gestión, ni por el menú ni por la dirección', async () => {
  const context = await contexto(browser, { userKey: 'asesorTiendaBogota' });
  const { page } = await pagina(context);
  const gestion = [];
  page.on('request', (r) => /\/api\/(queue|gestion)/.test(r.url()) && gestion.push(r.url()));
  await page.goto(`${BASE}/formulario`);
  await page.getByText('Nueva solicitud de cancelación').waitFor();
  assert.deepEqual(await enlaces(page), ['/busqueda', '/formulario']);
  for (const ruta of ['/gestion', '/informes', '/usuarios', '/catalogos']) {
    await page.goto(BASE + ruta);
    await page.waitForURL('**/formulario');
  }
  await reposo(page);
  assert.deepEqual(gestion, [], 'la pantalla de un asesor de tienda no llama a la cola ni a la gestión');
  await context.close();
});

test('el Supervisor Tienda consulta e informa, pero no gestiona usuarios ni catálogos', async () => {
  const context = await contexto(browser, { userKey: 'supTiendaBogota' });
  const { page } = await pagina(context);
  const usuarios = [];
  page.on('request', (r) => /\/api\/users/.test(r.url()) && usuarios.push(r.url()));
  await page.goto(`${BASE}/informes`);
  await page.getByText('Informes de operación').waitFor();
  assert.deepEqual(await enlaces(page), ['/busqueda', '/informes']);
  for (const ruta of ['/usuarios', '/gestion', '/catalogos']) {
    await page.goto(BASE + ruta);
    await page.waitForURL('**/informes');
  }
  await reposo(page);
  assert.equal(await page.getByText('Nuevo usuario').count(), 0);
  assert.deepEqual(usuarios, [], 'la pantalla del Supervisor Tienda no llama a la lista de usuarios');
  await context.close();
});

test('el Supervisor Call crea y consulta asesores de su entidad, sin editarlos ni ver la mesa de ayuda', async () => {
  const context = await contexto(browser, { userKey: 'supCallTigo' });
  const { page } = await pagina(context);
  const ajenas = [];
  page.on('request', (r) => /\/api\/(mesa-ayuda\/bandeja|permissions|mfa\/(settings|users|audit)|queue|gestion)/.test(r.url()) && ajenas.push(r.url()));
  await page.goto(`${BASE}/informes`);
  await page.getByText('Informes de operación').waitFor();
  assert.deepEqual(await enlaces(page), ['/busqueda', '/informes', '/usuarios']);
  for (const ruta of ['/gestion', '/catalogos', '/formulario']) {
    await page.goto(BASE + ruta);
    await page.waitForURL('**/informes');
  }
  await page.goto(`${BASE}/usuarios`);
  await page.getByRole('button', { name: 'Nuevo usuario' }).waitFor();
  await page.locator('table tbody tr').first().waitFor();
  // Solo la lista: ni Mesa de ayuda, ni permisos, ni verificación en dos pasos.
  assert.equal(await page.getByRole('tab').count(), 0);
  // La lista es de consulta: sin Editar, Restablecer contraseña ni Desactivar.
  for (const accion of ['Editar', 'Restablecer contraseña', 'Desactivar', 'Activar']) {
    assert.equal(await page.getByRole('button', { name: accion, exact: true }).count(), 0, `el Supervisor Call ve el botón ${accion}`);
  }
  // Sin filtros para salirse de su entidad o de su operación.
  assert.equal(await page.locator('#tt-usuarios-filtro-entidad-call, #tt-usuarios-filtro-entidad').count(), 0);
  const filas = await page.locator('table tbody tr').allInnerTexts();
  for (const fila of filas) assert.match(fila, /Asesor Call Center[\s\S]*Emtelco[\s\S]*Operación Tigo/, `fila fuera de su alcance: ${fila}`);
  // Al crear, el rol, la entidad y la operación ya vienen puestos y no se cambian.
  await page.getByRole('button', { name: 'Nuevo usuario' }).click();
  await page.locator('#tt-usuarios-entidad-call').waitFor();
  assert.equal((await page.locator('#tt-usuarios-rol').innerText()).trim(), 'Asesor Call Center');
  assert.equal((await page.locator('#tt-usuarios-entidad-call').innerText()).trim(), 'Emtelco');
  assert.equal((await page.locator('#tt-usuarios-entidad').innerText()).trim(), 'Tigo');
  assert.equal(await page.locator('#tt-usuarios-entidad-call.disabled').count(), 1, 'la entidad no se puede cambiar');
  assert.equal(await page.locator('#tt-usuarios-entidad.disabled').count(), 1, 'la operación no se puede cambiar');
  await reposo(page);
  assert.deepEqual(ajenas, [], 'la pantalla del Supervisor Call no llama a la mesa de ayuda ni a otros módulos');
  await context.close();
});

test('el Back de Accesos solo ve Usuarios, y desde ahí crea supervisores y asesores', async () => {
  const context = await contexto(browser, { userKey: 'back' });
  const { page } = await pagina(context);
  const ajenas = [];
  page.on('request', (r) => /\/api\/(queue|gestion|search|reports|permissions|mfa\/(settings|users|audit))/.test(r.url()) && ajenas.push(r.url()));
  await page.goto(`${BASE}/`);
  await page.waitForURL('**/usuarios');
  await page.getByRole('button', { name: 'Nuevo usuario' }).waitFor();
  assert.deepEqual(await enlaces(page), ['/usuarios']);
  for (const ruta of ['/formulario', '/gestion', '/busqueda', '/informes', '/catalogos']) {
    await page.goto(BASE + ruta);
    await page.waitForURL('**/usuarios');
  }
  // La lista de usuarios y la bandeja de la mesa de ayuda: sin Roles y
  // permisos ni Verificación en dos pasos.
  await page.getByRole('button', { name: 'Nuevo usuario' }).waitFor();
  assert.deepEqual(await page.getByRole('tab').allInnerTexts(), ['Usuarios', 'Mesa de ayuda']);
  // El formulario ofrece los cuatro roles de la operación y deja elegir entidad o regional.
  await page.getByRole('button', { name: 'Nuevo usuario' }).click();
  await page.locator('#tt-usuarios-rol').click();
  const roles = await page.locator('#tt-usuarios-rol [role="option"]').allInnerTexts();
  assert.deepEqual(roles.map((r) => r.trim()).sort(), ['Asesor Call Center', 'Asesor Tienda', 'Supervisor Call', 'Supervisor Tienda']);
  await page.locator('#tt-usuarios-rol [role="option"]', { hasText: 'Asesor Call Center' }).click();
  await page.locator('#tt-usuarios-entidad').waitFor();
  assert.equal(await page.locator('#tt-usuarios-entidad.disabled').count(), 0, 'la operación se puede elegir');
  // La entidad de Call Center: a un asesor solo se le ofrecen los aliados.
  assert.equal(await page.locator('#tt-usuarios-entidad-call.disabled').count(), 0, 'la entidad se puede elegir');
  await page.locator('#tt-usuarios-entidad-call').click();
  const entidades = (await page.locator('#tt-usuarios-entidad-call [role="option"]').allInnerTexts()).map((e) => e.trim());
  assert.ok(entidades.includes('ABAI') && entidades.includes('Emtelco'), `entidades para un asesor: ${entidades}`);
  assert.equal(entidades.some((e) => e.startsWith('Tigo')), false, 'a un asesor no se le ofrece la entidad general');
  await page.locator('#tt-usuarios-entidad-call [role="option"]', { hasText: 'ABAI' }).click();
  await page.locator('#tt-usuarios-rol').click();
  await page.locator('#tt-usuarios-rol [role="option"]', { hasText: 'Asesor Tienda' }).click();
  await page.locator('#tt-usuarios-regional').waitFor();
  assert.equal(await page.locator('#tt-usuarios-regional.disabled').count(), 0, 'la regional se puede elegir');
  // El correo es obligatorio: sin uno válido no se puede crear.
  await page.locator('#tt-usuarios-nombre-completo').fill('Persona De Prueba');
  await page.locator('#tt-usuarios-usuario').fill('1234567');
  const crear = page.getByRole('button', { name: 'Crear usuario' });
  await page.locator('#tt-usuarios-correo').fill('persona.prueba@correo');
  await page.getByText('Escribe un correo válido, por ejemplo nombre@correo.com.').waitFor();
  assert.equal(await crear.isDisabled(), true, 'sin un correo válido no se crea');
  await reposo(page);
  assert.deepEqual(ajenas, [], 'la pantalla del Back de Accesos no llama a otros módulos');
  await context.close();
});

test('el asesor de call center no ve Informes, Usuarios ni Catálogos', async () => {
  const context = await contexto(browser, { userKey: 'asesorCallTigo' });
  const { page } = await pagina(context);
  await page.goto(`${BASE}/gestion`);
  await page.getByText('Cola de pendientes').first().waitFor();
  assert.deepEqual(await enlaces(page), ['/busqueda', '/gestion']);
  for (const ruta of ['/informes', '/usuarios', '/catalogos', '/formulario']) {
    await page.goto(BASE + ruta);
    await page.waitForURL('**/gestion');
  }
  await context.close();
});

test('una observación con HTML se muestra como texto y no se ejecuta', async () => {
  const asesor = await as('asesorCallTigo');
  let mine = await asesor.get('/api/gestion/mine');
  let tomada = null;
  if (!mine.body.actual) {
    await createSolicitud({ nombre: 'Cliente De La Prueba De Texto' });
    const toma = await asesor.post('/api/queue/take-next');
    assert.equal(toma.status, 200);
    tomada = toma.body.solicitud.id;
  }
  const id = tomada ?? mine.body.actual.id;
  const ataque = '<img src=x onerror="window.__xss=1"> <script>window.__xss=2</script> Cliente pide llamada.';
  try {
    const guardado = await asesor.patch(`/api/gestion/${id}`, { observacion: ataque });
    assert.equal(guardado.status, 200);
    const context = await contexto(browser, { userKey: 'asesorCallTigo' });
    const { page } = await pagina(context);
    await page.goto(`${BASE}/gestion`);
    const campo = page.locator('#tt-gestion-observaciones-de-la-gestion');
    await campo.waitFor();
    await reposo(page);
    assert.match(await campo.inputValue(), /<img src=x onerror=/);
    assert.equal(await page.locator('img[src="x"]').count(), 0);
    assert.equal(await page.evaluate(() => window.__xss), undefined);
    await context.close();
  } finally {
    if (tomada) await asesor.post(`/api/gestion/${tomada}/devolver`, { observacion: 'Fin de la prueba de texto' });
  }
});

test('la plataforma no se deja mostrar dentro de un marco de otra página', async () => {
  const context = await contexto(browser);
  const { page } = await pagina(context);
  // Una página ajena que intenta mostrar el ingreso dentro de un marco.
  await page.route('http://pagina-ajena.test/', (route) =>
    route.fulfill({ contentType: 'text/html', body: `<html><body><iframe id="marco" src="${BASE}/" width="900" height="700"></iframe></body></html>` }),
  );
  await page.goto('http://pagina-ajena.test/');
  const marco = await (await page.waitForSelector('#marco')).contentFrame();
  await marco.waitForLoadState('load').catch(() => undefined);
  await page.waitForTimeout(1500);
  // O el navegador lo bloquea (cabecera del servidor) o la interfaz se niega a pintar.
  assert.equal(await marco.getByPlaceholder('Solo números, sin puntos').count(), 0);
  assert.equal(await marco.locator('input').count(), 0);
  await context.close();
});
