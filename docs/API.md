# API REST

Todas las rutas se consumen a través del gateway bajo `/api`. Las respuestas son JSON.

## Autenticación

1. `POST /api/auth/login` devuelve un `access_token` (10 minutos) y deja una cookie `HttpOnly` de sesión.
2. Cada llamada envía `Authorization: Bearer <access_token>`.
3. Cuando el token vence, `POST /api/auth/refresh` (con la cookie y la cabecera `X-TT-Client: web`) entrega uno nuevo mientras la sesión siga viva.

## Formato de error

```json
{
  "error": {
    "code": "validation_error",
    "message": "Revisa los campos marcados.",
    "fields": { "numero_contacto_1": "Debe tener exactamente 10 dígitos." }
  }
}
```

| HTTP | `code` habitual | Significado |
| --- | --- | --- |
| 400 | `invalid_json`, `invalid_query` | Solicitud mal formada |
| 401 | `unauthorized`, `invalid_credentials`, `session_expired` | Sin sesión válida |
| 403 | `forbidden`, `forbidden_role`, `password_change_required`, `user_inactive` | El rol no tiene permiso |
| 404 | `not_found`, `queue_empty` | No existe o la cola está vacía |
| 409 | `duplicate_request`, `already_managing`, `not_available`, `not_in_progress` | Conflicto con el estado actual |
| 422 | `validation_error` | Errores por campo en `fields` |
| 423 | `account_locked` | Cuenta bloqueada por intentos fallidos |
| 429 | `too_many_requests` | Demasiados intentos de inicio de sesión |

## gateway-auth-service

| Método y ruta | Roles | Descripción |
| --- | --- | --- |
| `POST /api/auth/login` | Público | `{username, password}`. `username` es la cédula (solo dígitos; se aceptan puntos y espacios, que se quitan). Devuelve `{access_token, expires_at, idle_timeout_seconds, user}`. Un usuario que no sea una cédula recibe `401 invalid_credentials`. |
| `POST /api/auth/refresh` | Sesión | Renueva el token de acceso. |
| `POST /api/auth/logout` | Sesión | Revoca la sesión. |
| `GET /api/auth/me` | Todos | Perfil, tienda asignada y roles que puede crear. |
| `POST /api/auth/change-password` | Todos | `{current_password, new_password}`. Cierra las demás sesiones. |
| `GET /api/users` | Supervisión | Una página de los usuarios dentro del alcance de quien consulta. Parámetros opcionales: `q` (nombre o cédula; no distingue tildes ni mayúsculas), `role`, `estado` (`activos` o `inactivos`), `page` y `page_size` (20 por defecto, máximo 100). Devuelve `{users, total, page, page_size}`, con los activos primero y por nombre. |
| `POST /api/users` | Supervisión | `{username, full_name, role, tienda_id?}`. `username` es la cédula: 5 a 12 dígitos. Devuelve el usuario y `temporary_password` una sola vez. |
| `PATCH /api/users/{id}` | Supervisión | `{username?, full_name?, is_active?, tienda_id?}`. `username` corrige la cédula de ingreso. |
| `POST /api/users/{id}/reset-password` | Supervisión | Genera una contraseña temporal y desbloquea la cuenta. |

"Supervisión" es Administrador, Coordinador, Supervisor Call y Supervisor Tienda. Cada uno solo ve y administra los roles que puede crear.

## catalog-form-service

| Método y ruta | Roles | Descripción |
| --- | --- | --- |
| `GET /api/catalogs` | Todos | Catálogos activos agrupados por tipo. |
| `GET /api/form/rules` | Todos | Reglas de validación del formulario. |
| `POST /api/form/validate` | Asesor Tienda, Administrador | Valida y normaliza el formulario sin guardarlo. |
| `GET /api/catalogs/items?type=` | Coordinador, Administrador | Valores de un tipo, incluidos los inactivos. |
| `POST /api/catalogs/items` | Coordinador, Administrador | `{catalog_type, label, parent_id?, validation_pattern?, estado_resultante?, sort_order?}`. |
| `PATCH /api/catalogs/items/{id}` | Coordinador, Administrador | `{label?, is_active?, sort_order?, parent_id?, validation_pattern?, estado_resultante?}`. |

