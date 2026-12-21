# API REST

Todas las rutas se consumen a través del gateway bajo `/api`. Las respuestas son JSON.

## Autenticación

1. `POST /api/auth/login` devuelve un `access_token` (10 minutos) y deja una cookie `HttpOnly` de sesión.
2. Si al usuario se le exige la verificación en dos pasos, el login no abre sesión: responde `{mfa_required: true, mfa: {...}}` con un reto, y la sesión se abre en `POST /api/auth/mfa/verify` (código de la app o de respaldo) o, la primera vez, en `POST /api/auth/mfa/enroll` (código que confirma el QR). Ver [Verificación en dos pasos](#verificación-en-dos-pasos).
3. Cada llamada envía `Authorization: Bearer <access_token>`.
4. Cuando el token vence, `POST /api/auth/refresh` (con la cookie y la cabecera `X-TT-Client: web`) entrega uno nuevo mientras la sesión siga viva.
5. Un token solo sirve mientras su sesión siga viva. Cerrar sesión, desactivar al usuario, cambiarle el rol o restablecer su contraseña o su verificación en dos pasos lo invalida aunque no haya vencido: de inmediato en el gateway y, como máximo, en `SESSION_CHECK_SECONDS` (10 por defecto) en los demás servicios. Responde `401 unauthorized`.

El rol que antes se llamaba `COORDINADOR` ahora es `LIDER`. Un token emitido con el nombre anterior se acepta como `LIDER` hasta que vence.

## Permisos, alcance y datos ocultos

- **Permisos por módulo.** Cada ruta pertenece a un módulo: `FORMULARIO`, `GESTION`, `BUSQUEDA`, `INFORMES`, `USUARIOS` o `CATALOGOS`. El servicio consulta en cada petición si el rol de quien llama tiene ese módulo en la matriz de Roles y permisos (tabla `role_permissions`). En las tablas de abajo, la columna "Módulo" dice cuál se exige. El perfil (`user.modules`) trae los módulos vigentes.
- **Alcance.** Además del módulo, el servidor limita en cada consulta qué solicitudes alcanza quien llama. Lo lee de la base en cada petición, así que un cambio aplica de inmediato.
  - Los roles de Call Center (`ASESOR_CALL`, `SUPERVISOR_CALL`) están limitados a su **entidad**: `entidad_id`, un valor del catálogo `OPERACION` (Tigo o Coltel; en las pantallas se llama "Operación"). Los demás roles no tienen entidad.
  - Además pertenecen a una **entidad de Call Center**: `entidad_call_id`, un valor del catálogo `ENTIDAD` (ABAI, Emtelco, Tigo; en las pantallas, "Entidad"). Quien es de un aliado solo alcanza la cola compartida de su operación (solicitudes con `entidad_call_id: null`) y las gestiones de su entidad. La entidad con `alcance_general` (Tigo) alcanza las de todas. Una solicitud toma la entidad del asesor que la tiene o la cerró, y vuelve a `null` si regresa a la cola. Sin entidad de Call Center asignada no alcanza nada (`403 scope_unassigned`). El perfil trae `entidad_call_id`, `entidad_call` y `entidad_call_general`.
  - Los roles de tienda (`ASESOR_TIENDA`, `SUPERVISOR_TIENDA`) están limitados a su **regional**: `regional_id`, la regional de su tienda.
  - `LIDER` y `ADMINISTRADOR` alcanzan todo. `BACK` (Back de Accesos) no alcanza ninguna solicitud: solo administra usuarios.
  - Una solicitud fuera del alcance responde `404 not_found` con el mismo cuerpo que una que no existe, en la cola, las tomas, la retoma, la reapertura, la búsqueda y el detalle. Las búsquedas y los listados simplemente no la traen.
  - **Control de accesos centralizado.** `ADMINISTRADOR`, `LIDER` y `BACK` administran usuarios de todas las entidades y regionales. `SUPERVISOR_CALL` solo lista y crea `ASESOR_CALL` de su entidad de Call Center y de su operación: crear fuera de ese alcance responde `403 forbidden_scope`, y editar, desactivar o restablecer a cualquiera, `403 forbidden` con el mismo cuerpo exista o no el usuario. `SUPERVISOR_TIENDA` y los asesores reciben `403 forbidden`: esa casilla es fija y no depende de `role_permissions`. Crear un rol que quien llama no puede crear responde `403 forbidden_role` y administrar a un usuario de un rol que no puede crear, o a sí mismo, `403 forbidden`, aunque el resto del cuerpo sea válido.
  - **Mixto** (un usuario de Call Center con `entidad_id: null`, que atiende todas) está desactivado mientras `ENTIDAD_MIXTO_ENABLED` no sea `true`. Desactivado, no se puede asignar y quien siga sin entidad no alcanza nada: las acciones responden `403 scope_unassigned`, y la cola y sus gestiones salen vacías con un campo `aviso` que lo explica. El perfil trae `mixto_enabled`.
- **Datos ocultos.** Una solicitud con `"datos_ocultos": true` trae `numero_documento`, `numero_contacto_1`, `numero_contacto_2` y `numero_qr` con solo los últimos 3 dígitos (`******789`) y `nombre_cliente` parcial. Los datos completos solo van en la solicitud que el asesor tiene tomada (`EN_GESTION` a su nombre).

## Lecturas que se repiten: ETag y 304

Las lecturas que la interfaz consulta una y otra vez llevan la cabecera `ETag`. Si la siguiente petición envía ese valor en `If-None-Match` y nada cambió, el servidor responde `304 Not Modified` sin cuerpo.

| Ruta | `Cache-Control` | Qué significa |
| --- | --- | --- |
| `GET /api/catalogs`, `GET /api/form/rules` | `private, no-cache` | El navegador puede guardar la respuesta, pero pregunta antes de usarla. |
| `GET /api/queue`, `GET /api/gestion/mine`, `GET /api/gestion/agents-summary`, `GET /api/reports/dashboard` | `no-store` | Traen datos de clientes o de la operación: el navegador no las guarda en disco. La interfaz recuerda el `ETag` en memoria y se borra al salir. |

El `ETag` es débil (`W/"..."`), así que sigue sirviendo cuando el borde de la plataforma comprime la respuesta. Las demás rutas responden `Cache-Control: no-store` y no llevan `ETag`.

Los informes no se calculan en cada petición: cada combinación de alcance, entidad y rango se sirve de una copia en memoria (`generado_en` dice de cuándo es) que el servicio recalcula solo cada `REPORT_CACHE_SECONDS` mientras alguien la siga consultando. La primera consulta de una combinación que nadie ha pedido en los últimos 10 minutos sí espera el cálculo.

## Cabeceras de seguridad

Toda respuesta de la API lleva `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`, `Content-Security-Policy: default-src 'none'; frame-ancestors 'none'` y `Cross-Origin-Resource-Policy: same-origin`. No hay cabeceras CORS: la API solo se consume desde el mismo origen. Cada petición tiene un tiempo máximo (`REQUEST_TIMEOUT_SECONDS`, 25 por defecto).

Los textos que llegan (nombres, observaciones, búsquedas) se limpian de caracteres de control y de bytes que no son UTF-8 antes de validarse o guardarse.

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
| 400 | `invalid_json`, `invalid_query`, `invalid_request` | Solicitud mal formada |
| 401 | `unauthorized`, `invalid_credentials`, `session_expired`, `invalid_mfa_code`, `mfa_code_used`, `mfa_challenge_expired` | Sin sesión válida, código de verificación errado o ya usado, o el reto del segundo paso venció (hay que volver a poner la contraseña) |
| 403 | `forbidden`, `forbidden_role`, `forbidden_scope`, `scope_unassigned`, `bot_check_failed`, `password_change_required`, `user_inactive` | El rol no tiene permiso, el usuario o el informe pedido está fuera del alcance, al usuario le falta su entidad o falló la verificación anti-bot |
| 404 | `not_found`, `queue_empty` | No existe, está fuera del alcance de quien consulta o la cola está vacía |
| 409 | `duplicate_request`, `already_managing`, `not_available`, `not_in_progress`, `mfa_enrollment_required`, `mfa_already_enrolled` | Conflicto con el estado actual |
| 422 | `validation_error`, `invalid_matrix`, `locked_permission`, `locked_mfa`, `mfa_admin_not_excludable` | Errores por campo en `fields`, una matriz de permisos inválida o con una casilla fija, o un intento de apagar o excluir la verificación del Administrador |
| 423 | `account_locked` | Cuenta bloqueada por intentos fallidos de contraseña o de código de verificación |
| 429 | `too_many_requests`, `too_many_failures` | Demasiados intentos de ingreso, o demasiados envíos o búsquedas por minuto. Trae la cabecera `Retry-After` |
| 503 | `bot_check_unavailable`, `login_busy`, `helpdesk_unavailable` | No se pudo consultar la verificación anti-bot, o hay demasiadas personas ingresando en ese instante. `login_busy` trae `Retry-After: 5`, no cuenta como intento fallido y basta con reintentar. `helpdesk_unavailable`: la mesa de ayuda llegó a su tope de casos nuevos en 24 horas |

## gateway-auth-service

| Método y ruta | Módulo | Descripción |
| --- | --- | --- |
| `GET /api/auth/config` | Público | `{turnstile_site_key}`. Llave pública de Cloudflare Turnstile, o `null` si la verificación anti-bot está desactivada. |
| `POST /api/auth/login` | Público | `{username, password, turnstile_token?}`. `username` es la cédula (solo dígitos; se aceptan puntos y espacios, que se quitan). `turnstile_token` es obligatorio cuando la verificación anti-bot está activa. Devuelve `{access_token, expires_at, idle_timeout_seconds, user}`, o `{mfa_required: true, mfa}` si se le exige la verificación en dos pasos. Un usuario que no sea una cédula recibe `401 invalid_credentials`. Una cédula que no existe responde igual que una que sí, incluido el bloqueo `423 account_locked` tras los intentos fallidos: la respuesta no permite averiguar qué cédulas tienen cuenta. |
| `POST /api/auth/mfa/verify` | Público, con reto | `{challenge, code}`. `code` es el de 6 dígitos de la app o un código de respaldo (`XXXXX-XXXXX`). Devuelve la sesión como el login; con un código de respaldo trae además `backup_codes_remaining`. |
| `POST /api/auth/mfa/enroll` | Público, con reto | `{challenge, code}`. Primer ingreso: confirma con el código de la app el QR recibido. Devuelve la sesión y `backup_codes`, los 10 códigos de respaldo, esta única vez. |
| `POST /api/auth/refresh` | Sesión | Renueva el token de acceso. Devuelve también el perfil con los módulos vigentes. |
| `POST /api/auth/logout` | Sesión | Revoca la sesión. |
| `GET /api/auth/me` | Sesión | Perfil: tienda y su regional (`tienda_id`, `tienda`, `regional_id`, `regional`), operación (`entidad_id`, `entidad`), entidad de Call Center (`entidad_call_id`, `entidad_call`, `entidad_call_general`), `mixto_enabled`, módulos (`modules`) y roles que puede crear (`creatable_roles`, vacío si no tiene el módulo Usuarios; lo traen `ADMINISTRADOR`, `LIDER`, `BACK` y, solo con `ASESOR_CALL`, `SUPERVISOR_CALL`). |
| `POST /api/auth/change-password` | Sesión | `{current_password, new_password}`. Cierra las demás sesiones. |
| `GET /api/users` | Usuarios | Una página de los usuarios de los roles que quien consulta puede crear, de todas las entidades y regionales; para un `SUPERVISOR_CALL`, solo los `ASESOR_CALL` de su entidad de Call Center y su operación, pida el filtro que pida. Parámetros opcionales: `q` (nombre o cédula; no distingue tildes ni mayúsculas), `role`, `estado` (`activos` o `inactivos`), `entidad` (id de la operación, o `mixto` para los de Call Center que siguen sin entidad), `entidad_call` (id de la entidad de Call Center), `page` y `page_size` (20 por defecto, máximo 100). Devuelve `{users, total, page, page_size}`, con los activos primero y por nombre. Cada usuario trae `email` (descifrado; `null` si no tiene), `tienda_id`, `tienda`, `regional_id`, `regional`, `entidad_id`, `entidad`, `entidad_call_id` y `entidad_call`. |
| `POST /api/users` | Usuarios | `{username, full_name, email, role, tienda_id?, regional_id?, entidad_id?, entidad_call_id?}`. `username` es la cédula: 5 a 12 dígitos. `email` es obligatorio, hasta 254 caracteres; se guarda cifrado y en minúsculas, y no se puede repetir entre usuarios (`422` con `fields.email`: "Ya existe un usuario con ese correo."). A ese correo le llegan los avisos de la mesa de ayuda. Para un rol de Call Center, `entidad_id` es una operación activa y es obligatoria (omitida o `null` es Mixto, que solo se acepta si está activado); para los demás roles no se envía. Un rol de Call Center lleva también `entidad_call_id`, una entidad activa del catálogo `ENTIDAD`: obligatoria, y para `ASESOR_CALL` debe ser un aliado, no la entidad general (`422` con `fields.entidad_call_id`). Un `SUPERVISOR_CALL` que crea puede omitir las dos (se asumen las suyas); otras responden `403 forbidden_scope`. Para un rol de tienda va `tienda_id`, o solo `regional_id` si la regional tiene una única tienda activa; si van los dos, la tienda debe ser de esa regional. Un rol que quien llama no puede crear responde `403 forbidden_role`. Devuelve el usuario y `temporary_password` una sola vez. |
| `PATCH /api/users/{id}` | Usuarios | Solo `ADMINISTRADOR`, `LIDER` y `BACK`. `{username?, full_name?, email?, is_active?, role?, tienda_id?, regional_id?, entidad_id?, entidad_call_id?}`. `username` corrige la cédula de ingreso. `email` cambia el correo (las mismas reglas que al crear; no se puede dejar vacío). El usuario no cambia su propio correo. El cambio de operación, de entidad de Call Center o de tienda aplica de inmediato; al cambiar la entidad de Call Center, las gestiones abiertas del usuario pasan con él. `role` cambia el rol y solo lo acepta el `ADMINISTRADOR`: a cualquier otro le responde `403 forbidden_role` (enviar el rol que el usuario ya tiene no es un cambio). Con el rol nuevo aplican las reglas de la creación: un rol de tienda exige `tienda_id` si el usuario no tenía tienda, y uno de Call Center `entidad_id` y `entidad_call_id` si no las tenía (`422` con el campo); lo que el rol nuevo no usa se le quita. Al cambiar el rol se cierran las sesiones del usuario, que vuelve a ingresar con la misma contraseña, y sus gestiones abiertas vuelven a la cola: la que tenía en curso queda `PENDIENTE` en su lugar de la cola y las que tenía por retomar quedan `RETOMAR` sin asesor, cada una con un registro `LIBERACION_AUTOMATICA` en su historial. Quien pasa a `ADMINISTRADOR` sale de la lista de exclusión de la verificación en dos pasos. Un usuario de un rol que quien llama no puede crear, o quien llama, responde `403 forbidden`. |
| `POST /api/users/{id}/reset-password` | Usuarios | Solo `ADMINISTRADOR`, `LIDER` y `BACK`. Genera una contraseña temporal, cierra las sesiones del usuario y desbloquea la cuenta. Aplica la misma regla que la edición. |
| `POST /api/users/emails` | Usuarios | Solo `ADMINISTRADOR`, `LIDER` y `BACK`. Carga de correos en bloque: `{rows: [{username, email}], dry_run?}`, hasta 3000 filas. Solo completa el correo de quien no lo tiene, de los usuarios de los roles que quien llama administra; nunca cambia un correo que ya existe (eso es `PATCH /api/users/{id}`). Cada correo se valida, se cifra y lleva su huella como al crear. Una fila no se aplica si la cédula o el correo son inválidos, si no hay un usuario que administre con esa cédula, si el usuario ya tiene correo, si otro usuario ya tiene ese correo, o si la carga repite el correo para varias cédulas o la cédula con correos distintos. Con `dry_run: true` responde lo mismo sin guardar nada. Devuelve `{dry_run, total, applied, counts, issues}`: `counts` por resultado (`ok`, `unchanged`, `has_other`, `not_found`, `invalid_username`, `invalid_email`, `email_taken`, `duplicate_email`, `duplicate_username`, `repeated_row`) e `issues` con `{row, username, email, status, message}` de cada fila que no se aplica. Sirve después de una carga masiva por SQL, donde el correo no se puede escribir porque va cifrado. |
| `GET /api/permissions` | Solo Administrador | Matriz de Roles y permisos: `{roles, modules, matrix, locked}`. `matrix[rol][módulo]` es `true` o `false`. `locked[rol][módulo]` trae `{allowed, reason}` para las casillas fijas. |
| `PUT /api/permissions` | Solo Administrador | `{matrix: {ROL: {MODULO: true|false}}}` con las casillas que cambian. Una casilla fija responde `422 locked_permission`. Devuelve la matriz nueva y `changes`. Cada casilla que cambia queda en el historial. |
| `GET /api/permissions/audit?page=&page_size=` | Solo Administrador | Historial de cambios, del más reciente al más antiguo: `{items: [{id, changed_by_user_id, changed_by, role, module, allowed_before, allowed_after, created_at}], total, page, page_size}`. |

Con el módulo Usuarios, cada quien solo ve y administra los roles que puede crear: el Administrador (`ADMINISTRADOR`), todos; el Líder (`LIDER`) y el Back de Accesos (`BACK`), supervisores y asesores. El Supervisor Call (`SUPERVISOR_CALL`) solo crea y consulta Asesores Call de su entidad; el Administrador le puede quitar el módulo en la matriz. Los demás roles no tienen el módulo y no se les puede dar. En la matriz, el rol `BACK` tiene todas las casillas fijas: solo Usuarios.

### Recuperar la contraseña

Autogestión desde la pantalla de ingreso. Las tres rutas son públicas (no piden token) y exigen la cabecera `X-TT-Client`; sin ella responden `400 invalid_request`. Un campo desconocido en el cuerpo responde `400 invalid_json`.

| Método y ruta | Módulo | Descripción |
| --- | --- | --- |
| `POST /api/auth/password/forgot` | Público | `{cedula, turnstile_token?}`. Responde siempre `200 {message}` con el mismo mensaje, exista o no la cédula, tenga o no correo, esté o no activa, y se haya pasado o no el límite. Si la cédula es de un usuario activo con correo, le envía un enlace de un solo uso (`APP_PUBLIC_URL/restablecer#token=…`) que vence en `PASSWORD_RESET_MINUTES` (15) y anula el enlace anterior. Solo el formato de la cédula se valida antes: `422` con `fields.cedula`. Con la verificación anti-bot activa, `turnstile_token` es obligatorio (`403 bot_check_failed`). |
| `POST /api/auth/password/reset/validate` | Público | `{token}`. Dice si el enlace sigue vigente, sin gastarlo: `{valid: true, mfa_required, expires_at}`. Un enlace inventado, vencido, usado, anulado o de una cuenta desactivada responde siempre el mismo `400 invalid_reset_token`. |
| `POST /api/auth/password/reset` | Público | `{token, new_password, code?}`. Cambia la contraseña con un enlace vigente: `{message, unlocked}`. `new_password` cumple las reglas de siempre (`422` con `fields.new_password`; no gasta el enlace). Si el usuario tiene la verificación en dos pasos, `code` es el código de 6 dígitos de su app: `400 mfa_code_required`, `401 invalid_mfa_code` o `401 mfa_code_used`; los códigos de respaldo no se aceptan y a los pocos fallos el enlace se anula. Al cambiarla el enlace queda usado, se cierran todas las sesiones del usuario, y se quita el bloqueo (`unlocked: true` si estaba bloqueado). No envía ningún correo: el único del flujo es el del enlace. No abre sesión. |

- **No sirve para adivinar usuarios.** Lo que depende de la cuenta ocurre después de responder, así que la respuesta y el tiempo son iguales para cualquier cédula.
- **El token no se guarda.** En `password_resets` queda su hash SHA-256; el token solo va en el correo. Un usuario tiene como máximo un enlace vivo, y dos usos simultáneos del mismo enlace no pasan los dos.
- **Límites.** `PASSWORD_RESET_PER_HOUR` (3) solicitudes por cédula y `PASSWORD_RESET_IP_PER_HOUR` (20) por dirección IP en una hora, contadas en la base: pasado el límite no sale correo y la respuesta es la misma. `PASSWORD_RESET_ATTEMPTS_PER_MINUTE` (20) llamadas a `validate` y `reset` por dirección IP: `429 too_many_requests` con `Retry-After`.
- **Auditoría.** Cada paso queda en `password_reset_audit` (`SOLICITUD`, `SOLICITUD_LIMITE`, `ENLACE_ENVIADO`, `ENVIO_FALLIDO`, `SIN_CORREO`, `SIN_USUARIO`, `USUARIO_INACTIVO`, `ENLACE_INVALIDO`, `VERIFICACION_FALLIDA`, `CONTRASENA_CAMBIADA`, `CUENTA_DESBLOQUEADA`), con la dirección IP.
- **Correos.** Salen por Resend con la plantilla de la mesa de ayuda. Sin `RESEND_API_KEY` o sin `APP_PUBLIC_URL` no se envía el enlace y queda `ENVIO_FALLIDO`.

### Verificación en dos pasos

TOTP estándar (RFC 6238): código de 6 dígitos cada 30 segundos, compatible con Google Authenticator y Microsoft Authenticator.

**Reto.** Lo que trae `mfa` en la respuesta del login:

| Campo | Descripción |
| --- | --- |
| `challenge` | Token firmado que se envía en `verify` o `enroll`. Vence en `expires_in` segundos (`MFA_CHALLENGE_MINUTES`, 5 por defecto) y deja de servir si la contraseña cambia. |
| `mode` | `verify` si el usuario ya tiene el celular enrolado, `enroll` si es su primera vez (o se lo reiniciaron). |
| `full_name`, `issuer` | Nombre del usuario y nombre con el que la cuenta aparece en la app (`MFA_ISSUER`). |
| `qr`, `otpauth_url`, `secret`, `account` | Solo con `mode: enroll`: el QR en PNG (data URI), el enlace `otpauth://` que contiene y la clave en grupos de 4 para escribirla a mano. La clave viaja cifrada dentro del reto y solo se guarda al confirmar. |

**Reglas.**

- Se acepta el código del intervalo actual y el anterior o siguiente (±30 segundos). Un código ya usado responde `401 mfa_code_used` y no cuenta como intento fallido.
- Un código errado responde `401 invalid_mfa_code` y suma al contador de la cuenta: con `LOGIN_MAX_ATTEMPTS` errados responde `423 account_locked` por `LOGIN_LOCK_MINUTES`, igual que la contraseña. También suma al bloqueo por dirección IP.
- `verify` sin celular enrolado responde `409 mfa_enrollment_required`; `enroll` con celular ya enrolado, `409 mfa_already_enrolled`. En los dos casos el cliente vuelve a pedir la contraseña.
- Cada código de respaldo sirve una vez. Se guardan solo como huella; el secreto de la app se guarda cifrado con `DATA_ENCRYPTION_KEY`.

**Administración.** Solo `ADMINISTRADOR` y `LIDER`, sin importar la matriz de permisos. Cualquier otro rol recibe `403 forbidden`.

| Método y ruta | Descripción |
| --- | --- |
| `GET /api/mfa/settings` | `{roles: [{role, required, locked, reason?}]}`. `ADMINISTRADOR` siempre trae `required: true` y `locked: true`. `LIDER` y `BACK` nacen con `required: true`. |
| `PUT /api/mfa/roles` | `{roles: {ROL: true\|false}}` con los roles que cambian. Apagar `ADMINISTRADOR` responde `422 locked_mfa`. Devuelve `{roles, changes}`. Cada cambio queda en el historial. |
| `GET /api/mfa/users?q=&excluidos=&page=&page_size=` | Usuarios de cualquier rol con el estado de su verificación: `{users: [{id, username, full_name, role, is_active, enrolled_at, excluded, excluded_at, excluded_by, required, backup_codes_left}], total, page, page_size}`. `q` busca por nombre o cédula; `excluidos=true` trae solo la lista de exclusión. |
| `POST /api/mfa/exclusions` | `{user_id}`. Agrega al usuario a la lista de exclusión. Un Administrador responde `422 mfa_admin_not_excludable`. Devuelve `{user}`. |
| `DELETE /api/mfa/exclusions/{id}` | Quita al usuario de la lista. Devuelve `{user}`. |
| `POST /api/mfa/users/{id}/reset` | Reinicia la verificación (celular perdido): borra el secreto y los códigos de respaldo, quita el bloqueo y cierra las sesiones del usuario. Un Líder que intenta reiniciar a un Administrador recibe `403 forbidden`. Devuelve `{user}`. |
| `GET /api/mfa/audit?page=&page_size=` | Historial, del más reciente al más antiguo: `{items: [{id, accion, role, detalle, ip, created_at, actor_id, actor, actor_username, target_id, target, target_username}], total, page, page_size}`. `accion`: `ROL_ACTIVADO`, `ROL_DESACTIVADO`, `EXCLUSION_AGREGADA`, `EXCLUSION_QUITADA`, `REINICIO`, `ENROLAMIENTO` o `CODIGO_RESPALDO`. |

### Mesa de ayuda

Formulario de la pantalla de ingreso para quien no puede entrar. Las dos rutas son públicas: no piden token. Solo guardan un caso en `mesa_ayuda_casos`; no consultan ni cambian ninguna cuenta. Por estas rutas los casos no se pueden leer, cambiar ni borrar: se atienden en la [bandeja](#bandeja-de-la-mesa-de-ayuda), con sesión.

| Método y ruta | Módulo | Descripción |
| --- | --- | --- |
| `GET /api/mesa-ayuda/motivos` | Público | `{motivos: [{code, label, ayuda?, detalle_obligatorio}], detalle_min, detalle_max}`. Los motivos que ofrece el formulario, en orden. `ayuda` es un consejo que puede resolver el problema sin enviar el caso. |
| `POST /api/mesa-ayuda/casos` | Público | `{motivo, cedula, nombre, telefono, detalle?, turnstile_token?}`. `motivo` es un `code` de la lista; `cedula`, 5 a 12 dígitos (se aceptan puntos y espacios, que se quitan); `nombre`, 3 a 80 letras; `telefono`, 10 dígitos; `detalle`, hasta 500 caracteres, obligatorio (mínimo 10) si el motivo trae `detalle_obligatorio`. No lleva correo: un campo `correo` (o cualquier otro desconocido) responde `400 invalid_json`. Responde `201 {recibido: true}`. |

- **No revela si la cédula tiene cuenta.** La respuesta es la misma con una cédula registrada (con o sin correo), bloqueada o inexistente. Tampoco trae número de caso ni dice si ya había uno: el número le llega a la persona por correo.
- **Un caso abierto por cédula y motivo.** Si ya hay uno `ABIERTO` o `EN_PROCESO`, el envío responde igual (`201`), no crea otro ni cambia sus datos de contacto, le suma un reintento y no manda otro aviso.
- **Aviso de recibido, al correo registrado.** Si la cédula es de un usuario con correo, el caso guarda una copia cifrada de ese correo y deja en `mesa_ayuda_correos` el aviso con su número (`MA-000123`), que el servicio envía en segundo plano. Sin usuario o sin correo, el caso se guarda sin avisos. Más de `HELPDESK_MAIL_PER_ADDRESS` (3) casos del mismo usuario en 24 horas, entre todos los motivos: el caso se guarda y su aviso queda `OMITIDO`. La respuesta no cambia.
- **Solo desde la interfaz.** Exige la cabecera `X-TT-Client`; sin ella responde `400 invalid_request`. Otro sitio no puede hacer que el navegador de un visitante envíe casos.
- **Límites.** Más de `HELPDESK_RATE_PER_HOUR` (20) envíos por hora desde una dirección IP, contando los inválidos: `429 too_many_requests` con `Retry-After`. Más de `HELPDESK_MAX_PER_DAY` (1000) casos nuevos en 24 horas entre todas las direcciones: `503 helpdesk_unavailable`.
- **Verificación anti-bot.** Si está activa, `turnstile_token` es obligatorio, igual que en el login: `403 bot_check_failed` o `503 bot_check_unavailable`.
- Los campos inválidos responden `422 validation_error` con `fields` (`motivo`, `cedula`, `nombre`, `telefono`, `detalle`).

### Bandeja de la mesa de ayuda

Donde se atienden los casos del formulario, en **Usuarios > Mesa de ayuda**. Piden sesión y el módulo Usuarios: el Administrador, el Líder y el Back de Accesos. Cualquier otro rol recibe `403`.

| Método y ruta | Módulo | Descripción |
| --- | --- | --- |
| `GET /api/mesa-ayuda/bandeja?estado=&page=&page_size=` | Usuarios | `{casos: [caso], total, abiertos, estado, page, page_size, correo_activo}`. `correo_activo` dice si los avisos por correo se están enviando (hay `RESEND_API_KEY`). `estado`: `abiertos` (por defecto: `ABIERTO` y `EN_PROCESO`, del más antiguo al más reciente) o `cerrados` (`RESUELTO` y `DESCARTADO`, los últimos cerrados primero); otro valor responde `400 invalid_filter`. `abiertos` es cuántos casos siguen abiertos en total. `page_size` hasta 50 (20 por defecto). |
| `POST /api/mesa-ayuda/bandeja/{id}/atender` | Usuarios | Pone el caso `EN_PROCESO` a nombre de quien lo pide. Si ya lo tiene otra persona: `409 case_taken`. Devuelve `{caso}`. |
| `POST /api/mesa-ayuda/bandeja/{id}/restablecer-contrasena` | Usuarios | Contraseña temporal para la cuenta de la cédula del caso: debe cambiarla al ingresar, se le quita el bloqueo y se cierran sus sesiones. Devuelve `{caso, username, temporary_password}`; la temporal no se vuelve a mostrar. |
| `POST /api/mesa-ayuda/bandeja/{id}/reiniciar-verificacion` | Usuarios | Reinicia la verificación en dos pasos de esa cuenta, igual que `POST /api/mfa/users/{id}/reset`, y lo deja en su historial con el número del caso. Devuelve `{caso}`. |
| `POST /api/mesa-ayuda/bandeja/{id}/cerrar` | Usuarios | `{resultado, nota}`. `resultado`: `RESUELTO` o `DESCARTADO`; `nota`, 5 a 500 caracteres, sin una contraseña temporal (le llega a la persona por correo). Deja en cola el aviso de cierre si el caso tiene correo; si el de recibido quedó `OMITIDO`, este también. Devuelve `{caso}`. |

`caso`: `{id, motivo, motivo_label, cedula, nombre, telefono, correo, detalle, estado, reintentos, ultimo_intento_at, created_at, atendido_por_id, atendido_por, atendido_at, nota, cuenta, avisos}`. `telefono` y `correo` llegan descifrados. `correo` es el correo registrado del usuario cuando llegó el caso, o `null` si la cédula no tenía usuario con correo (ese caso no tiene avisos). `avisos`: `[{tipo, estado, enviado_at, error}]`, con `tipo` `RECIBIDO` o `CERRADO` y `estado` `PENDIENTE`, `ENVIADO`, `FALLIDO` u `OMITIDO`; `error` dice por qué falló o no se envió. `cuenta` es el usuario cuya cédula es la del caso, o `null` si no hay ninguno: `{administrable, role, id, full_name, tienda, regional, entidad, is_active, locked, must_change_password, mfa_required, mfa_enrolled, last_login_at}`. Si quien consulta no administra esa cuenta solo trae `{administrable: false, role}`.

- **Solo cuentas que quien atiende administra** (las de los roles que puede crear), activas y que no sean la suya. Si no: `403 forbidden`. Sin cuenta con esa cédula: `409 no_account`. Cuenta desactivada: `409 account_inactive`.
- **Restablecer, reiniciar y cerrar** los puede hacer cualquiera de los tres aunque otra persona tenga el caso, para que no quede atascado. Las dos primeras dejan el caso `EN_PROCESO` a nombre de quien las hizo.
- **Un caso cerrado no cambia más:** cualquier acción responde `409 case_closed`. Si la persona vuelve a escribir con el mismo motivo, llega como caso nuevo.
- El Back de Accesos solo reinicia la verificación por esta vía, desde un caso abierto. `POST /api/mfa/users/{id}/reset` sigue siendo del Administrador y el Líder.

## catalog-form-service

| Método y ruta | Módulo | Descripción |
| --- | --- | --- |
| `GET /api/catalogs` | Sesión | Catálogos activos agrupados por tipo. |
| `GET /api/form/rules` | Sesión | Reglas de validación del formulario. Incluye `escalation_other_code` (`OTRO_MOTIVO`) y `escalation_other_max_length` (200), para que el formulario sepa cuándo pedir "¿Cuál otro motivo?". |
| `GET /api/catalogs/items?type=` | Catálogos | Valores de un tipo, incluidos los inactivos. |
| `POST /api/catalogs/items` | Catálogos | `{catalog_type, label, parent_id?, validation_pattern?, estado_resultante?, sort_order?, alcance_general?}`. |
| `PATCH /api/catalogs/items/{id}` | Catálogos | `{label?, is_active?, sort_order?, parent_id?, validation_pattern?, estado_resultante?, alcance_general?}`. |

Tipos de catálogo: `REGIONAL`, `TIENDA`, `OPERACION`, `PRODUCTO`, `TIPO_DOCUMENTO`, `RESULTADO_GESTION`, `MOTIVO_CANCELACION`, `MOTIVO_ESCALAMIENTO`, `ENTIDAD`.

- `TIENDA` exige `parent_id` (su regional).
- `TIPO_DOCUMENTO` admite `validation_pattern` (expresión regular del número).
- `RESULTADO_GESTION` exige `estado_resultante`: `GESTIONADO` o `RETOMAR`.
- `MOTIVO_ESCALAMIENTO` son los motivos del formulario. El de código `OTRO_MOTIVO` es el que exige el texto libre.
- `ENTIDAD` son las entidades de Call Center. **Solo `ADMINISTRADOR` las crea y las cambia**: cualquier otro rol, aunque tenga el módulo Catálogos, recibe `403 forbidden`. `alcance_general: true` marca la entidad que ve a todas (Tigo). Una entidad con usuarios activos no se puede desactivar (`422` con `fields.is_active`).

## leads-queue-service

| Método y ruta | Módulo | Descripción |
| --- | --- | --- |
| `POST /api/solicitudes` | Formulario | Registra una solicitud de cualquier operación. La respuesta trae la solicitud con los datos ocultos. Máximo 10 por usuario y por minuto (`429`). |
| `GET /api/solicitudes/abierta?tipo_documento_id=&numero_documento=` | Formulario | Dice si el cliente ya tiene una solicitud abierta: `{abierta: null}` o `{abierta: {id, estado_gestion, created_at}}`. El formulario la usa para avisar antes de guardar. Máximo 30 por usuario y por minuto. |
| `GET /api/queue` | Gestión | Cola de pendientes de la operación de quien consulta, compartida entre las entidades de Call Center, en orden FIFO: `{total, items, entidad_id, entidad}`. Los datos del cliente van ocultos. `entidad` es el nombre de su entidad, o `Todas` para el Administrador. Sin entidad asignada sale vacía, con `aviso`. |
| `POST /api/queue/take-next` | Gestión | Toma automática de la más antigua de su entidad. Devuelve la solicitud con los datos completos. |
| `POST /api/queue/{id}/take` | Gestión | Toma manual. Si es de otra operación, o ya la gestiona otra entidad de Call Center, responde `404 not_found`, igual que si no existiera; si está a su alcance pero ya la tomó otro, `409 not_available`. Al tomarla, la solicitud queda con la `entidad_call_id` del asesor. |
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
  "numero_qr": "3109876543",
  "motivo_escalamiento_id": 41,
  "motivo_escalamiento_otro": ""
}
```

`motivo_escalamiento_id` es obligatorio: un valor activo del catálogo `MOTIVO_ESCALAMIENTO` (`422` con `fields.motivo_escalamiento_id`). Si es el de código `OTRO_MOTIVO`, `motivo_escalamiento_otro` es obligatorio, de máximo 200 caracteres, y se guarda normalizado (sin espacios dobles ni en los extremos, con la primera letra en mayúscula); con cualquier otro motivo ese texto no se guarda. Cada solicitud trae `motivo_escalamiento_id`, `motivo_escalamiento`, `motivo_escalamiento_otro`, `entidad_call_id` y `entidad_call`, y su historial empieza con "Solicitud registrada en tienda. Motivo de escalamiento: …".

Un cliente (tipo y número de documento) solo puede tener una solicitud abierta, sin importar el producto o la operación. Si ya tiene una, responde `409` con `code: duplicate_request` y los datos de esa solicitud: `solicitud_id`, `estado` y `created_at`. Con todas sus solicitudes en `GESTIONADO` se puede registrar de nuevo. Reabrir una solicitud (`POST /api/gestion/{id}/reopen`) aplica la misma regla.

## search-reporting-service

| Método y ruta | Módulo | Descripción |
| --- | --- | --- |
| `GET /api/search?q=&by=&entidad_call=` | Búsqueda | `by`: `auto`, `documento`, `telefono`, `nombre` o `id`. `entidad_call` (opcional): id de una entidad de Call Center, para traer solo las gestiones de esa entidad; quien está limitado a una y pide otra recibe `403 forbidden_scope`. Por documento o teléfono hay que escribir el número completo (la base guarda una huella, no el dato). Solo trae solicitudes dentro del alcance de quien busca (su entidad o su regional), con cualquier criterio. Los resultados salen con los datos ocultos para todos los roles. Máximo 50 resultados y 30 búsquedas por usuario y por minuto. |
| `GET /api/search/solicitudes/{id}` | Búsqueda | Detalle e historial de una solicitud, con los datos del cliente ocultos y el estado y las observaciones completos. Fuera del alcance responde `404 not_found`, igual que una que no existe. La solicitud trae `assigned_agent_role` y `assigned_agent_entidad_id`, para saber si quien la tiene asignada aún la puede terminar. Máximo 60 por usuario y por minuto. |
| `GET /api/reports/dashboard?range=&entidad=&entidad_call=&motivo_escalamiento=` | Informes | `range`: `today`, `7d`, `30d` o `custom` (con `desde` y `hasta`). `entidad` (opcional): id de una operación para filtrar todo el panel. `entidad_call` (opcional): id de una entidad de Call Center; un Supervisor Call de un aliado recibe el de su entidad con `entidad_call_fija: true`, y pedir otra responde `403 forbidden_scope`. `motivo_escalamiento` (opcional): id de un motivo. Un filtro que no es un valor de su catálogo responde `400 invalid_filter`. El panel trae `por_motivo_escalamiento` (`[{id, motivo, cantidad}]`, las radicadas en el rango por motivo) y, en cada agente, `entidad_call`. Panel general, por agente, por tienda, por asesor de tienda y por resultado, más `cola_por_entidad` (`entidad_id`, `entidad`, `pendientes`, `en_gestion`, `por_retomar`, `pendiente_mas_antigua`, `asesores`) y `asesores_mixto` (asesores de Call Center sin entidad). El panel se limita al alcance de quien consulta: un Supervisor Call recibe el de su entidad, con `entidad_fija: true`, y pedir otra con `entidad` responde `403 forbidden_scope`; un Supervisor Tienda recibe el de su regional (`regional_scope_id`), o el de su tienda (`tienda_scope_id`) con `REPORT_SCOPE_SUPERVISOR_TIENDA=TIENDA`. |

Este servicio no expone ninguna operación de escritura.

## Salud

Cada servicio responde dos comprobaciones, pensadas para la plataforma de despliegue:

| Ruta | Qué comprueba | Para qué se usa |
| --- | --- | --- |
| `GET /healthz` | Que el servicio responde y llega a la base de datos. Devuelve `{"service": "...", "status": "ok"}`, o `503` si la base no contesta. | Disponibilidad: mientras falle, esa copia no recibe tráfico. |
| `GET /livez` | Solo que el proceso responde. Devuelve `{"status": "ok"}` sin consultar la base. | Vida: si deja de responder, la plataforma reinicia la copia. Una caída de la base no reinicia los servicios. |
