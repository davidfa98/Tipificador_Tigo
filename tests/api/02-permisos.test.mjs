// Permisos por rol, comprobados directamente contra la API: lo que la interfaz
// oculta no cuenta, cuenta lo que el servidor deja hacer.

import assert from 'node:assert/strict';
import { after, before, test } from 'node:test';

import { USERS, as, byCode, call, catalogs, cedulaNueva, createSolicitud, desactivar, nuevoAsesorCall } from '../lib/api.mjs';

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
    ['POST', '/api/users/emails', { rows: [] }],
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

test('ni el Administrador puede darle Gestión a los roles de tienda, ni Usuarios a un Supervisor Tienda o a un asesor', async () => {
  const admin = await as('admin');
  for (const [rol, modulo, valor] of [
    ['ASESOR_TIENDA', 'GESTION', true],
    ['SUPERVISOR_TIENDA', 'GESTION', true],
    // Control de accesos centralizado: Usuarios no se le puede dar a nadie más.
    // (El Supervisor Call lo tiene solo para crear y ver asesores de su entidad.)
    ['ASESOR_TIENDA', 'USUARIOS', true],
    ['ASESOR_CALL', 'USUARIOS', true],
    ['SUPERVISOR_TIENDA', 'USUARIOS', true],
    // El Back de Accesos solo administra usuarios: ni se le quita, ni se le da otro módulo.
    ['BACK', 'USUARIOS', false],
    ['BACK', 'BUSQUEDA', true],
    ['BACK', 'INFORMES', true],
    ['BACK', 'CATALOGOS', true],
  ]) {
    const res = await admin.put('/api/permissions', { matrix: { [rol]: { [modulo]: valor } } });
    assert.equal(res.status, 422, `${rol}/${modulo}: ${res.status}`);
    assert.equal(res.body.error.code, 'locked_permission');
  }
  // Y cada quien sigue con lo suyo.
  for (const [quien, modulos] of [
    ['back', ['USUARIOS']],
    ['supCallTigo', ['BUSQUEDA', 'INFORMES', 'USUARIOS']],
    ['supTiendaBogota', ['BUSQUEDA', 'INFORMES']],
  ]) {
    const perfil = await (await as(quien)).get('/api/auth/me');
    assert.deepEqual([...perfil.body.modules].sort(), modulos, `módulos de ${quien}`);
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

const nuevo = (role, extra = {}) => {
  const username = cedulaNueva();
  return { username, full_name: 'Usuario De Prueba', email: `usuario.${username}@correo.com`, role, ...extra };
};

const OPERATIVOS = ['SUPERVISOR_CALL', 'SUPERVISOR_TIENDA', 'ASESOR_CALL', 'ASESOR_TIENDA'];
const ADMINISTRAN = ['ADMINISTRADOR', 'LIDER', 'BACK'];

test('solo el Administrador, el Líder y el Back de Accesos crean usuarios de varios roles; el Supervisor Call, solo asesores de call', async () => {
  const tienda = (await as('supTiendaBogota')).user.tienda_id;
  const tigo = byCode(cat.OPERACION, 'TIGO').id;
  const emtelco = byCode(cat.ENTIDAD, 'EMTELCO').id;
  // Qué roles dice poder crear cada quien, y cuáles se prueban creando de verdad.
  const permitidos = {
    admin: { dice: [...ADMINISTRAN, ...OPERATIVOS], crea: ['LIDER', 'BACK', 'SUPERVISOR_CALL', 'ASESOR_TIENDA'] },
    lider: { dice: OPERATIVOS, crea: OPERATIVOS },
    back: { dice: OPERATIVOS, crea: OPERATIVOS },
    // El Supervisor Call solo crea Asesores Call, y solo de su entidad y su operación.
    supCallTigo: { dice: ['ASESOR_CALL'], crea: ['ASESOR_CALL'] },
    supCallColtel: { dice: ['ASESOR_CALL'], crea: ['ASESOR_CALL'] },
    supCallGeneral: { dice: ['ASESOR_CALL'], crea: [] },
    supTiendaBogota: { dice: [], crea: [] },
    asesorCallTigo: { dice: [], crea: [] },
    asesorTiendaBogota: { dice: [], crea: [] },
  };
  for (const [quien, { dice, crea }] of Object.entries(permitidos)) {
    const s = await as(quien);
    assert.deepEqual([...s.user.creatable_roles].sort(), [...dice].sort(), `roles que ${quien} dice poder crear`);
    assert.equal(s.user.modules.includes('USUARIOS'), dice.length > 0, `módulo Usuarios de ${quien}`);
    for (const role of [...ADMINISTRAN, ...OPERATIVOS]) {
      // Solo se crean de verdad los que hacen falta; del resto se prueba el rechazo.
      if (dice.includes(role) && !crea.includes(role)) continue;
      const extra = {};
      if (role.endsWith('_TIENDA')) extra.tienda_id = tienda;
      if (role.endsWith('_CALL')) {
        // Un supervisor crea en su propia operación y entidad; los demás, en Tigo y Emtelco.
        const propio = s.user.role === 'SUPERVISOR_CALL';
        extra.entidad_id = propio ? s.user.entidad_id : tigo;
        extra.entidad_call_id = propio ? s.user.entidad_call_id : emtelco;
      }
      const res = await s.post('/api/users', nuevo(role, extra));
      if (crea.includes(role)) {
        assert.equal(res.status, 201, `${quien} no pudo crear ${role}: ${JSON.stringify(res.body)}`);
        assert.equal(res.body.user.role, role);
        if (role.endsWith('_CALL')) assert.equal(res.body.user.entidad_call_id, extra.entidad_call_id);
        creados.push(res.body.user.id);
      } else {
        assert.equal(res.status, 403, `${quien} creó ${role} (${res.status})`);
        // Quien administra usuarios recibe el motivo; a los demás los frena el módulo.
        if (dice.length > 0) assert.equal(res.body.error.code, 'forbidden_role');
      }
    }
  }
});

test('el Líder y el Back de Accesos crean usuarios de cualquier entidad y regional', async () => {
  const tigo = byCode(cat.OPERACION, 'TIGO').id;
  const abai = byCode(cat.ENTIDAD, 'ABAI').id;
  const emtelco = byCode(cat.ENTIDAD, 'EMTELCO').id;
  const general = cat.ENTIDAD.find((e) => e.alcance_general).id;
  const tiendas = [cat.TIENDA.find((t) => t.parent_id != null)];
  const otra = cat.TIENDA.find((t) => t.parent_id != null && t.parent_id !== tiendas[0].parent_id);
  if (otra) tiendas.push(otra);
  for (const quien of ['lider', 'back']) {
    const s = await as(quien);
    for (const op of ['TIGO', 'COLTEL']) {
      const entidad = byCode(cat.OPERACION, op).id;
      for (const aliado of [abai, emtelco]) {
        const res = await s.post('/api/users', nuevo('ASESOR_CALL', { entidad_id: entidad, entidad_call_id: aliado }));
        assert.equal(res.status, 201, `${quien} no pudo crear un asesor de ${op}: ${JSON.stringify(res.body)}`);
        assert.equal(res.body.user.entidad_id, entidad);
        assert.equal(res.body.user.entidad_call_id, aliado);
        creados.push(res.body.user.id);
      }
    }
    // La entidad de Call Center es obligatoria y del catálogo; un asesor es
    // siempre de un aliado, nunca de la entidad general, y una tienda no la lleva.
    for (const [caso, role, extra] of [
      ['asesor de call sin entidad de Call Center', 'ASESOR_CALL', { entidad_id: tigo }],
      ['asesor de call en la entidad general', 'ASESOR_CALL', { entidad_id: tigo, entidad_call_id: general }],
      ['una operación como entidad', 'ASESOR_CALL', { entidad_id: tigo, entidad_call_id: tigo }],
      ['una entidad que no existe', 'ASESOR_CALL', { entidad_id: tigo, entidad_call_id: 999999999 }],
      ['asesor de tienda con entidad de Call Center', 'ASESOR_TIENDA', { tienda_id: tiendas[0].id, entidad_call_id: abai }],
    ]) {
      const res = await s.post('/api/users', nuevo(role, extra));
      assert.equal(res.status, 422, `${quien}: ${caso} respondió ${res.status}`);
      assert.ok(res.body.error.fields.entidad_call_id, `${quien}: ${caso} no marcó el campo de la entidad`);
    }
    for (const t of tiendas) {
      const res = await s.post('/api/users', nuevo('ASESOR_TIENDA', { tienda_id: t.id }));
      assert.equal(res.status, 201, `${quien} no pudo crear un asesor de la tienda ${t.label}: ${JSON.stringify(res.body)}`);
      assert.equal(res.body.user.regional_id, t.parent_id);
      creados.push(res.body.user.id);
    }
    // El correo es obligatorio y de una sola persona: ahí le llegan los avisos
    // de la mesa de ayuda.
    const sinCorreo = await s.post('/api/users', nuevo('ASESOR_CALL', { entidad_id: tigo, entidad_call_id: abai, email: '' }));
    assert.equal(sinCorreo.status, 422, `${quien}: usuario sin correo respondió ${sinCorreo.status}`);
    assert.ok(sinCorreo.body.error.fields.email);
    const conCorreo = await s.post('/api/users', nuevo('ASESOR_CALL', { entidad_id: tigo, entidad_call_id: abai }));
    assert.equal(conCorreo.status, 201);
    creados.push(conCorreo.body.user.id);
    const repetido = await s.post('/api/users', nuevo('ASESOR_CALL', { entidad_id: tigo, entidad_call_id: abai, email: conCorreo.body.user.email.toUpperCase() }));
    assert.equal(repetido.status, 422, `${quien}: correo repetido respondió ${repetido.status}`);
    assert.equal(repetido.body.error.fields.email, 'Ya existe un usuario con ese correo.');
    // La entidad y la tienda siguen siendo obligatorias: nadie queda sin alcance.
    const sinEntidad = await s.post('/api/users', nuevo('ASESOR_CALL'));
    assert.equal(sinEntidad.status, 422, `${quien}: asesor de call sin entidad respondió ${sinEntidad.status}`);
    const sinTienda = await s.post('/api/users', nuevo('ASESOR_TIENDA'));
    assert.equal(sinTienda.status, 422, `${quien}: asesor de tienda sin tienda respondió ${sinTienda.status}`);
  }
});

test('los supervisores no editan, no desactivan ni restablecen contraseñas', async () => {
  const admin = await as('admin');
  const victimas = { supCallTigo: 'asesorCallTigo', supCallColtel: 'asesorCallColtel', supTiendaBogota: 'asesorTiendaBogota' };
  for (const [quien, asesorKey] of Object.entries(victimas)) {
    const sup = await as(quien);
    const asesor = await as(asesorKey);
    const antes = (await admin.get(`/api/users?q=${asesor.user.username}`)).body.users.find((u) => u.id === asesor.user.id);
    // El Supervisor Tienda ni siquiera lista usuarios. El Supervisor Call ve a
    // los asesores de su entidad (alcance: 03-alcance), pero no los cambia.
    for (const res of [await sup.get('/api/users'), await sup.get(`/api/users?q=${asesor.user.username}`)]) {
      assert.equal(res.status, sup.user.role === 'SUPERVISOR_CALL' ? 200 : 403, `${quien} listando usuarios: ${res.status}`);
      assert.equal(JSON.stringify(res.body).includes('temporary_password'), false);
    }
    const respuestas = new Set();
    for (const res of [
      await sup.patch(`/api/users/${asesor.user.id}`, { full_name: 'Cambiado Por Su Supervisor' }),
      await sup.patch(`/api/users/${asesor.user.id}`, { is_active: false }),
      await sup.patch(`/api/users/${asesor.user.id}`, { email: 'cambiado.por.su.supervisor@correo.com' }),
      await sup.post(`/api/users/${asesor.user.id}/reset-password`),
      // La respuesta es la misma para un usuario que no existe: no sirve para tantear.
      await sup.patch('/api/users/999999999', { is_active: false }),
      await sup.post('/api/users/999999999/reset-password'),
    ]) {
      assert.equal(res.status, 403, `${quien} administró a ${asesorKey} (${res.status})`);
      assert.equal(JSON.stringify(res.body).includes('temporary_password'), false);
      respuestas.add(JSON.stringify(res.body));
    }
    assert.equal(respuestas.size, 1, `${quien} recibe respuestas distintas según el usuario`);
    const despues = (await admin.get(`/api/users?q=${asesor.user.username}`)).body.users.find((u) => u.id === asesor.user.id);
    assert.deepEqual(despues, antes, `${asesorKey} no cambió`);
    // Y el asesor sigue entrando con su sesión: nadie se la cerró.
    assert.equal((await asesor.get('/api/auth/me')).status, 200);
  }
});

test('no hay forma de subirse de rol por la API', async () => {
  const back = await as('back');
  const asesor = await as('asesorCallTigo');

  // Campos que la API no conoce (contraseña, llaves internas) se rechazan.
  for (const cuerpo of [{ password_hash: 'x' }, { must_change_password: false }, { id: 1 }, { is_admin: true }]) {
    const res = await back.patch(`/api/users/${asesor.user.id}`, cuerpo);
    assert.equal(res.status, 400, `PATCH con ${JSON.stringify(cuerpo)} respondió ${res.status}`);
  }
  // El rol de un usuario que ya existe solo lo cambia el Administrador: ni el
  // Líder ni el Back de Accesos, ni siquiera entre los roles que sí crean.
  for (const quien of ['lider', 'back']) {
    const s = await as(quien);
    for (const role of ['ADMINISTRADOR', 'LIDER', 'BACK', 'SUPERVISOR_CALL']) {
      const res = await s.patch(`/api/users/${asesor.user.id}`, { role });
      assert.equal(res.status, 403, `${quien} pidió pasar a un asesor a ${role}: ${res.status}`);
      assert.equal(res.body.error.code, 'forbidden_role');
    }
  }
  const tigo = byCode(cat.OPERACION, 'TIGO').id;
  const conExtra = await back.post('/api/users', { ...nuevo('ASESOR_CALL', { entidad_id: tigo, entidad_call_id: byCode(cat.ENTIDAD, 'ABAI').id }), is_admin: true });
  assert.equal(conExtra.status, 400);

  // El Líder y el Back de Accesos no editan ni le restablecen la contraseña a
  // quien administra usuarios (eso es solo del Administrador), ni a sí mismos.
  for (const quien of ['lider', 'back']) {
    const s = await as(quien);
    for (const otro of ['admin', 'lider', 'back']) {
      const victima = await as(otro);
      const editar = await s.patch(`/api/users/${victima.user.id}`, { full_name: 'Cambiado Por Otro' });
      assert.equal(editar.status, 403, `${quien} editó a ${otro}`);
      const apagar = await s.patch(`/api/users/${victima.user.id}`, { is_active: false });
      assert.equal(apagar.status, 403, `${quien} desactivó a ${otro}`);
      const clave = await s.post(`/api/users/${victima.user.id}/reset-password`);
      assert.equal(clave.status, 403, `${quien} restableció la contraseña de ${otro}`);
    }
    // Tampoco los ve en la lista.
    for (const filtro of ['page_size=100', 'role=ADMINISTRADOR', 'role=LIDER', 'role=BACK']) {
      const res = await s.get(`/api/users?${filtro}`);
      assert.ok(res.status === 200 || res.status === 400, `${quien} ${filtro}: ${res.status}`);
      for (const u of res.body.users || []) assert.ok(OPERATIVOS.includes(u.role), `${quien} ve a un ${u.role}`);
    }
  }
  // Ni a sí mismo se cambia nada un asesor.
  const propio = await asesor.patch(`/api/users/${asesor.user.id}`, { full_name: 'Yo Mismo' });
  assert.equal(propio.status, 403);
  // El perfil sigue igual después de todos los intentos.
  const perfil = await asesor.get('/api/auth/me');
  assert.equal(perfil.body.role, 'ASESOR_CALL');
  for (const quien of ['admin', 'lider', 'back']) {
    assert.equal((await (await as(quien)).get('/api/auth/me')).status, 200, `${quien} sigue con su sesión`);
  }
});

test('el Administrador le cambia el rol a un usuario que ya existe', async () => {
  const admin = await as('admin');
  const persona = await nuevoAsesorCall('TIGO');
  creados.push(persona.id);
  const tienda = cat.TIENDA.find((t) => t.parent_id != null);
  const rolDe = async () => (await admin.get(`/api/users?q=${persona.username}`)).body.users.find((u) => u.id === persona.id);

  // A un rol de tienda hay que darle la tienda: sin ella no cambia nada y la
  // sesión de la persona sigue sirviendo.
  const sinTienda = await admin.patch(`/api/users/${persona.id}`, { role: 'ASESOR_TIENDA' });
  assert.equal(sinTienda.status, 422);
  assert.ok(sinTienda.body.error.fields.tienda_id);
  const inexistente = await admin.patch(`/api/users/${persona.id}`, { role: 'DUENO' });
  assert.equal(inexistente.status, 422);
  assert.ok(inexistente.body.error.fields.role);
  assert.equal((await rolDe()).role, 'ASESOR_CALL');
  assert.equal((await persona.get('/api/auth/me')).status, 200);

  // De Asesor Call a Supervisor Call conserva la entidad y la operación.
  const ascenso = await admin.patch(`/api/users/${persona.id}`, { role: 'SUPERVISOR_CALL' });
  assert.equal(ascenso.status, 200, JSON.stringify(ascenso.body));
  assert.equal(ascenso.body.user.role, 'SUPERVISOR_CALL');
  assert.equal(ascenso.body.user.entidad_id, persona.user.entidad_id);
  assert.equal(ascenso.body.user.entidad_call_id, persona.user.entidad_call_id);
  // La sesión que tenía deja de servir: el token llevaba el rol anterior.
  assert.equal((await persona.get('/api/auth/me')).status, 401);
  // Vuelve a entrar con la misma contraseña y ya tiene los módulos del rol nuevo.
  const entra = await call('POST', '/api/auth/login', { body: { username: persona.username, password: persona.password } });
  assert.equal(entra.status, 200, JSON.stringify(entra.body));
  assert.equal(entra.body.user.role, 'SUPERVISOR_CALL');
  assert.ok(entra.body.user.modules.includes('INFORMES'));
  assert.ok(!entra.body.user.modules.includes('GESTION'));

  // A un rol de tienda, con su tienda: queda sin entidad ni operación.
  const aTienda = await admin.patch(`/api/users/${persona.id}`, { role: 'ASESOR_TIENDA', tienda_id: tienda.id, regional_id: tienda.parent_id });
  assert.equal(aTienda.status, 200, JSON.stringify(aTienda.body));
  assert.deepEqual(
    [aTienda.body.user.role, aTienda.body.user.tienda_id, aTienda.body.user.entidad_id, aTienda.body.user.entidad_call_id],
    ['ASESOR_TIENDA', tienda.id, null, null],
  );
  assert.equal((await call('GET', '/api/auth/me', { token: entra.body.access_token })).status, 401);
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

test('las entidades de Call Center solo las crea y las cambia el Administrador', async () => {
  const abai = byCode(cat.ENTIDAD, 'ABAI');
  // Ni el Líder, que sí administra los demás catálogos, ni nadie más.
  for (const rol of ROLES) {
    const s = await as(rol);
    if (s.user.role === 'ADMINISTRADOR') continue;
    for (const res of [
      await s.post('/api/catalogs/items', { catalog_type: 'ENTIDAD', label: 'Aliado Ajeno' }),
      await s.post('/api/catalogs/items', { catalog_type: 'ENTIDAD', label: 'Aliado General Ajeno', alcance_general: true }),
      await s.patch(`/api/catalogs/items/${abai.id}`, { is_active: false }),
      await s.patch(`/api/catalogs/items/${abai.id}`, { alcance_general: true }),
      await s.patch(`/api/catalogs/items/${abai.id}`, { label: 'Cambiada Por Otro' }),
    ]) {
      assert.equal(res.status, 403, `${rol} cambió las entidades (${res.status})`);
    }
  }
  const sigue = (await (await as('admin')).get('/api/catalogs/items?type=ENTIDAD')).body.items.find((e) => e.id === abai.id);
  assert.equal(sigue.label, abai.label);
  assert.equal(sigue.is_active, true);
  assert.equal(sigue.alcance_general, false, 'ABAI sigue siendo un aliado');

  // El Administrador agrega un aliado sin tocar código y queda disponible para
  // asignarlo a un usuario. Con usuarios activos no se puede desactivar.
  const admin = await as('admin');
  const nombre = 'Aliado ' + cedulaNueva();
  const creado = await admin.post('/api/catalogs/items', { catalog_type: 'ENTIDAD', label: nombre });
  assert.equal(creado.status, 201, JSON.stringify(creado.body));
  assert.equal(creado.body.item.alcance_general, false);
  const tigo = byCode(cat.OPERACION, 'TIGO').id;
  const asesor = await (await as('back')).post('/api/users', nuevo('ASESOR_CALL', { entidad_id: tigo, entidad_call_id: creado.body.item.id }));
  assert.equal(asesor.status, 201, JSON.stringify(asesor.body));
  assert.equal(asesor.body.user.entidad_call, creado.body.item.label);
  const conUsuarios = await admin.patch(`/api/catalogs/items/${creado.body.item.id}`, { is_active: false });
  assert.equal(conUsuarios.status, 422, 'una entidad con usuarios activos no se desactiva');
  // Sin usuarios activos sí: así no queda en la lista después de la prueba.
  await desactivar('back', asesor.body.user.id);
  const apagada = await admin.patch(`/api/catalogs/items/${creado.body.item.id}`, { is_active: false });
  assert.equal(apagada.status, 200, JSON.stringify(apagada.body));
});
