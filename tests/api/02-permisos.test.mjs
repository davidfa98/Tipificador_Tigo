// Permisos por rol, comprobados directamente contra la API: lo que la interfaz
// oculta no cuenta, cuenta lo que el servidor deja hacer.

import assert from 'node:assert/strict';
import { after, before, test } from 'node:test';

import { USERS, as, catalogs, cedulaNueva, createSolicitud, desactivar, byCode } from '../lib/api.mjs';

const ROLES = Object.keys(USERS);
const TIENDA = ['asesorTiendaBogota', 'asesorTiendaMedellin', 'supTiendaBogota'];
const creados = [];
after(() => desactivar('admin', ...creados));

let cat;
let solicitud;
before(async () => {
  cat = await catalogs();
  solicitud = await createSolicitud({ userKey: 'asesorTiendaBogota', operacion: 'TIGO' });
});

/** Rutas de cada módulo, con un cuerpo válido en forma. */
const RUTAS = {
  FORMULARIO: [
    ['POST', '/api/form/validate', {}],
    ['POST', '/api/solicitudes', {}],
    ['GET', '/api/solicitudes/abierta?tipo_documento_id=1&numero_documento=123456'],
  ],
  GESTION: [
    ['GET', '/api/queue'],
    ['POST', '/api/queue/take-next'],
    ['POST', '/api/queue/999999999/take'],
    ['GET', '/api/gestion/mine'],
    ['PATCH', '/api/gestion/999999999', { observacion: 'Intento de cambio' }],
    ['POST', '/api/gestion/999999999/close', { resultado_id: 1, observacion: 'Intento de cierre' }],
    ['POST', '/api/gestion/999999999/devolver', { observacion: 'Intento de devolución' }],
    ['POST', '/api/gestion/999999999/retomar'],
    ['POST', '/api/gestion/999999999/reopen', { observacion: 'Intento de reapertura' }],
    ['POST', '/api/gestion/999999999/heartbeat'],
  ],
  BUSQUEDA: [
    ['GET', '/api/search?q=123456'],
    ['GET', '/api/search/solicitudes/999999999'],
  ],
  INFORMES: [['GET', '/api/reports/dashboard']],
  USUARIOS: [
    ['GET', '/api/users'],
    ['POST', '/api/users', {}],
    ['PATCH', '/api/users/999999999', {}],
    ['POST', '/api/users/999999999/reset-password'],
  ],
  CATALOGOS: [
    ['GET', '/api/catalogs/items?type=TIENDA'],
    ['POST', '/api/catalogs/items', {}],
    ['PATCH', '/api/catalogs/items/999999999', {}],
  ],
};

test('cada rol solo entra a las rutas de los módulos que tiene', async () => {
  for (const rol of ROLES) {
    const s = await as(rol);
    for (const [modulo, rutas] of Object.entries(RUTAS)) {
      const permitido = s.user.modules.includes(modulo);
      for (const [method, path, body] of rutas) {
        // take-next toma de verdad una solicitud: solo se prueba que se niegue.
        if (permitido && path === '/api/queue/take-next') continue;
        const res = await s[method === 'GET' ? 'get' : method.toLowerCase()](path, body);
        if (permitido) {
          // Con el módulo, la ruta lo deja pasar. Lo que responda después
          // (datos inválidos, fuera de alcance) ya no es el permiso del módulo.
          const negadoPorModulo = res.status === 403 && /para este módulo/.test(res.body?.error?.message || '');
          assert.ok(res.status !== 401 && !negadoPorModulo,
            `${rol} tiene ${modulo} pero ${method} ${path} respondió ${res.status}`);
        } else {
          assert.equal(res.status, 403, `${rol} no tiene ${modulo} y ${method} ${path} respondió ${res.status}`);
        }
        assert.notEqual(res.status, 500, `${method} ${path} falló con 500`);
      }
    }
  }
});

