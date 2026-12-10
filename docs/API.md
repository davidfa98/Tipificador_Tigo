# API REST

Todas las rutas se consumen a través del gateway bajo `/api`. Las respuestas son JSON.

## Autenticación

1. `POST /api/auth/login` devuelve un `access_token` (10 minutos) y deja una cookie `HttpOnly` de sesión.
2. Cada llamada envía `Authorization: Bearer <access_token>`.
3. Cuando el token vence, `POST /api/auth/refresh` (con la cookie y la cabecera `X-TT-Client: web`) entrega uno nuevo mientras la sesión siga viva.

## Permisos, alcance y datos ocultos

- **Permisos por módulo.** Cada ruta pertenece a un módulo: `FORMULARIO`, `GESTION`, `BUSQUEDA`, `INFORMES`, `USUARIOS` o `CATALOGOS`. El servicio consulta en cada petición si el rol de quien llama tiene ese módulo en la matriz de Roles y permisos (tabla `role_permissions`). En las tablas de abajo, la columna "Módulo" dice cuál se exige. El perfil (`user.modules`) trae los módulos vigentes.
- **Alcance.** Además del módulo, el servidor limita en cada consulta qué solicitudes y qué usuarios alcanza quien llama. Lo lee de la base en cada petición, así que un cambio aplica de inmediato.
  - Los roles de Call Center (`ASESOR_CALL`, `SUPERVISOR_CALL`) están limitados a su **entidad**: `entidad_id`, un valor del catálogo `OPERACION`. Los demás roles no tienen entidad.
  - Los roles de tienda (`ASESOR_TIENDA`, `SUPERVISOR_TIENDA`) están limitados a su **regional**: `regional_id`, la regional de su tienda.
  - `COORDINADOR` y `ADMINISTRADOR` alcanzan todo.
  - Una solicitud fuera del alcance responde `404 not_found` con el mismo cuerpo que una que no existe, en la cola, las tomas, la retoma, la reapertura, la búsqueda y el detalle. Las búsquedas y los listados simplemente no la traen.
  - Crear o editar un usuario fuera del rol, la entidad o la regional permitidos responde `403` (`forbidden_role`, `forbidden_scope` o `forbidden`), aunque el resto del cuerpo sea válido.
  - **Mixto** (un usuario de Call Center con `entidad_id: null`, que atiende todas) está desactivado mientras `ENTIDAD_MIXTO_ENABLED` no sea `true`. Desactivado, no se puede asignar y quien siga sin entidad no alcanza nada: las acciones responden `403 scope_unassigned`, y la cola, sus gestiones y la lista de usuarios salen vacías con un campo `aviso` que lo explica. El perfil trae `mixto_enabled`.
- **Datos ocultos.** Una solicitud con `"datos_ocultos": true` trae `numero_documento`, `numero_contacto_1`, `numero_contacto_2` y `numero_qr` con solo los últimos 3 dígitos (`******789`) y `nombre_cliente` parcial. Los datos completos solo van en la solicitud que el asesor tiene tomada (`EN_GESTION` a su nombre).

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
| 403 | `forbidden`, `forbidden_role`, `forbidden_scope`, `scope_unassigned`, `bot_check_failed`, `password_change_required`, `user_inactive` | El rol no tiene permiso, el usuario o el informe pedido está fuera del alcance, al usuario le falta su entidad o falló la verificación anti-bot |
| 404 | `not_found`, `queue_empty` | No existe, está fuera del alcance de quien consulta o la cola está vacía |
| 409 | `duplicate_request`, `already_managing`, `not_available`, `not_in_progress` | Conflicto con el estado actual |
| 422 | `validation_error`, `invalid_matrix`, `locked_permission` | Errores por campo en `fields`, o una matriz de permisos inválida o con una casilla fija |
| 423 | `account_locked` | Cuenta bloqueada por intentos fallidos |
| 429 | `too_many_requests`, `too_many_failures` | Demasiados intentos de ingreso, o demasiados envíos o búsquedas por minuto. Trae la cabecera `Retry-After` |
| 503 | `bot_check_unavailable`, `login_busy` | No se pudo consultar la verificación anti-bot, o hay demasiadas personas ingresando en ese instante. `login_busy` trae `Retry-After: 5`, no cuenta como intento fallido y basta con reintentar |