Tipos de catálogo: `REGIONAL`, `TIENDA`, `OPERACION`, `PRODUCTO`, `TIPO_DOCUMENTO`, `RESULTADO_GESTION`, `MOTIVO_CANCELACION`.

- `TIENDA` exige `parent_id` (su regional).
- `TIPO_DOCUMENTO` admite `validation_pattern` (expresión regular del número).
- `RESULTADO_GESTION` exige `estado_resultante`: `GESTIONADO` o `RETOMAR`.

## leads-queue-service

| Método y ruta | Roles | Descripción |
| --- | --- | --- |
| `POST /api/solicitudes` | Asesor Tienda, Administrador | Registra una solicitud. |
| `GET /api/solicitudes/abierta?tipo_documento_id=&numero_documento=` | Asesor Tienda, Administrador | Dice si el cliente ya tiene una solicitud abierta: `{abierta: null}` o `{abierta: {id, estado_gestion, created_at}}`. El formulario la usa para avisar antes de guardar. |
| `GET /api/queue` | Asesor Call, Administrador | Cola de pendientes en orden FIFO y total. |
| `POST /api/queue/take-next` | Asesor Call, Administrador | Toma automática de la más antigua. |
| `POST /api/queue/{id}/take` | Asesor Call, Administrador | Toma manual. |
| `GET /api/gestion/mine` | Asesor Call, Administrador | Gestión en curso, solicitudes por retomar y resumen del día. |
| `PATCH /api/gestion/{id}` | Asesor Call, Administrador | `{observacion}`. Guarda el avance. |
| `POST /api/gestion/{id}/close` | Asesor Call, Administrador | `{resultado_id, motivo_id?, observacion}`. Registra el resultado. |
| `POST /api/gestion/{id}/devolver` | Asesor Call, Administrador | `{observacion}`. Devuelve de inmediato la gestión en curso: vuelve a `PENDIENTE` en su lugar de la cola (o a `RETOMAR` con el mismo asesor si venía de retomar). Responde `{id, estado_gestion}`. |
| `POST /api/gestion/{id}/retomar` | Asesor Call, Administrador | Pasa de `RETOMAR` a `EN_GESTION`. |
| `POST /api/gestion/{id}/reopen` | Asesor Call, Administrador | `{observacion}`. Reabre una solicitud `GESTIONADO`. |
| `POST /api/gestion/{id}/heartbeat` | Asesor Call, Administrador | Marca actividad para evitar la liberación automática. |
| `GET /api/gestion/agents-summary` | Asesor Call, Supervisor Call, Coordinador, Administrador | Resumen del día por agente. |

Cuerpo de `POST /api/solicitudes`:

```json
{
  "regional_id": 2,
  "tienda_id": 15,
  "operacion_id": 4,
  "producto_id": 6,
  "nombre_cliente": "María Pérez",
  "tipo_documento_id": 18,
  "numero_documento": "1032456789",
  "numero_contacto_1": "3001234567",
  "numero_contacto_2": "",
  "numero_qr": "3109876543"
}
```

Un cliente (tipo y número de documento) solo puede tener una solicitud abierta, sin importar el producto o la operación. Si ya tiene una, responde `409` con `code: duplicate_request` y los datos de esa solicitud: `solicitud_id`, `estado` y `created_at`. Con todas sus solicitudes en `GESTIONADO` se puede registrar de nuevo. Reabrir una solicitud (`POST /api/gestion/{id}/reopen`) aplica la misma regla.

## search-reporting-service

| Método y ruta | Roles | Descripción |
| --- | --- | --- |
| `GET /api/search?q=&by=` | Todos | `by`: `auto`, `documento`, `telefono`, `nombre` o `id`. Máximo 50 resultados. |
| `GET /api/search/solicitudes/{id}` | Todos | Detalle e historial de una solicitud. |
| `GET /api/reports/dashboard?range=` | Supervisión | `range`: `today`, `7d` o `30d`. Panel general, por agente, por tienda, por asesor de tienda y por resultado. |

Este servicio no expone ninguna operación de escritura.

## Salud

Cada servicio responde `GET /healthz` con `{"service": "...", "status": "ok"}` y comprueba la conexión a la base de datos.