test('Asesor Tienda y Supervisor Tienda nunca gestionan ni cambian un estado', async () => {
  const admin = await as('admin');
  const antes = (await admin.get(`/api/search/solicitudes/${solicitud}`)).body.solicitud;
  const resultado = cat.RESULTADO_GESTION[0].id;
  for (const rol of TIENDA) {
    const s = await as(rol);
    assert.equal(s.user.modules.includes('GESTION'), false, `${rol} no debe tener el módulo Gestión`);
    const intentos = [
      s.post(`/api/queue/${solicitud}/take`),
      s.post('/api/queue/take-next'),
      s.patch(`/api/gestion/${solicitud}`, { observacion: 'Cambio desde tienda' }),
      s.post(`/api/gestion/${solicitud}/close`, { resultado_id: resultado, observacion: 'Cierre desde tienda' }),
      s.post(`/api/gestion/${solicitud}/devolver`, { observacion: 'Devolución desde tienda' }),
      s.post(`/api/gestion/${solicitud}/retomar`),
      s.post(`/api/gestion/${solicitud}/reopen`, { observacion: 'Reapertura desde tienda' }),
      s.post(`/api/gestion/${solicitud}/heartbeat`),
      s.get('/api/queue'),
      s.get('/api/gestion/mine'),
    ];
    for (const res of await Promise.all(intentos)) {
      assert.equal(res.status, 403, `${rol} obtuvo ${res.status} en una acción de gestión`);
    }
  }
  const despues = (await admin.get(`/api/search/solicitudes/${solicitud}`)).body.solicitud;
  assert.equal(despues.estado_gestion, antes.estado_gestion);
  assert.equal(despues.estado_gestion, 'PENDIENTE');
  assert.equal(despues.assigned_agent_id, null);
  assert.equal(despues.updated_at, antes.updated_at, 'la solicitud no cambió');
});

test('ni el Administrador puede darle Gestión a los roles de tienda, ni Usuarios a un asesor', async () => {
  const admin = await as('admin');
  for (const [rol, modulo] of [
    ['ASESOR_TIENDA', 'GESTION'],
    ['SUPERVISOR_TIENDA', 'GESTION'],
    ['ASESOR_TIENDA', 'USUARIOS'],
    ['ASESOR_CALL', 'USUARIOS'],
  ]) {
    const res = await admin.put('/api/permissions', { matrix: { [rol]: { [modulo]: true } } });
    assert.equal(res.status, 422, `${rol}/${modulo}: ${res.status}`);
    assert.equal(res.body.error.code, 'locked_permission');
  }
});

test('la matriz de permisos y la verificación en dos pasos no las administra cualquiera', async () => {
  for (const rol of ROLES) {
    const s = await as(rol);
    const esAdmin = s.user.role === 'ADMINISTRADOR';
    const esLider = s.user.role === 'LIDER';
    for (const res of [
      await s.get('/api/permissions'),
      await s.put('/api/permissions', { matrix: { LIDER: { GESTION: true } } }),
      await s.get('/api/permissions/audit'),
    ]) {
      if (!esAdmin) assert.equal(res.status, 403, `${rol} llegó a la matriz de permisos`);
    }
    for (const res of [
      await s.get('/api/mfa/settings'),
      await s.get('/api/mfa/users'),
      await s.get('/api/mfa/audit'),
      await s.put('/api/mfa/roles', { roles: {} }),
      await s.post('/api/mfa/exclusions', { user_id: 999999999 }),
      await s.del('/api/mfa/exclusions/999999999'),
      await s.post('/api/mfa/users/999999999/reset'),
    ]) {
      if (!esAdmin && !esLider) assert.equal(res.status, 403, `${rol} llegó a la verificación en dos pasos`);
    }
  }
  // Devuelve la matriz a su valor por si el Administrador de prueba la cambió arriba.
  const admin = await as('admin');
  await admin.put('/api/permissions', { matrix: { LIDER: { GESTION: false } } });
});

test('nadie apaga ni excluye la verificación en dos pasos del Administrador', async () => {
  const lider = await as('lider');
  const admin = await as('admin');
  const apagar = await lider.put('/api/mfa/roles', { roles: { ADMINISTRADOR: false } });
  assert.equal(apagar.status, 422);
  const excluir = await lider.post('/api/mfa/exclusions', { user_id: admin.user.id });
  assert.equal(excluir.status, 422);
  const reiniciar = await lider.post(`/api/mfa/users/${admin.user.id}/reset`);
  assert.equal(reiniciar.status, 403, 'un Líder no reinicia la verificación de un Administrador');
});

const nuevo = (role, extra = {}) => ({ username: cedulaNueva(), full_name: 'Usuario De Prueba', role, ...extra });

