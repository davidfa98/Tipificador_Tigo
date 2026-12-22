# Auditoría de rendimiento y seguridad

> **Documento histórico.** Es la auditoría de comienzos de diciembre de 2026 y se
> conserva como estaba. La revisión posterior, con 1.480 usuarios conectados, un
> millón de solicitudes, el retiro de la verificación en dos pasos y los avisos
> legales, está en [INFORME_SEGURIDAD_RENDIMIENTO.md](INFORME_SEGURIDAD_RENDIMIENTO.md).
> Donde este documento habla de la verificación en dos pasos, ya no aplica: se
> retiró.

Diciembre de 2026. Qué se midió, qué se cambió y cómo quedó la plataforma con
100 veces el volumen de datos de hoy. Todo lo que aparece aquí se puede repetir
con `tests/` y `services/loadtest` (ver [Cómo repetir las mediciones](#cómo-repetir-las-mediciones)).

## Resumen

- **Con 200 000 solicitudes y un millón de registros de historial ningún
  endpoint pasa de 300 ms** y en escritorio cada pantalla queda completa entre
  48 y 76 ms después del clic.
- **La cola pasó de 30 ms a 5 ms** y la búsqueda por nombre de 25 ms a 6 ms. La
  causa era una sola: el pool de conexiones obliga a la base a planear cada
  consulta de nuevo, y la consulta base de solicitudes cruzaba 10 tablas.
  Planearla costaba hasta 20 ms; ejecutarla, menos de 1 ms.
- **Los informes ya no se calculan en cada clic.** Salen de una copia en memoria
  por alcance, entidad y rango que se recalcula sola cada minuto: 2 ms en vez
  de 185 ms.
- **Prueba de carga con 200 usuarios: 0 fallos**, dos veces seguidas. En el día
  de pruebas hubo 7 951 tomas de solicitudes y ninguna colisión.
- **Memoria estable.** Cada servicio usa menos de 20 MB después de la carga
  (el contenedor tiene 512 MB) y la pestaña del asesor termina un turno de 8
  horas en 6,4 MB, igual que en la primera hora.
- **Un turno de un asesor descarga 2,8 MB en vez de 13,2 MB**, porque lo que no
  cambió ya no viaja.
- **Seguridad: 10 hallazgos corregidos**, ninguno crítico. Los permisos por rol,
  el alcance por entidad y regional, la inyección SQL y el texto malicioso ya
  estaban bien y ahora quedan cubiertos por 51 pruebas de API.
- **El ingreso no cambió.** Cédula y contraseña, y un código de 6 dígitos para
  quien tiene verificación en dos pasos. Hay pruebas de navegador que lo vigilan.

Lo que no se logró o queda con matices está en [Límites y pendientes](#límites-y-pendientes).

## Cómo se midió

- **Réplica local de producción.** Los cuatro servicios con un procesador cada
  uno y los mismos topes de conexiones del despliegue (3, 2, 6 y 4), PostgreSQL
  16 detrás de PgBouncer en modo transacción con 15 conexiones, e informes con
  `REPORT_CACHE_SECONDS=60`.
- **Usuarios simultáneos: 200** (80 de tienda, 100 de call center y 20
  supervisores, con 10 registros por segundo), la capacidad para la que está
  dimensionado el despliegue.
- **Volumen simulado:** 207 091 solicitudes y 1 029 789 registros de historial,
  repartidos en 180 días entre las entidades, regionales, tiendas y productos
  del catálogo, cifrados como los reales. Se crean con
  `services/loadtest/volumen`.
- **Antes y después se midieron en la misma máquina y sobre los mismos datos.**
  "Antes" es la versión que estaba en `main`.
- No se midió contra el despliegue real: estas cifras comparan una versión con
  otra, no reemplazan la prueba de carga sobre DigitalOcean.

## Antes y después por microservicio

Memoria residente después de la prueba de carga de 200 usuarios, y tiempo de
los endpoints principales de cada servicio con el volumen simulado (mediana y
percentil 95 de 20 llamadas seguidas, en milisegundos).

| Servicio | Memoria antes | Memoria después | Endpoint | Antes, sin caché | Después, sin caché | Después, como corre |
| --- | --- | --- | --- | --- | --- | --- |
| gateway-auth-service | 20,1 MB | 18,4 MB | `POST /api/auth/login` | 60,8 / 63,7 | 61,5 / 65,4 | 61,7 / 62,5 |
| | | | `POST /api/auth/refresh` | 2,2 / 3,1 | 1,9 / 2,2 | 1,6 / 2,2 |
| | | | `GET /api/users` | 4,5 / 6,3 | 4,7 / 7,0 | 3,5 / 4,9 |
| catalog-form-service | 10,4 MB | 9,0 MB | `GET /api/catalogs` | 1,5 / 1,6 | 1,7 / 2,6 | 1,1 / 1,6 |
| leads-queue-service | 18,3 MB | 17,8 MB | `GET /api/queue` | 30,4 / 35,3 | 5,3 / 8,3 | 1,7 / 5,0 |
| | | | `GET /api/gestion/mine` | 14,9 / 18,1 | 3,9 / 6,7 | 3,3 / 7,4 |
| | | | `POST /api/queue/take-next` | 7,0 / 9,7 | 4,5 / 6,0 | 5,6 / 7,6 |
| | | | `POST /api/solicitudes` | 6,3 / 9,3 | 5,4 / 6,4 | 4,0 / 6,5 |
| | | | `GET /api/gestion/agents-summary` | 21,9 / 30,6 | 21,1 / 41,3 | 1,5 / 2,8 |
| search-reporting-service | 15,6 MB | 14,4 MB | `GET /api/search` por documento | 5,2 / 7,0 | 2,6 / 4,2 | 2,3 / 3,2 |
| | | | `GET /api/search` por teléfono | 8,3 / 10,6 | 3,6 / 3,9 | 3,0 / 3,5 |
| | | | `GET /api/search` por nombre muy común | 24,5 / 25,7 | 5,8 / 7,5 | 5,2 / 6,7 |
| | | | `GET /api/reports/dashboard` hoy | 53,4 / 61,2 | 57,7 / 70,9 | 1,9 / 3,8 |
| | | | `GET /api/reports/dashboard` 30 días | 184,9 / 198,0 | 184,5 / 212,0 | 1,6 / 5,7 |

- "Sin caché" apaga las cachés para ver cuánto cuesta cada consulta. "Como
  corre" es con la configuración de producción.
- El ingreso tarda lo mismo a propósito: es la comprobación de la contraseña.
- Una segunda prueba de carga seguida sobre los mismos procesos dejó la memoria
  en 19,6, 12,7, 18,6 y 16,8 MB: no se acumula.
- La tabla completa, con los 42 endpoints, sale de `npm run medir:endpoints`.

## Antes y después por pantalla

Tiempo desde el clic en el menú hasta que la pantalla queda completa y deja de
cambiar, con el volumen simulado. Mediana de 5 a 7 repeticiones en un navegador
real.

| Pantalla | Escritorio antes | Escritorio después | Celular antes | Celular después |
| --- | --- | --- | --- | --- |
| Ingreso, primera carga sin nada guardado | 110 ms | 110 ms | 1 926 ms | 1 561 ms |
| Ingreso, del clic en Ingresar a ver la cola | 182 ms | 190 ms | 740 ms | 706 ms |
| Formulario | 51 ms | 48 ms | 248 ms | 250 ms |
| Gestión | 64 ms | 61 ms | 384 ms | 365 ms |
| Búsqueda (incluye escribir y buscar) | 92 ms | 76 ms | 372 ms | 369 ms |
| Informes | 115 ms | 62 ms | 832 ms | 397 ms |
| Usuarios | 53 ms | 55 ms | 261 ms | 289 ms |
| Catálogos | 52 ms | 50 ms | 237 ms | 239 ms |

"Celular" es un teléfono de gama media emulado con datos lentos: 150 ms de
latencia por petición, 1,6 Mbps de bajada y un procesador 4 veces más lento.
De cada cifra de celular, entre 150 y 180 ms son la latencia de la red
simulada. Entre una corrida y otra las cifras de celular varían unos 40 ms.

### Peso de la carga inicial

Lo que baja el navegador para mostrar el ingreso, ya comprimido.

| | Antes | Después |
| --- | --- | --- |
| JavaScript | 130,6 KB | 108,6 KB |
| CSS | 103,7 KB | 61,4 KB |
| Fuentes | 51,6 KB, más la letra Lato que se pedía a Google (unos 47 KB) | 97,6 KB, con la letra incluida |
| Logo | 7,9 KB | 7,9 KB |
| HTML | 0,9 KB | 0,9 KB |
| Total propio | 295,1 KB | 276,9 KB |
| Peticiones a terceros | Google Fonts, que además frenaba el primer pintado | Ninguna |
| Carpeta compilada | 2,7 MB | 1,0 MB |

En la medición de "antes" Google Fonts estuvo bloqueado, así que el tiempo real
de la versión anterior era algo mayor que el de la tabla.

### Memoria de la pestaña en un turno

Un asesor de call center con Gestión abierta 8 horas: cerca de 2 900 refrescos
de la cola, idas y vueltas a Búsqueda cada 5 minutos y solicitudes nuevas
entrando. Memoria viva después de forzar el recolector.

| | Escritorio antes | Escritorio después | Celular antes | Celular después |
| --- | --- | --- | --- | --- |
| Memoria en la hora 1 | 6,30 MB | 6,00 MB | 6,30 MB | 6,05 MB |
| Memoria en la hora 8 | 6,77 MB | 6,40 MB | 6,81 MB | 6,46 MB |
| Elementos en pantalla | 3 654 | 2 518 | 3 652 | 2 507 |
| Peticiones del turno | 5 285 | 5 285 | 5 283 | 5 285 |
| Respondidas "sin cambios" | 0 | 4 177 | 0 | 4 177 |
| Descargado en el turno | 13,2 MB | 2,8 MB | 13,3 MB | 2,8 MB |

La pestaña ya era estable y lo sigue siendo. No había fuga: los elementos y los
escuchadores de eventos no crecen en ninguna de las dos versiones.

## Prueba de carga

200 usuarios (80 de tienda, 100 de call center, 20 supervisores), 10 registros
por segundo durante 2 minutos, con el volumen simulado. Milisegundos.

| Petición | Antes p50 / p95 / p99 | Después p50 / p95 / p99 |
| --- | --- | --- |
| `GET /api/queue` | 22 / 29 / 33 | 4 / 6 / 8 |
| `GET /api/gestion/mine` | 13 / 17 / 20 | 4 / 7 / 7 |
| `POST /api/queue/take-next` | 5 / 7 / 10 | 4 / 6 / 8 |
| `POST /api/gestion/{id}/close` | 5 / 7 / 11 | 4 / 7 / 9 |
| `POST /api/solicitudes` | 4 / 7 / 9 | 4 / 6 / 8 |
| `GET /api/search` | 5 / 11 / 13 | 3 / 9 / 12 |
| `GET /api/gestion/agents-summary` | 13 / 18 / 23 | 19 / 30 / 38 |
| `GET /api/reports/dashboard` | 2 / 161 / 166 | 2 / 183 / 196 |
| `POST /api/auth/login` | 225 / 234 / 240 | 226 / 237 / 242 |
| Total | 9 331 peticiones, 0 fallos | 9 272 peticiones, 0 fallos |

- **Toma automática sin colisiones.** Entre las pruebas de carga y las demás
  pruebas hubo 7 951 tomas en el día. En el historial no hay ninguna toma sobre
  una solicitud que ya estuviera en gestión, ni un asesor con dos solicitudes
  a la vez. La toma usa `FOR UPDATE SKIP LOCKED` dentro de una transacción
  corta y ya tenía una prueba con 20 asesores simultáneos.
- **El resumen por agente y los informes de "hoy" dependen de la actividad del
  día**, y la corrida de "después" encontró el doble de actividad en la base
  (la que dejó la de "antes"). Medidos uno tras otro sobre los mismos datos,
  el resumen por agente tarda lo mismo en las dos versiones (21,9 y 21,1 ms).
- El p95 y el p99 de Informes son la primera consulta de cada supervisor, que
  sí espera el cálculo. Las siguientes salen de memoria en 2 ms.

## Qué se cambió

### Base de datos

- **Consulta base de solicitudes sin los 10 cruces.** Las etiquetas de catálogo
  y el nombre de quien registró se traen con subconsultas escalares. Planearla
  pasa de hasta 20 ms a 0,3 ms. Es la consulta de la cola, de "mis gestiones",
  de la búsqueda y del detalle.
- **Índices.** Se revisó cada filtro, orden y cruce con el volumen simulado:
  la cola, las búsquedas por documento, teléfono y nombre, y los alcances por
  entidad y regional usan su índice. Se retira `solicitudes_nombre_idx`, que
  ocupaba 13 MB y no lo usaba ninguna consulta: la búsqueda por nombre usa el
  índice de trigramas, que se conserva.
- **Sin `SELECT *` y con paginación:** ya se cumplía. Todas las listas tienen
  tope (la cola 50, la búsqueda 50, usuarios por páginas, resumen 500).
- **Pool pequeño:** se mantienen los topes del despliegue (3, 2, 6 y 4
  conexiones). Con 200 usuarios no hubo esperas ni errores por conexiones.
- **Bloqueos y transacciones largas:** no se encontró ninguna. Las migraciones
  toman un candado con espera máxima de 5 segundos.

### Backend

- **Informes desde memoria.** Cada alcance, entidad y rango tiene su copia ya
  serializada, que un proceso en segundo plano recalcula cada minuto mientras
  alguien la consulte y descarta a los 10 minutos sin uso. Nunca se calcula
  dos veces a la vez ni cruza de un alcance a otro.
- **Una consulta para todos.** Cuando 100 asesores piden la cola en el mismo
  instante, la base la resuelve una vez.
- **ETag y 304** en catálogos, reglas del formulario, cola, "mis gestiones",
  resumen por agente e informes. Los datos de clientes siguen con `no-store`:
  el navegador no los guarda.
- **Tiempo máximo por petición** de 25 segundos.
- **Fugas de memoria:** no había. Las cachés nuevas tienen tope de tamaño y el
  limitador de intentos barre lo vencido como máximo una vez por segundo.
- **Trabajos pesados y descargas:** la plataforma no tiene exportación a Excel
  ni ninguna descarga masiva, así que no hubo nada que sacar de los hilos de
  atención ni que limitar. No se agregó.

### Interfaz

- **Solo los 21 componentes de Semantic UI que se usan**, empaquetados y
  comprimidos, sin CDN. La letra Lato se sirve desde la plataforma y se quitan
  los formatos de fuente antiguos.
- **Informes, Usuarios y Catálogos se descargan aparte.** El ingreso y los
  asesores no bajan ese código; a los supervisores se les adelanta en segundo
  plano al entrar.
- **Refresco de la cola sin acumular peticiones:** si la red está lenta no se
  lanza otra hasta que vuelva la anterior, y una respuesta atrasada no pisa
  datos más nuevos.
- **Sin pintar de más:** una respuesta "sin cambios" no vuelve a pintar la
  pantalla. Las tablas de Informes y el resumen por agente muestran 100 filas y
  un botón para ver más; Informes pasó de 6 850 a 1 860 elementos.
- **Respuestas que no se leían** (un 401 antes de renovar la sesión) ahora se
  sueltan en vez de quedar retenidas hasta el recolector.

### Limpieza

- Endpoint `POST /api/form/validate`: nadie lo llamaba. El formulario se valida
  al guardar, con las mismas reglas.
- Código inalcanzable en los servicios y 27 líneas de estilos de una pantalla
  que ya no existe, más un bloque de 267 líneas de estilos que estaba repetido.
- El índice sin uso y la dependencia de Google Fonts, ya mencionados.
- No se encontraron pantallas, scripts ni procesos en segundo plano sobrantes:
  los cuatro procesos periódicos (cierre de sesiones vencidas, liberación de
  gestiones abandonadas, cifrado de datos pendientes y refresco de informes)
  hacen falta.

## Seguridad

Se probó como atacante, por la API y por el navegador, sin tocar el flujo de
ingreso.

### Hallazgos corregidos

| # | Hallazgo | Riesgo | Corrección |
| --- | --- | --- | --- |
| 1 | El token de acceso seguía sirviendo hasta 10 minutos después de cerrar sesión, desactivar al usuario o restablecer su contraseña o su verificación en dos pasos. | Medio | Cada servicio comprueba que la sesión siga viva. Deja de servir de inmediato en el ingreso y en máximo 10 segundos en los demás. |
| 2 | El bloqueo por intentos fallidos solo ocurría con cédulas que existen, así que permitía averiguar quién tiene cuenta. | Medio | Una cédula que no existe responde y se bloquea igual que una real. |
| 3 | Un carácter nulo en una observación o en una búsqueda causaba un error 500. | Bajo | Los textos se limpian de caracteres de control y de bytes inválidos. |
| 4 | Las cabeceras de seguridad salían duplicadas al pasar por el gateway (`DENY, DENY`) y la API no enviaba política de contenido. | Bajo | Una sola copia, y se agregan política de contenido y `Cross-Origin-Resource-Policy` a la API. |
| 5 | Los registros de los servicios escribían la cédula del empleado. | Bajo | Ahora llevan el id interno. |
| 6 | Una petición no tenía tiempo máximo. | Bajo | 25 segundos. |
| 7 | Bajo ataque, el limitador de intentos podía recorrer toda su tabla en cada llamada. | Bajo | Barre como máximo una vez por segundo. |
| 8 | El sitio estático de DigitalOcean no puede enviar `X-Frame-Options`, así que la interfaz podía mostrarse dentro de un marco ajeno. | Bajo | La interfaz detecta el marco y se niega a pintar. |
| 9 | La interfaz pedía la letra a Google en cada visita. | Bajo | Se sirve desde la plataforma y la política de contenido ya no permite ese origen. |
| 10 | Con Docker Compose, nginx repetía tres cabeceras de seguridad de la API y anunciaba su versión (`Server: nginx/1.27.5`). | Bajo | Una sola copia de cada cabecera y sin versión. En DigitalOcean la interfaz no pasa por nginx. |

### Comprobado y sin cambios necesarios

Todo esto queda cubierto por pruebas automáticas que llaman a la API con cada rol.

- **Asesor Tienda y Supervisor Tienda nunca gestionan ni cambian estados:**
  tomar, retomar, guardar avance, cerrar, devolver y reabrir responden 403.
- **Cada supervisor solo crea su rol** y dentro de su entidad o su regional.
  Pedir otro rol u otro alcance responde 403, aunque el resto sea válido.
  *Después de esta auditoría el control de accesos se centralizó: hoy solo el
  Administrador, el Líder y el Back de Accesos administran usuarios, y las
  pruebas comprueban que un supervisor recibe 403 en todo el módulo.*
- **Catálogos:** solo el Líder y el Administrador. **Matriz de permisos:** solo
  el Administrador.
- **Nadie ve datos de otra entidad ni de otra regional:** cola, tomas, búsqueda,
  detalle, informes y usuarios. Una solicitud ajena responde igual que una que
  no existe.
- **Escalamiento de privilegios:** no se puede cambiar el propio rol, ni enviar
  campos de más (se rechazan), ni usar el reto del segundo paso como token.
- **Tokens:** se rechazan los alterados, los firmados con otra llave y los de
  algoritmo `none`. La cookie de sesión es `HttpOnly`, `SameSite=Strict` y solo
  viaja a `/api/auth`.
- **Inyección SQL:** todas las consultas usan parámetros; los intentos en el
  ingreso, la búsqueda y los filtros no alteran nada.
- **Texto malicioso (XSS):** se guarda y se muestra como texto. La interfaz no
  inserta HTML en ningún punto.
- **Datos personales:** cédula y teléfonos salen ocultos para todos salvo quien
  tiene la solicitud tomada; los errores no repiten datos; no hay CORS.
- **Fuerza bruta:** bloqueo de cuenta, límite por dirección y bloqueo de la
  dirección que acumula fallos, también en el código de dos pasos, que además
  sirve una sola vez.

### Riesgos aceptados

- Quien conozca la cédula de un empleado puede bloquearle la cuenta 15 minutos
  fallando 5 veces. Es inherente al bloqueo y lo acotan el límite por dirección
  y la verificación anti-bot.
- El token lleva la cédula y el nombre del usuario. Solo vive en la memoria del
  navegador de esa persona.

## Pruebas automáticas

| Pruebas | Cantidad | Resultado |
| --- | --- | --- |
| Go, unitarias y de integración (`services/`) | 14 paquetes | Pasan todas, también con el detector de carreras en las cachés nuevas |
| API (`tests/api`) | 51 | Pasan todas |
| Navegador (`tests/navegador`) | 23 | Pasan todas |
| Carga, 200 usuarios con el volumen simulado | 2 corridas | 0 fallos en 18 547 peticiones |
| Esquema aplicado dos veces | | Sin errores |

GitHub Actions corre las de Go en cada pull request y, desde ahora, las de API
y las de navegador contra la plataforma levantada con Docker Compose, sobre una
base recién creada: las pruebas registran los datos que necesitan.

## Instalación en DigitalOcean

Se instala encima, sin pasos manuales y sin perder datos.

1. Al fusionar el pull request a `main`, App Platform despliega solo.
2. Al arrancar, los servicios aplican una única migración: retirar el índice
   sin uso. Es idempotente (`DROP INDEX IF EXISTS`), espera como máximo 5
   segundos por la tabla y reintenta. No toca ninguna fila.
3. No hay variables nuevas obligatorias. `SESSION_CHECK_SECONDS` (10) y
   `REQUEST_TIMEOUT_SECONDS` (25) son opcionales.
4. Quien tenga la plataforma abierta recibe la interfaz nueva al recargar. Las
   sesiones abiertas siguen valiendo.

Para devolverse basta revertir el pull request. El índice retirado no hace
falta en la versión anterior.

## Límites y pendientes

- **"Cero latencia" no existe:** lo que hay son los tiempos de las tablas.
- **Celular con datos lentos:** Gestión, Búsqueda e Informes quedan entre 365
  y 400 ms en el teléfono emulado, por encima de la meta de 300 ms. De ese
  tiempo, 150 a 180 ms son la latencia de la red simulada. Informes bajó a la
  mitad; las demás quedaron igual.
- **Usuarios y Catálogos abiertas por su dirección en ese mismo teléfono**
  tardan hasta 0,1 s más que antes, porque su código ahora se descarga aparte.
  Es el costo de que el ingreso y los asesores no lo bajen.
- **Primera consulta de un informe** que nadie ha pedido en 10 minutos: espera
  el cálculo. Con el tablero visual son entre 0,35 y 0,5 s para 30 días con el
  volumen simulado y hasta 0,6 s en plena prueba de carga (ver la
  [revisión del 17 de diciembre](#revisión-del-17-de-diciembre)). Si el volumen
  real llega a esa escala, el paso siguiente es una tabla de resumen diario.
- **Resumen por agente:** crece con la actividad del día, no con el histórico.
  Con cuatro veces la actividad de un día normal tardó 30 ms.
- **No se midió en DigitalOcean.** Conviene correr la prueba de carga del
  despliegue (Actions > Prueba de carga) antes de abrir la operación con esta
  versión.
- **Sitio estático:** DigitalOcean no deja configurar sus cabeceras, así que el
  tiempo que el navegador guarda los archivos lo decide la plataforma.

## Revisión del 17 de diciembre

Después de la auditoría entraron el tablero visual de Informes, el motivo de
escalamiento, las entidades de Call Center, la mesa de ayuda y la recuperación
de contraseña. Se repitieron las mismas mediciones, con el mismo volumen
(200 000 solicitudes y un millón de registros de historial), para ver qué se
había vuelto lento.

**Lo que se encontró y se corrigió**

| Qué | Antes | Después |
| --- | --- | --- |
| Calcular Informes a 30 días, Líder (sin caché, mediana) | 1 705 ms | 385 ms |
| Calcular Informes a 30 días, Supervisor Call | 2 295 ms | 514 ms |
| Calcular Informes a 30 días, Supervisor Tienda | 1 606 ms | 499 ms |
| Calcular Informes a 7 días, Líder | 271 ms | 100 ms |
| Informes más lento durante la prueba de carga | 1 613 ms | 591 ms |
| Prueba de carga de 200 usuarios | Falló: 4 060 respuestas 403 | Pasó: 0 fallos en 9 296 peticiones |
| Formulario en celular, clic en el menú | 240 ms | 66 ms |
| Informes en celular, clic en el menú | 572 ms | 464 ms |

- **Informes.** El nivel de servicio y la espera hasta la toma, que llegaron
  con el tablero visual, buscaban la primera toma de cada solicitud en el
  historial, solicitud por solicitud: más de 130 000 búsquedas por informe de
  30 días, dos veces (el periodo y el anterior). Ahora la primera toma queda
  guardada en la solicitud (`primera_toma_at`); la mantiene un disparador de la
  base, así que vale lo mismo que el historial sin que los servicios cambien
  cómo toman. Se comprobó que da los mismos números: el periodo coincide en 15
  combinaciones de rol, rango y filtros; con fechas fijas, la fórmula nueva y
  la anterior coinciden en todas las operaciones y regionales; y la columna
  coincide con el historial en las 202 440 solicitudes después de la prueba de
  carga (2 029 tomas). La toma automática tarda lo mismo: 5 ms.
- **Prueba de carga.** Desde las entidades de Call Center, un asesor sin
  entidad no alcanza ninguna solicitud. Los usuarios de carga se seguían
  creando sin entidad, así que todas sus tomas respondían 403 y la prueba ya no
  medía la gestión. `services/loadtest/usuarios.sql` ahora los reparte entre
  las entidades activas.
- **Catálogos.** Cada pantalla esperaba la respuesta de los catálogos antes de
  pintar sus listas, aunque ya los tuviera de la pantalla anterior, e Informes
  la esperaba para pedir el tablero. Ahora arranca con los que ya tiene y los
  confirma con el servidor. En escritorio no se nota (son 2 ms); en celular con
  datos lentos es una ida y vuelta menos.

**Lo que se revisó y no necesitó cambios**

- Fuera de Informes y del ingreso (59 ms, que es la comprobación de la
  contraseña), los endpoints medidos siguen entre 1 y 11 ms sin caché: cola
  6 ms, toma automática 5 ms, registro 3,5 ms, búsqueda por nombre muy común
  5 ms.
- En escritorio todas las pantallas quedan completas entre 46 y 77 ms después
  del clic. La carga inicial pesa 284 KB, 7 KB más que en la auditoría por las
  pantallas nuevas y el ingreso nuevo (JavaScript 114 KB, CSS 64 KB).
- Escribir la observación en Gestión con 50 solicitudes en la cola cuesta 2 ms
  por tecla (8 ms con el procesador cuatro veces más lento).
- Fuera del ingreso, el tema tiene tres transiciones de un cuarto de segundo o
  menos y tres animaciones cortas de confirmación. No pesan y se dejaron.
- Seguridad: las 77 pruebas de API (permisos por rol, alcance por entidad y
  regional, inyección, datos personales) y las 36 de navegador pasan.

**Lo que queda**

- Calcular Informes a 30 días sigue por encima de 300 ms sin caché. Lo que
  queda es el cálculo en sí (ranking por agente, radicación por hora, tiendas)
  sobre 34 000 solicitudes. Quien consulta recibe la copia en memoria, en unos
  pocos milisegundos.
- En el celular emulado, Gestión, Búsqueda e Informes siguen entre 300 y 465
  ms: 150 ms son la latencia de la red simulada.

## Cómo repetir las mediciones

```bash
# 1. Plataforma local y volumen simulado (nunca en la operación real)
docker compose up -d --build
psql "$DATABASE_URL" -f services/loadtest/usuarios.sql
cd services && go run ./loadtest/volumen -sin-operacion

# 2. Endpoints, pantallas y memoria de la pestaña
cd ../tests && npm ci && npx playwright install chromium
npm run medir:endpoints -- --veces 20
npm run medir:pantallas -- --veces 5
npm run medir:pantallas -- --veces 5 --celular
npm run medir:memoria

# 3. Carga y pruebas
cd ../services && go run ./loadtest -url http://localhost:8080 -duration 2m
cd ../tests && npm run api && npm run navegador

# 4. Borrar lo que dejaron las pruebas
psql "$DATABASE_URL" -f services/loadtest/limpiar.sql
```
