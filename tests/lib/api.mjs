// Cliente mínimo para las pruebas: ingresa con cada usuario de prueba (incluida
// la verificación en dos pasos) y llama a la API a través del gateway, igual
// que el navegador. No usa ninguna dependencia: solo Node 22.

import { createHmac } from 'node:crypto';
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

/** Dirección de la plataforma (la interfaz o el gateway). */
export const BASE = (process.env.E2E_URL || 'http://localhost:8080').replace(/\/$/, '');
/**
 * Nombre del entorno bajo el que se guardan los secretos de la verificación en
 * dos pasos. Por defecto es la dirección; se fija cuando la misma plataforma
 * se prueba por dos direcciones (el gateway y la interfaz).
 */
const ENTORNO = (process.env.E2E_ENTORNO || BASE).replace(/\/$/, '');
/** Contraseña de los usuarios de database/seed_dev_users.sql. */
export const PASSWORD = process.env.E2E_PASSWORD || 'Prueba2026*';

/** Usuarios de prueba de database/seed_dev_users.sql. */
export const USERS = {
  admin: '1000000001',
  lider: '1000000002',
  supCallTigo: '1000000003',
  supTiendaBogota: '1000000004',
  asesorCallColtel: '1000000005',
  asesorCallTigo: '1000000006',
  asesorTiendaBogota: '1000000007',
  asesorTiendaMedellin: '1000000008',
  supCallColtel: '1000000009',
  back: '1000000010',
  /** Supervisor Call de la entidad general (Tigo): ve todas las entidades. */
  supCallGeneral: '1000000011',
};

/**
 * Entidad de Call Center de los usuarios de prueba de cada operación: los de
 * Tigo son de Emtelco y los de Coltel de ABAI (database/seed_dev_users.sql).
 */
export const ENTIDAD_DE = { TIGO: 'EMTELCO', COLTEL: 'ABAI' };

/**
 * Quien crea y desactiva a los usuarios de un solo uso de las pruebas: el Back
 * de Accesos. Solo él, el Líder y el Administrador administran usuarios.
 */
export const ACCESOS = 'back';

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

// ---- Verificación en dos pasos (TOTP, RFC 6238) ------------------------------

function base32Decode(text) {
  const alphabet = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567';
  let bits = '';
  for (const ch of text.replace(/[\s=]/g, '').toUpperCase()) {
    const v = alphabet.indexOf(ch);
    if (v < 0) throw new Error('secreto TOTP inválido');
    bits += v.toString(2).padStart(5, '0');
  }
  const bytes = [];
  for (let i = 0; i + 8 <= bits.length; i += 8) bytes.push(parseInt(bits.slice(i, i + 8), 2));
  return Buffer.from(bytes);
}

/** Código de 6 dígitos del secreto (en base32) para el instante dado. */
export function totp(secret, at = Date.now()) {
  const msg = Buffer.alloc(8);
  msg.writeBigUInt64BE(BigInt(Math.floor(at / 30000)));
  const sum = createHmac('sha1', base32Decode(secret)).update(msg).digest();
  const off = sum[sum.length - 1] & 0x0f;
  return String((sum.readUInt32BE(off) & 0x7fffffff) % 1_000_000).padStart(6, '0');
}

// Los secretos de quienes se enrolan durante las pruebas se guardan aquí, para
// que la siguiente corrida pueda volver a ingresar con ellos. Es un archivo
// local de pruebas: está en .gitignore.
const STATE_FILE = join(dirname(fileURLToPath(import.meta.url)), '..', '.estado', 'mfa.json');

function readSecrets() {
  return existsSync(STATE_FILE) ? JSON.parse(readFileSync(STATE_FILE, 'utf8')) : {};
}

function saveSecret(key, secret) {
  const all = readSecrets();
  all[key] = secret;
  mkdirSync(dirname(STATE_FILE), { recursive: true });
  writeFileSync(STATE_FILE, JSON.stringify(all, null, 2));
}

/** Secreto de la verificación en dos pasos de un usuario de prueba ya enrolado. */
export function secretoMfa(username) {
  return readSecrets()[`${ENTORNO}|${username}`] || null;
}

// ---- Peticiones -------------------------------------------------------------

/**
 * Llama a la API. Devuelve { status, body, headers, ms }. No lanza error por
 * un estado 4xx o 5xx: las pruebas lo revisan.
 */