test('cada supervisor solo crea usuarios de su rol', async () => {
  const tienda = (await as('supTiendaBogota')).user.tienda_id;
  const tigo = byCode(cat.OPERACION, 'TIGO').id;
  const permitidos = {
    supCallTigo: ['ASESOR_CALL'],
    supCallColtel: ['ASESOR_CALL'],
    supTiendaBogota: ['ASESOR_TIENDA'],
    lider: ['SUPERVISOR_CALL', 'SUPERVISOR_TIENDA', 'ASESOR_CALL', 'ASESOR_TIENDA'],
    asesorCallTigo: [],
    asesorTiendaBogota: [],
  };
  const todos = ['ADMINISTRADOR', 'LIDER', 'SUPERVISOR_CALL', 'SUPERVISOR_TIENDA', 'ASESOR_CALL', 'ASESOR_TIENDA'];
  for (const [quien, puede] of Object.entries(permitidos)) {
    const s = await as(quien);
    assert.deepEqual([...s.user.creatable_roles].sort(), [...puede].sort(), `roles que ${quien} dice poder crear`);
    for (const role of todos) {
      const extra = {};
      if (role.endsWith('_TIENDA') && s.user.role !== 'SUPERVISOR_TIENDA') extra.tienda_id = tienda;
      if (role.endsWith('_CALL') && s.user.role !== 'SUPERVISOR_CALL') extra.entidad_id = tigo;
      const res = await s.post('/api/users', nuevo(role, extra));
      if (puede.includes(role)) {
        assert.equal(res.status, 201, `${quien} no pudo crear ${role}: ${JSON.stringify(res.body)}`);
        assert.equal(res.body.user.role, role);
        creados.push(res.body.user.id);
      } else {
        assert.equal(res.status, 403, `${quien} creó ${role} (${res.status})`);
      }
    }
  }
});

test('un supervisor no crea usuarios fuera de su entidad o de su regional', async () => {
  const coltel = byCode(cat.OPERACION, 'COLTEL').id;
  const supCall = await as('supCallTigo');
  const fuera = await supCall.post('/api/users', nuevo('ASESOR_CALL', { entidad_id: coltel }));
  assert.equal(fuera.status, 403);
  assert.equal(fuera.body.error.code, 'forbidden_scope');

  const supTienda = await as('supTiendaBogota');
  const otraTienda = cat.TIENDA.find((t) => t.parent_id !== supTienda.user.regional_id);
  if (otraTienda) {
    const res = await supTienda.post('/api/users', nuevo('ASESOR_TIENDA', { tienda_id: otraTienda.id }));
    assert.equal(res.status, 403);
    assert.equal(res.body.error.code, 'forbidden_scope');
  }
});

test('no hay forma de subirse de rol por la API', async () => {
  const supCall = await as('supCallTigo');
  const asesor = await as('asesorCallTigo');

  // Campos que la API no conoce (rol, contraseña, llaves internas) se rechazan.
  for (const cuerpo of [{ role: 'ADMINISTRADOR' }, { password_hash: 'x' }, { must_change_password: false }, { id: 1 }]) {
    const res = await supCall.patch(`/api/users/${asesor.user.id}`, cuerpo);
    assert.equal(res.status, 400, `PATCH con ${JSON.stringify(cuerpo)} respondió ${res.status}`);
  }
  const conExtra = await supCall.post('/api/users', { ...nuevo('ASESOR_CALL'), is_admin: true });
  assert.equal(conExtra.status, 400);

  // Un supervisor no edita ni le restablece la contraseña a quien no es de su alcance.
  for (const otro of ['admin', 'lider', 'supCallColtel', 'asesorCallColtel', 'asesorTiendaBogota']) {
    const victima = await as(otro);
    const editar = await supCall.patch(`/api/users/${victima.user.id}`, { full_name: 'Cambiado Por Otro' });
    assert.equal(editar.status, 403, `supCallTigo editó a ${otro}`);
    const clave = await supCall.post(`/api/users/${victima.user.id}/reset-password`);
    assert.equal(clave.status, 403, `supCallTigo restableció la contraseña de ${otro}`);
  }
  // Ni a sí mismo se cambia nada un asesor.
  const propio = await asesor.patch(`/api/users/${asesor.user.id}`, { full_name: 'Yo Mismo' });
  assert.equal(propio.status, 403);
  // El perfil sigue igual después de todos los intentos.
  const perfil = await asesor.get('/api/auth/me');
  assert.equal(perfil.body.role, 'ASESOR_CALL');
});

test('los catálogos solo los administra quien tiene el módulo (Líder y Administrador)', async () => {
  const regional = cat.REGIONAL[0];
  for (const rol of ROLES) {
    const s = await as(rol);
    if (s.user.modules.includes('CATALOGOS')) {
      assert.ok(['LIDER', 'ADMINISTRADOR'].includes(s.user.role), `${rol} tiene Catálogos`);
      continue;
    }
    const crear = await s.post('/api/catalogs/items', { catalog_type: 'PRODUCTO', label: 'Producto Ajeno' });
    assert.equal(crear.status, 403, `${rol} creó un valor de catálogo`);
    const editar = await s.patch(`/api/catalogs/items/${regional.id}`, { is_active: false });
    assert.equal(editar.status, 403, `${rol} editó un catálogo`);
    const listar = await s.get('/api/catalogs/items?type=REGIONAL');
    assert.equal(listar.status, 403);
  }
  const sigue = (await catalogs()).REGIONAL.find((r) => r.id === regional.id);
  assert.ok(sigue, 'la regional sigue activa');
});