## gateway-auth-service

| Método y ruta | Módulo | Descripción |
| --- | --- | --- |
| `GET /api/auth/config` | Público | `{turnstile_site_key}`. Llave pública de Cloudflare Turnstile, o `null` si la verificación anti-bot está desactivada. |
| `POST /api/auth/login` | Público | `{username, password, turnstile_token?}`. `username` es la cédula (solo dígitos; se aceptan puntos y espacios, que se quitan). `turnstile_token` es obligatorio cuando la verificación anti-bot está activa. Devuelve `{access_token, expires_at, idle_timeout_seconds, user}`. Un usuario que no sea una cédula recibe `401 invalid_credentials`. |
| `POST /api/auth/refresh` | Sesión | Renueva el token de acceso. Devuelve también el perfil con los módulos vigentes. |
| `POST /api/auth/logout` | Sesión | Revoca la sesión. |
| `GET /api/auth/me` | Sesión | Perfil: tienda y su regional (`tienda_id`, `tienda`, `regional_id`, `regional`), entidad (`entidad_id`, `entidad`), `mixto_enabled`, módulos (`modules`) y roles que puede crear (`creatable_roles`, vacío si no tiene el módulo Usuarios). |
| `POST /api/auth/change-password` | Sesión | `{current_password, new_password}`. Cierra las demás sesiones. |
| `GET /api/users` | Usuarios | Una página de los usuarios dentro del alcance de quien consulta. Parámetros opcionales: `q` (nombre o cédula; no distingue tildes ni mayúsculas), `role`, `estado` (`activos` o `inactivos`), `entidad` (id de la operación, o `mixto` para los de Call Center que siguen sin entidad), `page` y `page_size` (20 por defecto, máximo 100). Devuelve `{users, total, page, page_size}`, con los activos primero y por nombre. Cada usuario trae `tienda_id`, `tienda`, `regional_id`, `regional`, `entidad_id` y `entidad`. Un Supervisor Call solo recibe Asesores Call Center de su entidad y un Supervisor Tienda solo Asesores Tienda de su regional; si al supervisor le falta su entidad o su tienda, la lista sale vacía con `aviso`. |
| `POST /api/users` | Usuarios | `{username, full_name, role, tienda_id?, regional_id?, entidad_id?}`. `username` es la cédula: 5 a 12 dígitos. Para un rol de Call Center, `entidad_id` es una operación activa y es obligatoria (omitida o `null` es Mixto, que solo se acepta si está activado); para los demás roles no se envía. Para un rol de tienda va `tienda_id`, o solo `regional_id` si la regional tiene una única tienda activa; si van los dos, la tienda debe ser de esa regional. Un Supervisor Call no envía la entidad ni un Supervisor Tienda la regional: se asignan solas, y pedir otra responde `403 forbidden_scope`. Un rol que quien llama no puede crear responde `403 forbidden_role`. Devuelve el usuario y `temporary_password` una sola vez. |
| `PATCH /api/users/{id}` | Usuarios | `{username?, full_name?, is_active?, tienda_id?, regional_id?, entidad_id?}`. `username` corrige la cédula de ingreso. El cambio de entidad o de tienda aplica de inmediato. Un usuario fuera del alcance de quien llama responde `403 forbidden`, e intentar sacarlo de ese alcance (otra entidad u otra regional) responde `403 forbidden_scope`. |
| `POST /api/users/{id}/reset-password` | Usuarios | Genera una contraseña temporal y desbloquea la cuenta. Aplica el mismo alcance que la edición. |
| `GET /api/permissions` | Solo Administrador | Matriz de Roles y permisos: `{roles, modules, matrix, locked}`. `matrix[rol][módulo]` es `true` o `false`. `locked[rol][módulo]` trae `{allowed, reason}` para las casillas fijas. |
| `PUT /api/permissions` | Solo Administrador | `{matrix: {ROL: {MODULO: true|false}}}` con las casillas que cambian. Una casilla fija responde `422 locked_permission`. Devuelve la matriz nueva y `changes`. Cada casilla que cambia queda en el historial. |
| `GET /api/permissions/audit?page=&page_size=` | Solo Administrador | Historial de cambios, del más reciente al más antiguo: `{items: [{id, changed_by_user_id, changed_by, role, module, allowed_before, allowed_after, created_at}], total, page, page_size}`. |

