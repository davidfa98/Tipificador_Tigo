# Informe de seguridad, rendimiento y cumplimiento

21 de diciembre de 2026. Revisión de toda la plataforma: `gateway-auth-service`,
`catalog-form-service`, `leads-queue-service`, `search-reporting-service` y
`frontend-ui`. Todo se midió en una copia local, nunca en producción.

## Resumen

- **Seguridad.** Ningún hallazgo crítico. Un hallazgo **alto**, ya corregido:
  cualquiera, sin cuenta, podía frenar el ingreso de todos repitiendo "olvidé mi
  contraseña". Quedan cuatro medios y nueve bajos con su recomendación.
- **Rendimiento.** La plataforma **supera la meta de 1.000 gestiones por hora**
  con los 1.480 usuarios conectados a la vez: unas 4.200 por hora al ritmo
  normal y unas 9.100 en el pico, con 0 errores. Ya la superaba antes de los
  cambios; lo que mejoró es la holgura: la base trabaja la mitad y las consultas
  pesadas tardan entre la mitad y la tercera parte.
- **Verificación en dos pasos.** Retirada por completo. Todos entran solo con
  cédula y contraseña, y no se borró ningún dato.
- **Legal.** La plataforma ya publica su política de datos personales, su aviso
  de cookies y sus condiciones de uso. **Falta que la empresa ponga sus datos**
  y resuelva los puntos de [Pendientes legales](#pendientes-legales).

## 1. Seguridad

| # | Severidad | Hallazgo | Evidencia | Estado |
| --- | --- | --- | --- | --- |
| 1 | **Alto** | Pedir el enlace de contraseña es público y no tenía tope antes de llegar a la base. Cada llamada abría una transacción y guardaba un renglón, así que repetirla ocupaba las conexiones del ingreso y hacía crecer la auditoría sin límite. | `services/gateway-auth-service/clave_autogestion.go:189` (antes, línea 186) | **Corregido.** Tope de 10 por minuto por dirección, en memoria, antes de tocar la base. Con prueba automática. |
| 2 | Medio | Sin el segundo paso, las cuentas que administran usuarios dependen solo de la contraseña, y la verificación anti-bot viene sin activar. | `.do/app.yaml:178` | Decisión tuya (objetivo 3). Activar Turnstile en el ingreso. |
| 3 | Medio | Al cambiar la contraseña no hay límite de intentos sobre la contraseña actual. Quien use una sesión ajena abierta puede probar claves, y cada intento ocupa el turno del ingreso. | `services/gateway-auth-service/auth_handlers.go:473` | Pendiente: tope por usuario. |
| 4 | Medio | No queda registro en la base de quién desactivó a un usuario o le restableció la contraseña. | `services/gateway-auth-service/users_handlers.go:948` | Pendiente: tabla de auditoría de usuarios. |
| 5 | Medio | Los servicios se conectan a la base con el usuario dueño (`doadmin`), que puede borrar tablas. | `docs/DIGITALOCEAN.md:101` | Pendiente: usuario propio con menos permisos. |
| 6 | Bajo | La cédula y el teléfono buscados viajan en la dirección de la petición. Los servicios no la registran, pero un intermediario podría. | `services/search-reporting-service/search.go:148`, `services/leads-queue-service/create.go:265` | Pendiente: pasarlos al cuerpo. |
| 7 | Bajo | Quien conozca una cédula puede bloquearle la cuenta 15 minutos con 5 intentos fallidos. | `services/gateway-auth-service/auth_handlers.go:289` | Aceptado: es el costo del bloqueo. El tope por dirección lo limita. |
| 8 | Bajo | Renovar la sesión es público y hace una consulta corta sin tope propio. | `services/gateway-auth-service/auth_handlers.go:392` | Pendiente: tope por dirección. |
| 9 | Bajo | Los límites de intentos se cuentan en cada copia: con dos copias, el tope real es el doble. | `services/shared/ratelimit/ratelimit.go` | Aceptado por ahora. |
| 10 | Bajo | El nombre del cliente y las observaciones no se cifran en la base, y no hay cambio de llave. | `services/shared/pii/pii.go:42` | Pendiente. El nombre se necesita para buscar. |
| 11 | Bajo | El token de acceso lleva la cédula y el nombre del empleado. Dura 10 minutos y vive solo en memoria. | `services/gateway-auth-service/auth_handlers.go:150` | Pendiente: dejar solo el id. |
| 12 | Bajo | La contraseña temporal reparte las letras de forma un poco desigual y se calcula fuera del turno del ingreso. | `services/gateway-auth-service/users_handlers.go:328` y `:975` | Pendiente, impacto mínimo. |
| 13 | Bajo | Las llaves de ejemplo de `.env.example` son públicas y el servicio las aceptaría. | `.env.example:29` | Confirma que producción usa llaves propias. |
| 14 | Bajo | Los secretos y códigos de la verificación retirada siguen guardados (cifrados o como huella). | `services/shared/dbschema/dospasos.go` | Borrarlos con el script opcional cuando ya no se vaya a volver atrás. |

### El hallazgo alto, medido

Una sola máquina repitiendo la llamada con 200 conexiones, contra una copia del
ingreso con sus 5 conexiones de producción:

| | Sin ataque | Con ataque, antes | Con ataque, después |
| --- | --- | --- | --- |
| Renovar la sesión de otro usuario (p50 / p95) | 4 / 57 ms | 749 / 1.182 ms | 22 / 57 ms |
| Ingreso de otro usuario (p50 / p95) | 83 / 95 ms | 1.169 / 1.537 ms | 127 / 176 ms |
| Renglones guardados en 21 segundos | 0 | 11.565 | 10 |

### Lo que se revisó y está bien

- **Inyección SQL:** todas las consultas usan parámetros; no hay texto del
  usuario pegado al SQL.
- **XSS:** la interfaz no usa `dangerouslySetInnerHTML` y la política de
  contenido solo permite código propio (`frontend-ui/index.html`).
- **CSRF y CORS:** cookie `HttpOnly`, `Secure` y `SameSite=Strict`
  (`services/gateway-auth-service/auth_handlers.go:166`), cabecera propia
  obligatoria y ninguna apertura CORS.
- **Roles:** cada ruta comprueba el permiso en el servidor. El bloqueo de
  Gestión para Asesor y Supervisor Tienda está fijo en el código y el
  Administrador no lo puede quitar (`services/shared/auth/permissions.go:63`).
  Solo el Administrador crea o administra a Administradores, Líderes y Back de
  Accesos (`services/shared/auth/auth.go:68`).
- **Datos personales:** cédula y teléfonos cifrados con AES-256-GCM en la base y
  ocultos en listas y búsquedas (`services/shared/pii/pii.go`).
- **Secretos:** ninguno en el repositorio ni en su historial. El servicio no
  arranca con una llave corta o sin configurar.
- **Fuerza bruta en el ingreso:** tope por minuto y bloqueo por dirección, y
  bloqueo de la cuenta 15 minutos tras 5 fallos.

## 2. Rendimiento

**Cómo se midió.** Base PostgreSQL 16 con 1 millón de solicitudes y 5 millones
de registros de historial (muy por encima del volumen actual), con 2
procesadores y un pool en modo transacción, como el plan de la guía de
despliegue. Los mismos 1.480 usuarios (900 de tienda, 480 de call, 100
supervisores) y la misma base restaurada antes de cada prueba. Una copia de cola,
catálogos y búsqueda, y el ingreso con la capacidad de sus dos copias.

### Prueba de carga, antes y después

Tiempos p50 / p95 en milisegundos.

| Acción | Ritmo normal, antes | Ritmo normal, después | Pico, antes | Pico, después |
| --- | --- | --- | --- | --- |
| Ver la cola | 3 / 57 | 2 / 12 | 20 / 139 | 7 / 18 |
| Toma automática | 16 / 318 | 10 / 30 | 24 / 196 | 11 / 185 |
| Mis gestiones | 9 / 28 | 8 / 15 | 14 / 60 | 8 / 19 |
| Resumen por agente | 5 / 180 | 3 / 40 | 75 / 337 | 21 / 53 |
| Guardar avance | 7 / 27 | 6 / 13 | 15 / 66 | 7 / 15 |
| Cerrar gestión | 9 / 32 | 8 / 15 | 16 / 64 | 8 / 16 |
| Registrar solicitud | 8 / 26 | 8 / 12 | 11 / 47 | 8 / 18 |
| Búsqueda | 6 / 21 | 5 / 11 | 10 / 42 | 6 / 17 |
| Informes | 2 / 10 | 2 / 7 | 3 / 26 | 2 / 9 |
| Ingreso | 318 / 336 | 309 / 329 | 316 / 346 | 313 / 337 |
| **Informe más lento** | 6.875 | 1.801 | 10.694 | 4.723 |
| **Gestiones por hora** | 4.236 | 4.266 | 9.314 | 9.085 |
| **Registros por hora** | 1.795 | 1.790 | 10.763 | 10.777 |
| **Errores** | 0 de 42.948 | 0 de 42.947 | 0 de 36.077 | 0 de 36.006 |
| **Uso de la base** | 33 % | 17 % | 41 % | 21 % |

Ritmo normal: cada asesor tarda unos 5 minutos por gestión. Pico: 2 minutos y
medio, y seis veces más registros. El ritmo lo fija la prueba, no el límite de la
plataforma, por eso es parecido antes y después.

### Consultas, sin ayuda de las cachés

Mediana y percentil 95, en milisegundos. En la operación real la mayoría de
estas respuestas salen de la memoria del servicio.

| Consulta | Antes | Después |
| --- | --- | --- |
| Cola de Gestión | 24 / 27 | 10 / 12 |
| Resumen por agente | 44 / 51 | 19 / 22 |
| Toma automática | 9,9 / 12 | 9,4 / 11 |
| Informes de hoy (Líder) | 230 / 258 | 202 / 228 |
| Informes 7 días (Líder) | 877 / 949 | 559 / 655 |
| Informes 30 días (Líder) | 2.126 / 2.922 | 1.088 / 1.190 |
| Informes 30 días (Líder, solo Tigo) | 2.326 / 2.652 | 755 / 821 |
| Informes 30 días (Supervisor Call) | 2.285 / 2.949 | 740 / 806 |
| Informes 30 días (Supervisor Tienda) | 1.980 / 2.145 | 789 / 839 |
| Búsqueda por documento | 4,0 / 4,4 | 3,9 / 5,3 |
| Búsqueda por nombre muy común | 6,3 / 7,3 | 5,8 / 7,3 |

Se comparó la respuesta de la versión anterior y de la nueva sobre la misma base
en 60 combinaciones de rol, rango y filtros: **los informes dan los mismos
números**. Lo único que varió fue la comparación con el periodo anterior, que se
mueve con la hora en que se consulta; esa consulta no se cambió.

### Conexiones y plan de DigitalOcean

- En el pico hubo como máximo 19 conexiones activas y **ninguna esperó**. El
  pool contratado tiene 50, y la base de 4 GB admite 97 según la
  [documentación de DigitalOcean](https://docs.digitalocean.com/products/databases/postgresql/details/limits/).
  No hace falta un plan mayor para esta carga.
- Las cuatro clases de servicio con dos copias pueden abrir hasta 50 conexiones,
  justo el tamaño del pool. Si se agregan copias, hay que subirlo.
- **El punto débil es el ingreso al empezar el turno.** Comprobar una contraseña
  es costoso a propósito. Con los 1.480 entrando en 5 minutos, todos pasaron; con
  todos en 3 minutos, 466 recibieron el aviso de esperar y reintentar.

### Interfaz

- La carga inicial pesa 283 KB comprimidos (antes 284) y no pide nada a terceros.
  En un celular de gama media con datos lentos, el ingreso aparece en 1,7
  segundos, igual que antes.
- **No hay peticiones repetidas:** cada pantalla pide sus datos una vez. Gestión
  refresca la cola cada 10 segundos y, si nada cambió, la respuesta va vacía.
- En ese celular, Gestión, Búsqueda e Informes tardan entre 0,34 y 0,57 segundos
  desde el toque, igual que antes. Cerca de la mitad es la demora de la red
  simulada. En computador, todas quedan por debajo de 0,1 segundos.

### Qué se cambió

- **Cola:** un índice solo con lo pendiente. Contar la cola, que la pantalla pide
  cada 10 segundos, ya no visita la tabla. Si la página no se llena, ni siquiera
  se cuenta.
- **Resumen por agente:** un índice con las acciones del historial y otro con lo
  que está en curso.
- **Informes:** los dos índices por fecha ahora traen dentro las columnas que se
  consultan, y el informe por agente recorre el historial una vez y no dos.
- **Limpieza automática** más frecuente en las dos tablas grandes, para que esos
  índices sigan siendo rápidos.

Se crean solos al desplegar. Con 1 millón de solicitudes tardaron 3 segundos en
total, durante los que no se puede registrar ni gestionar; con el volumen de hoy
es instantáneo. Ocupan unos 270 MB netos a esa escala.

## 3. Retiro de la verificación en dos pasos

- Se quitaron las pantallas (código, QR, códigos de respaldo y la pestaña de
  Usuarios), las rutas `/api/auth/mfa/*` y `/api/mfa/*`, el reinicio desde la
  mesa de ayuda y las variables `MFA_*`.
- **La migración no borra nada.** Las columnas y tablas `mfa_*` quedan como
  archivo, con una nota que dice que están retiradas. Se probó sobre una base con
  un Administrador, un Líder y un Back de Accesos enrolados: con la versión
  anterior se les pedía el código; con la nueva entran directo, y sus datos
  quedaron idénticos.
- Para volver atrás basta desplegar la versión anterior.
- `database/eliminar_datos_dos_pasos.sql` borra ese archivo cuando se decida. Es
  manual y no tiene vuelta atrás.

**Qué implica.** Las cuentas que administran usuarios quedan protegidas solo por
la contraseña. Se recomienda activar la verificación anti-bot del ingreso
(Turnstile), que ya está integrada, y tener pocos Administradores.

## 4. Cookies, datos personales y aspectos legales

Qué quedó en la plataforma:

- **`/legal/privacidad`, `/legal/cookies` y `/legal/terminos`**, públicas y
  enlazadas desde el ingreso y desde el menú del usuario.
- **Aviso de cookies en el ingreso.** La plataforma usa una sola cookie, la de la
  sesión. No hace falta un panel para aceptar o rechazar porque no hay cookies
  opcionales. Una prueba automática falla si algún día se guarda algo que la
  página no declara.
- **Aviso en el formulario** para que el asesor informe al cliente antes de
  registrar sus datos.

### Pendientes legales

Dependen de la empresa; el código no los puede resolver. Los textos son una base
y **debe revisarlos un abogado**.

| Prioridad | Pendiente | Por qué |
| --- | --- | --- |
| Alta | Poner la razón social, el NIT, el domicilio, la dirección, el correo y el teléfono en las variables `VITE_LEGAL_*`. | Sin ellos la política no identifica al responsable (Decreto 1377 de 2013, artículo 13). La página lo advierte mientras falten. |
| Alta | Confirmar que existe la autorización del cliente y que se puede probar. | La plataforma no la registra: se retiró a pedido de la operación. La ley la exige previa, expresa e informada (Ley 1581 de 2012, artículo 9; Decreto 1377, artículos 5 y 8). Si no se obtiene por otro canal, hay que volver a pedirla en el formulario. |
| Alta | Definir por contrato si la empresa es responsable o encargada frente a Tigo y Coltel. | Cambia quién responde ante el cliente y ante la SIC (Decreto 1377, artículo 25). |
| Media | Firmar los acuerdos de tratamiento de datos con DigitalOcean, Resend y Cloudflare. | Los datos salen del país (Decreto 1377, artículos 24 y 25). |
| Media | Definir cuánto tiempo se conservan las solicitudes y borrar las vencidas. | Solo se pueden guardar mientras se necesiten (Decreto 1377, artículo 11). Hoy no hay borrado automático. |
| Media | Revisar si hay que registrar la base en el Registro Nacional de Bases de Datos. | Obliga a sociedades con activos superiores a 100.000 UVT (Decreto 90 de 2018). |
| Media | Revisar horarios y canales de contacto al cliente. | La Ley 2300 de 2023 los limita para ciertos contactos comerciales y de cobranza. |

## 5. Pendientes y recomendaciones

1. **Antes de fusionar:** poner los datos de la empresa en las variables
   `VITE_LEGAL_*`. Se puede fusionar sin ellos, pero la página mostrará que
   faltan.
2. **Activar Turnstile** en el ingreso. Es lo que mejor compensa el retiro de los
   dos pasos.
3. **Ingreso al inicio del turno:** escalonar la entrada o agregar una copia de
   `gateway-auth-service`.
4. **Corregir los hallazgos medios:** tope al cambiar la contraseña, registro de
   cambios de usuarios y un usuario de base con menos permisos.
5. **Medir en DigitalOcean** con la operación detenida. Estas cifras son de una
   copia local: sirven para comparar antes y después, no son una garantía de los
   tiempos en producción.
6. **Índices sin uso en las pruebas:** `solicitudes_entidad_call_idx`,
   `solicitudes_creador_idx` y `solicitudes_agente_idx`. No los quité: conviene
   confirmarlo con el uso real de producción.
7. **Datos archivados de los dos pasos:** borrarlos en unas semanas con el script
   opcional.

## Cómo repetir las mediciones

Los pasos están en [`services/loadtest/README.md`](../services/loadtest/README.md)
y [`tests/README.md`](../tests/README.md). Contra el despliegue real, solo con la
operación detenida: Actions > **Prueba de carga** > opción de 1480 usuarios.