export async function call(method, path, { token, body, headers, raw } = {}) {
  const h = { 'X-TT-Client': 'web', ...(headers || {}) };
  if (token) h.Authorization = `Bearer ${token}`;
  let payload;
  if (raw !== undefined) payload = raw;
  else if (body !== undefined) {
    h['Content-Type'] = 'application/json';
    payload = JSON.stringify(body);
  }
  const start = performance.now();
  const res = await fetch(BASE + path, { method, headers: h, body: payload, redirect: 'manual' });
  const text = await res.text();
  const ms = performance.now() - start;
  let parsed = null;
  try {
    parsed = text ? JSON.parse(text) : null;
  } catch {
    parsed = text;
  }
  return { status: res.status, body: parsed, headers: res.headers, ms, bytes: Buffer.byteLength(text) };
}

const sessions = new Map();

/**
 * Ingresa con la cédula indicada y devuelve { token, user, cookie }. Las
 * sesiones se reutilizan dentro de la misma corrida. Si al usuario se le exige
 * la verificación en dos pasos, la completa: se enrola la primera vez y luego
 * usa el secreto guardado.
 */
export async function login(username, password = PASSWORD) {
  const key = `${ENTORNO}|${username}`;
  if (sessions.has(key)) return sessions.get(key);
  let res;
  for (let attempt = 0; ; attempt++) {
    res = await call('POST', '/api/auth/login', { body: { username, password } });
    // Demasiados ingresos por minuto desde esta dirección, o el servicio de
    // ingreso ocupado: se espera y se reintenta, como hace una persona.
    if ((res.status === 429 || res.status === 503) && attempt < 8) {
      await sleep(Math.min(Number(res.headers.get('retry-after') || 10), 20) * 1000);
      continue;
    }
    break;
  }
  if (res.status !== 200) throw new Error(`ingreso de ${username}: ${res.status} ${JSON.stringify(res.body)}`);
  if (res.body.mfa_required) res = await secondStep(key, res.body.mfa);
  const session = {
    token: res.body.access_token,
    user: res.body.user,
    cookie: (res.headers.get('set-cookie') || '').split(';')[0],
  };
  sessions.set(key, session);
  return session;
}

async function secondStep(key, mfa) {
  let secret = readSecrets()[key];
  if (mfa.mode === 'enroll') {
    secret = mfa.secret.replace(/\s/g, '');
    saveSecret(key, secret);
  } else if (!secret) {
    throw new Error(
      `${key} ya tiene la verificación en dos pasos y esta carpeta no guarda su secreto. ` +
        'Reiníciala en Usuarios > Verificación en dos pasos (o con una base nueva) y vuelve a correr la prueba.',
    );
  }
  const path = mfa.mode === 'enroll' ? '/api/auth/mfa/enroll' : '/api/auth/mfa/verify';
  for (let attempt = 0; attempt < 3; attempt++) {
    const res = await call('POST', path, { body: { challenge: mfa.challenge, code: totp(secret) } });
    if (res.status === 200) return res;
    // Un código sirve una sola vez: si ya se usó en este intervalo de 30
    // segundos se espera al siguiente.
    if (res.body?.error?.code !== 'mfa_code_used' && res.body?.error?.code !== 'invalid_mfa_code') {
      throw new Error(`segundo paso de ${key}: ${res.status} ${JSON.stringify(res.body)}`);
    }
    await sleep(30000 - (Date.now() % 30000) + 500);
  }
  throw new Error(`segundo paso de ${key}: el código no fue aceptado`);
}

/** Olvida las sesiones guardadas (para probar el ingreso de nuevo). */
export function forgetSessions() {
  sessions.clear();
}

/** Atajos con la sesión de un usuario de prueba. */
export async function as(userKey) {
  const session = await login(USERS[userKey] || userKey);
  const bind = (method) => (path, body, extra) => call(method, path, { token: session.token, body, ...(extra || {}) });
  return { ...session, get: bind('GET'), post: bind('POST'), patch: bind('PATCH'), put: bind('PUT'), del: bind('DELETE') };
}

/** Catálogos activos, por tipo. */
export async function catalogs() {
  const s = await as('lider');
  const res = await s.get('/api/catalogs');
  if (res.status !== 200) throw new Error(`catálogos: ${res.status}`);
  return res.body.catalogs;
}

/** Busca un valor de catálogo por su código. */
export function byCode(items, code) {
  const found = items.find((i) => i.code === code);
  if (!found) throw new Error(`falta ${code} en el catálogo`);
  return found;
}

let docSeq = 0;
/** Número de documento que no se repite entre corridas. */
export function uniqueDocument() {
  docSeq += 1;
  return String(600_000_000 + ((Date.now() % 300_000_000) + docSeq) % 399_999_999);
}

/**
 * Cuerpo válido para registrar una solicitud con el asesor de tienda indicado.
 * Devuelve { s, body }: la sesión del asesor y el cuerpo, para que una prueba
 * pueda cambiarle un campo antes de enviarlo.
 */