Con el módulo Usuarios, cada quien solo ve y administra los roles que puede crear: el Administrador todos; el Coordinador, supervisores y asesores; el Supervisor Call, Asesor Call Center; el Supervisor Tienda, Asesor Tienda de su tienda.

## catalog-form-service

| Método y ruta | Módulo | Descripción |
| --- | --- | --- |
| `GET /api/catalogs` | Sesión | Catálogos activos agrupados por tipo. |
| `GET /api/form/rules` | Sesión | Reglas de validación del formulario. |
| `POST /api/form/validate` | Formulario | Valida y normaliza el formulario sin guardarlo. |
| `GET /api/catalogs/items?type=` | Catálogos | Valores de un tipo, incluidos los inactivos. |
| `POST /api/catalogs/items` | Catálogos | `{catalog_type, label, parent_id?, validation_pattern?, estado_resultante?, sort_order?}`. |
| `PATCH /api/catalogs/items/{id}` | Catálogos | `{label?, is_active?, sort_order?, parent_id?, validation_pattern?, estado_resultante?}`. |

Tipos de catálogo: `REGIONAL`, `TIENDA`, `OPERACION`, `PRODUCTO`, `TIPO_DOCUMENTO`, `RESULTADO_GESTION`, `MOTIVO_CANCELACION`.

- `TIENDA` exige `parent_id` (su regional).
- `TIPO_DOCUMENTO` admite `validation_pattern` (expresión regular del número).
- `RESULTADO_GESTION` exige `estado_resultante`: `GESTIONADO` o `RETOMAR`.

## leads-queue-service

| Método y ruta | Módulo | Descripción |
| --- | --- | --- |
| `POST /api/solicitudes` | Formulario | Registra una solicitud de cualquier operación. La respuesta trae la solicitud con los datos ocultos. Máximo 10 por usuario y por minuto (`429`). |
| `GET /api/solicitudes/abierta?tipo_documento_id=&numero_documento=` | Formulario | Dice si el cliente ya tiene una solicitud abierta: `{abierta: null}` o `{abierta: {id, estado_gestion, created_at}}`. El formulario la usa para avisar antes de guardar. Máximo 30 por usuario y por minuto. |
| `GET /api/queue` | Gestión | Cola de pendientes de la entidad de quien consulta, en orden FIFO: `{total, items, entidad_id, entidad}`. Los datos del cliente van ocultos. `entidad` es el nombre de su entidad, o `Todas` para el Administrador. Sin entidad asignada sale vacía, con `aviso`. |
| `POST /api/queue/take-next` | Gestión | Toma automática de la más antigua de su entidad. Devuelve la solicitud con los datos completos. |
| `POST /api/queue/{id}/take` | Gestión | Toma manual. Si es de otra entidad responde `404 not_found`, igual que si no existiera; si es de la suya pero ya la tomó otro, `409 not_available`. |
| `GET /api/gestion/mine` | Gestión | Gestión en curso (datos completos), solicitudes por retomar de su entidad (datos ocultos), resumen del día y la entidad del asesor. |
| `PATCH /api/gestion/{id}` | Gestión | `{observacion}`. Guarda el avance. |
| `POST /api/gestion/{id}/close` | Gestión | `{resultado_id, motivo_id?, observacion}`. Registra el resultado. |
| `POST /api/gestion/{id}/devolver` | Gestión | `{observacion}`. Devuelve de inmediato la gestión en curso: vuelve a `PENDIENTE` en su lugar de la cola (o a `RETOMAR` con el mismo asesor si venía de retomar). Responde `{id, estado_gestion}`. |
| `POST /api/gestion/{id}/retomar` | Gestión | Pasa de `RETOMAR` a `EN_GESTION` una solicitud de su entidad. La retoma el asesor asignado; otro asesor de esa entidad puede asumirla si no tiene asignado o si quien la tenía está inactivo o ya no atiende esa entidad. De otra entidad responde `404 not_found`. |
| `POST /api/gestion/{id}/reopen` | Gestión | `{observacion}`. Reabre una solicitud `GESTIONADO` de su entidad. De otra entidad responde `404 not_found`. |
| `POST /api/gestion/{id}/heartbeat` | Gestión | Marca actividad para evitar la liberación automática. |
| `GET /api/gestion/agents-summary` | Gestión o Informes | Resumen del día por agente, con su entidad. Quien está limitado a una entidad solo ve a los asesores que la atienden y lo gestionado en ella. |