export async function solicitudDe({
  userKey = 'asesorTiendaBogota',
  operacion = 'TIGO',
  nombre = 'Cliente De Prueba',
  documento,
  motivo = 'CORTE_ANTES_DE_OPCION',
  otroMotivo,
} = {}) {
  const cat = await catalogs();
  const s = await as(userKey);
  const tienda = cat.TIENDA.find((t) => t.id === s.user.tienda_id);
  const body = {
    regional_id: tienda.parent_id,
    tienda_id: tienda.id,
    operacion_id: byCode(cat.OPERACION, operacion).id,
    producto_id: cat.PRODUCTO[0].id,
    nombre_cliente: nombre,
    tipo_documento_id: byCode(cat.TIPO_DOCUMENTO, 'CC').id,
    numero_documento: documento || uniqueDocument(),
    numero_contacto_1: '3001234567',
    numero_contacto_2: '',
    numero_qr: '3109876543',
    motivo_escalamiento_id: byCode(cat.MOTIVO_ESCALAMIENTO, motivo).id,
    ...(otroMotivo !== undefined ? { motivo_escalamiento_otro: otroMotivo } : {}),
  };
  return { s, body };
}

/** Registra una solicitud con el asesor de tienda indicado y devuelve su id. */
export async function createSolicitud(opciones = {}) {
  const { s, body } = await solicitudDe(opciones);
  const res = await s.post('/api/solicitudes', body);
  if (res.status !== 201) throw new Error(`registro de solicitud: ${res.status} ${JSON.stringify(res.body)}`);
  return res.body.solicitud.id;
}

export { sleep };

// ---- Usuarios de un solo uso ---------------------------------------------------

/** Cédula al azar para un usuario que crea la prueba. */
export function cedulaNueva() {
  return '88' + String(Math.floor(Math.random() * 1e8)).padStart(8, '0');
}

/**
 * Cuerpo para crear un Asesor Call Center de esa operación (Tigo o Coltel) y
 * esa entidad de Call Center (por defecto, la de los usuarios de prueba de la
 * operación).
 */
export async function asesorCallDe(operacion = 'TIGO', entidad = ENTIDAD_DE[operacion]) {
  const cat = await catalogs();
  const username = cedulaNueva();
  return {
    username,
    full_name: 'Usuario De Prueba',
    email: `usuario.${username}@correo.com`,
    role: 'ASESOR_CALL',
    entidad_id: byCode(cat.OPERACION, operacion).id,
    entidad_call_id: byCode(cat.ENTIDAD, entidad).id,
  };
}

/**
 * Crea un Asesor Call Center de esa operación y entidad con el Back de Accesos y lo deja
 * listo para trabajar: ingresa con la contraseña temporal y la cambia, como en
 * su primer ingreso. Devuelve { id, username, email, password, token, user, cookie }
 * y los atajos get, post, patch, put y del.
 */
export async function nuevoAsesorCall(operacion = 'TIGO', entidad = ENTIDAD_DE[operacion]) {
  const accesos = await as(ACCESOS);
  const body = await asesorCallDe(operacion, entidad);
  const { username } = body;
  const created = await accesos.post('/api/users', body);
  if (created.status !== 201) throw new Error(`crear usuario: ${created.status} ${JSON.stringify(created.body)}`);
  const temporal = created.body.temporary_password;
  const first = await call('POST', '/api/auth/login', { body: { username, password: temporal } });
  if (first.status !== 200) throw new Error(`primer ingreso: ${first.status} ${JSON.stringify(first.body)}`);
  const password = 'Clave' + username + 'x';
  const changed = await call('POST', '/api/auth/change-password', {
    token: first.body.access_token,
    body: { current_password: temporal, new_password: password },
  });
  if (changed.status !== 200) throw new Error(`cambio de contraseña: ${changed.status} ${JSON.stringify(changed.body)}`);
  const session = {
    id: created.body.user.id,
    username,
    email: created.body.user.email,
    password,
    token: changed.body.access_token,
    user: changed.body.user,
    cookie: (first.headers.get('set-cookie') || '').split(';')[0],
  };
  const bind = (method) => (path, body, more) => call(method, path, { token: session.token, body, ...(more || {}) });
  return { ...session, get: bind('GET'), post: bind('POST'), patch: bind('PATCH'), put: bind('PUT'), del: bind('DELETE') };
}

/**
 * Desactiva los usuarios que creó la prueba, para no dejarlos con acceso. Lo
 * hace quien se indique: el Back de Accesos (ACCESOS) para supervisores y
 * asesores, o el Administrador si la prueba creó otros roles.
 */
export async function desactivar(quien, ...ids) {
  const s = await as(quien);
  for (const id of ids) await s.patch(`/api/users/${id}`, { is_active: false });
}