El módulo Gestión nunca se le puede dar a Asesor Tienda ni a Supervisor Tienda: esas casillas son fijas.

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

| Método y ruta | Módulo | Descripción |
| --- | --- | --- |
| `GET /api/search?q=&by=` | Búsqueda | `by`: `auto`, `documento`, `telefono`, `nombre` o `id`. Por documento o teléfono hay que escribir el número completo (la base guarda una huella, no el dato). Solo trae solicitudes dentro del alcance de quien busca (su entidad o su regional), con cualquier criterio. Los resultados salen con los datos ocultos para todos los roles. Máximo 50 resultados y 30 búsquedas por usuario y por minuto. |
| `GET /api/search/solicitudes/{id}` | Búsqueda | Detalle e historial de una solicitud, con los datos del cliente ocultos y el estado y las observaciones completos. Fuera del alcance responde `404 not_found`, igual que una que no existe. La solicitud trae `assigned_agent_role` y `assigned_agent_entidad_id`, para saber si quien la tiene asignada aún la puede terminar. Máximo 60 por usuario y por minuto. |
| `GET /api/reports/dashboard?range=&entidad=` | Informes | `range`: `today`, `7d` o `30d`. `entidad` (opcional): id de una operación para filtrar todo el panel. Panel general, por agente, por tienda, por asesor de tienda y por resultado, más `cola_por_entidad` (`entidad_id`, `entidad`, `pendientes`, `en_gestion`, `por_retomar`, `pendiente_mas_antigua`, `asesores`) y `asesores_mixto` (asesores de Call Center sin entidad). El panel se limita al alcance de quien consulta: un Supervisor Call recibe el de su entidad, con `entidad_fija: true`, y pedir otra con `entidad` responde `403 forbidden_scope`; un Supervisor Tienda recibe el de su regional (`regional_scope_id`), o el de su tienda (`tienda_scope_id`) con `REPORT_SCOPE_SUPERVISOR_TIENDA=TIENDA`. |

Este servicio no expone ninguna operación de escritura.

## Salud

Cada servicio responde dos comprobaciones, pensadas para la plataforma de despliegue:

| Ruta | Qué comprueba | Para qué se usa |
| --- | --- | --- |
| `GET /healthz` | Que el servicio responde y llega a la base de datos. Devuelve `{"service": "...", "status": "ok"}`, o `503` si la base no contesta. | Disponibilidad: mientras falle, esa copia no recibe tráfico. |
| `GET /livez` | Solo que el proceso responde. Devuelve `{"status": "ok"}` sin consultar la base. | Vida: si deja de responder, la plataforma reinicia la copia. Una caída de la base no reinicia los servicios. |
