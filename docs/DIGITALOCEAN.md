# Guía: infraestructura de pago en DigitalOcean

Esta guía deja toda la plataforma en DigitalOcean: los servicios en App Platform
con varias copias de cada uno y la base de datos en PostgreSQL gestionado. Ya no
se usa Supabase. Está escrita para seguirla paso a paso desde el panel de
DigitalOcean, sin usar la terminal.

- [Qué queda montado y cuánto cuesta](#qué-queda-montado-y-cuánto-cuesta)
- [Antes de empezar](#antes-de-empezar)
- [Paso 1. Crear la base de datos](#paso-1-crear-la-base-de-datos)
- [Paso 2. Crear el pool de conexiones](#paso-2-crear-el-pool-de-conexiones)
- [Paso 3. Conectar DBeaver](#paso-3-conectar-dbeaver)
- [Paso 4. Crear las tablas y los catálogos](#paso-4-crear-las-tablas-y-los-catálogos)
- [Paso 5. Fusionar el código](#paso-5-fusionar-el-código)
- [Paso 6. Actualizar la configuración de la app](#paso-6-actualizar-la-configuración-de-la-app)
- [Paso 7. Primer ingreso y datos de prueba](#paso-7-primer-ingreso-y-datos-de-prueba)
- [Paso 8. Prueba de carga antes de abrir la operación](#paso-8-prueba-de-carga-antes-de-abrir-la-operación)
- [Paso 9. Avisos](#paso-9-avisos)
- [Paso 10. Respaldo semanal fuera de DigitalOcean](#paso-10-respaldo-semanal-fuera-de-digitalocean)
- [Paso 11. Apagar Supabase](#paso-11-apagar-supabase)
- [Datos de la empresa en las páginas legales](#datos-de-la-empresa-en-las-páginas-legales)
- [Cómo crecer cuando haga falta](#cómo-crecer-cuando-haga-falta)
- [Qué pasa si algo falla](#qué-pasa-si-algo-falla)
- [Si algo no sale como dice la guía](#si-algo-no-sale-como-dice-la-guía)

## Qué queda montado y cuánto cuesta

| Pieza | Copias | Tamaño de cada copia | Costo al mes |
| --- | --- | --- | --- |
| Ingreso y usuarios (`gateway-auth-service`) | 2 | 1 procesador compartido, 1 GB | 24 USD |
| Formulario y catálogos (`catalog-form-service`) | 2 | 1 procesador compartido, 1 GB | 24 USD |
| Cola y gestión (`leads-queue-service`) | 2 | 1 procesador compartido, 1 GB | 24 USD |
| Búsqueda e informes (`search-reporting-service`) | 2 | 1 procesador compartido, 1 GB | 24 USD |
| Interfaz (`frontend-ui`) | Sitio estático | | Sin costo |
| Base de datos PostgreSQL | 1 nodo | 2 procesadores, 4 GB | 61 USD |
| **Total aproximado** | | | **157 USD** |

Precios de diciembre de 2026, sin impuestos. DigitalOcean cobra por hora de uso.

Por qué así:

- **Dos copias de cada servicio.** Si una copia falla o se reinicia en una
  actualización, la otra sigue atendiendo y la página no se cae. Con el tamaño
  más barato (5 USD) DigitalOcean solo permite una copia, por eso se usa el de
  12 USD.
- **Tamaño pequeño.** En la prueba de carga con 200 usuarios y 10 registros por
  segundo cada servicio usó muy poco procesador (ver
  [resultados](../services/loadtest/README.md#resultados-de-referencia)). No
  hacen falta máquinas medianas.
- **Base de un solo nodo.** DigitalOcean guarda un respaldo diario y permite
  volver a cualquier momento de los últimos 7 días. No tiene nodo en espera: si
  el nodo falla, DigitalOcean lo reemplaza solo, pero la plataforma queda sin
  base mientras tanto. El nodo en espera hoy exige la edición Advanced, desde
  260 USD al mes.

## Antes de empezar

Ten a mano:

1. **La llave de cifrado** (`DATA_ENCRYPTION_KEY`) que ya usa la plataforma.
   Guarda una copia en un lugar seguro, fuera de DigitalOcean: sin ella no se
   pueden leer la cédula ni los teléfonos guardados, tampoco los de un respaldo.
2. **La cédula del Administrador** y una contraseña temporal para su primer
   ingreso (8 caracteres o más, con letras y números). La base nueva empieza
   vacía, así que el Administrador se crea de nuevo.
3. **DBeaver** instalado en tu computador (la versión Community es gratis).

La base nueva empieza vacía. Nada de lo que hay en Supabase se copia.

## Paso 1. Crear la base de datos

1. En el panel de DigitalOcean pulsa **Create** y elige **Database**.
2. **Región:** New York, centro de datos **NYC1**. Debe ser el mismo de la app
   para que la conexión sea rápida y privada.
3. **Motor:** PostgreSQL, versión **16**. El panel sugiere una más nueva; elige
   la 16, que es con la que está probada la plataforma.
4. **Plan:** edición Standard, el de **4 GB de memoria y 2 procesadores**
   (cerca de 61 USD al mes). Deja el disco en el tamaño que viene incluido.
5. **Nombre:** escribe exactamente `tipificador-db`.
6. Pulsa **Create Database Cluster** y espera unos 5 minutos a que termine.

## Paso 2. Crear el pool de conexiones

El pool reparte pocas conexiones de la base entre todas las copias de los
servicios. Sin él, las conexiones se agotarían al agregar copias.

1. Entra a **Databases** > `tipificador-db` > pestaña **Connection Pools**.
2. Pulsa **Create a Connection Pool** y llena:
   - **Pool name:** `poolapp` (exactamente así; no se puede cambiar después).
   - **Database:** `defaultdb`.
   - **User privileges override:** déjalo como viene.
   - **Pool mode:** `Transaction`.
   - **Pool size:** `50`.
3. Pulsa **Create Pool**.

## Paso 3. Conectar DBeaver

1. En `tipificador-db`, pestaña **Settings** (o **Network Access**), busca
   **Trusted sources** y agrega la dirección IP de tu computador. El panel te
   la sugiere. Así solo tu computador y la app pueden llegar a la base.
2. En la pestaña **Overview**, sección **Connection details**, elige **Public
   network** y anota: host, puerto (`25060`), usuario (`doadmin`), contraseña y
   base (`defaultdb`).
3. En DBeaver: **Database > New Database Connection > PostgreSQL**. Escribe
   esos datos. En la pestaña **SSL** marca **Use SSL** y en **SSL mode** elige
   `require`.
4. Pulsa **Test Connection**. La primera vez DBeaver descarga el controlador.
   Luego **Finish**.

Conéctate siempre con el puerto `25060` (la base directa). El pool usa otro
puerto y no sirve para ejecutar estos archivos ni para sacar respaldos.

Si cambias de red (casa, oficina), tu dirección IP cambia: vuelve a agregarla en
**Trusted sources**.

## Paso 4. Crear las tablas y los catálogos

Para cada archivo: ábrelo en GitHub, pulsa el botón **Copy raw file**, y en
DBeaver abre un editor nuevo (**SQL Editor > New SQL script**), pega el texto y
pulsa **Alt + X** (ejecutar el archivo completo). Con Ctrl + Enter solo se
ejecuta una instrucción, no el archivo.

Ejecuta, en este orden:

1. [`database/schema.sql`](../database/schema.sql): tablas, reglas e índices.
2. [`database/seed_catalogs.sql`](../database/seed_catalogs.sql): catálogos
   iniciales.

**No ejecutes `seed_dev_users.sql`:** son usuarios de desarrollo con una
contraseña conocida.

Para comprobar, ejecuta esta consulta. Debe mostrar 7 tipos de catálogo:

```sql
SELECT catalog_type, count(*) AS valores
  FROM catalog_items GROUP BY catalog_type ORDER BY catalog_type;
```

## Paso 5. Fusionar el código

Fusiona en `main` el pull request que trae esta guía y espera a que DigitalOcean
termine de desplegarlo (pestaña **Activity** de la app). La versión nueva
funciona con la configuración anterior, así que nada cambia todavía para los
usuarios.

Hazlo **antes** del paso 6. La configuración nueva usa una comprobación
(`/livez`) que solo existe en la versión nueva del código.

## Paso 6. Actualizar la configuración de la app

Aquí la app pasa a usar la base nueva, con dos copias de cada servicio.

1. En **Apps** > tu app > **Settings** > **App Spec**, pulsa **Download** para
   guardar una copia de la configuración actual. Sirve para volver atrás.
2. Pulsa **Edit** y reemplaza todo el contenido por el de
   [`.do/app.yaml`](../.do/app.yaml), con estos cambios antes de guardar:

   | Qué | Cómo |
   | --- | --- |
   | Dominio propio | Copia de la configuración anterior el bloque que empieza en `domains:` y pégalo en el mismo lugar. Si falta, DigitalOcean quita el dominio de la app. |
   | `JWT_SECRET` y `DATA_ENCRYPTION_KEY` | En la configuración anterior cada una tiene una línea `value: EV[...]`. Copia esa línea completa en el lugar de `value: "REEMPLAZAR_EN_DIGITALOCEAN"`. Así siguen siendo las mismas sin escribirlas a mano. |
   | `BOOTSTRAP_ADMIN_USERNAME` | La cédula del Administrador, solo números. |
   | `BOOTSTRAP_ADMIN_PASSWORD` | La contraseña temporal del Administrador. |
   | Verificación anti-bot | Si la tenías activa, copia también `TURNSTILE_SITE_KEY` y `TURNSTILE_SECRET_KEY` dentro de `gateway-auth-service`. |

3. Pulsa **Save**. DigitalOcean construye y despliega; tarda entre 5 y 10
   minutos. Si el despliegue falla, la versión anterior sigue funcionando.

La cadena de conexión a la base no se escribe en ninguna parte: la línea
`${db.poolapp.DATABASE_URL}` le dice a DigitalOcean que la ponga él. Al conectar
la base de esta forma, DigitalOcean también agrega la app a las **Trusted
sources** de la base.

Nunca escribas las llaves ni las contraseñas en el archivo del repositorio.

## Paso 7. Primer ingreso y datos de prueba

1. Abre la plataforma y entra con la cédula del Administrador y la contraseña
   temporal. La plataforma te pide cambiar la contraseña en ese primer
   ingreso.
2. En la app, pestaña **Overview**, cada servicio debe mostrar 2 copias
   funcionando.
3. Crea al Líder. El Líder crea a los supervisores y cada supervisor
   a sus asesores.

Para cargar los datos de prueba, ejecuta en DBeaver (con Alt + X) los mismos
archivos que se usaban en Supabase, en este orden: primero
`2_datos_de_prueba.sql` y después, si hace falta, `3_usuarios_de_prueba.sql`.
El archivo `1_vaciar_base.sql` sirve igual para dejar la base como recién
instalada antes de abrir la operación.

Esos archivos dejan a los usuarios de prueba de Call Center sin entidad. Con la
entidad Mixto desactivada, un usuario de Call Center sin entidad no ve
solicitudes: entra como Administrador a **Usuarios**, filtra por "Sin entidad" y
asígnale Tigo o Coltel a cada uno. El archivo
[`database/usuarios_en_mixto.sql`](../database/usuarios_en_mixto.sql) los lista.

Cada usuario de Call Center lleva además su **entidad de Call Center** (ABAI,
Emtelco o Tigo). Los que ya existían al actualizar quedan en ABAI; los que
cargues después con esos archivos quedan sin entidad y no ven solicitudes hasta
que se la pongas en **Usuarios > Editar**. Las entidades las administra el
Administrador en **Catálogos > Entidades de Call Center**.

## Paso 8. Prueba de carga antes de abrir la operación

Simula 200 usuarios conectados y 10 registros por segundo contra el despliegue
real, para confirmar que aguanta. Se lanza desde GitHub, sin instalar nada.

**Hazla solo antes de abrir la operación.** Registra solicitudes de mentira.

1. **Crear los usuarios de la prueba.** En DBeaver ejecuta
   [`services/loadtest/usuarios.sql`](../services/loadtest/usuarios.sql). Al
   final sale una tabla: copia el valor de la columna
   `contrasena_de_la_prueba`.
2. **Lanzar la prueba.** En GitHub, pestaña **Actions** > **Prueba de carga** >
   **Run workflow**. Escribe la dirección de la plataforma (con `https://`),
   pega la contraseña, marca la casilla de confirmación y pulsa **Run
   workflow**. Tarda unos 7 minutos, o 25 con la opción de 1480 usuarios.
3. **Mirar DigitalOcean mientras corre.** En la app y en la base, pestaña
   **Insights**. El procesador de cada servicio y el de la base deberían
   quedarse por debajo del 60 %.
4. **Leer el resultado.** Abre la corrida en GitHub. En el resumen debe decir
   `RESULTADO: PASÓ`, y la columna `p95 ms` debe estar por debajo de 1000 en
   todas las filas.
5. **Borrar lo que dejó la prueba.** En DBeaver ejecuta
   [`services/loadtest/limpiar.sql`](../services/loadtest/limpiar.sql). No te
   saltes este paso: borra los 1.600 usuarios de la prueba y sus solicitudes.

Si el resultado dice `FALLÓ`, o el procesador pasa del 80 %, revisa
[Cómo crecer cuando haga falta](#cómo-crecer-cuando-haga-falta) y repite la
prueba. La prueba no puede pasar la verificación anti-bot: si la tienes activa,
haz la prueba antes de activarla.

## Paso 9. Avisos

La configuración ya trae avisos por correo, que llegan al dueño de la cuenta:

- Un despliegue falló o el dominio tiene un problema.
- Un servicio pasa del 75 % de procesador o (el de ingreso) del 80 % de memoria
  durante 5 minutos.
- Un servicio se reinicia más de 3 veces en 5 minutos.

La base trae los suyos: DigitalOcean avisa por correo cuando el procesador, la
memoria o el disco pasan del 90 %. Para que avise antes, entra a **Databases** >
`tipificador-db` > **Insights** > **Manage Alert Policies** > **Create alert
policy** y crea uno de **Disk Utilization** por encima de 80 % y otro de **CPU**
por encima de 80 % durante 5 minutos.

## Paso 10. Respaldo semanal fuera de DigitalOcean

DigitalOcean ya saca un respaldo diario y permite volver a cualquier momento de
los últimos 7 días (en la base, **Settings** o **Backups** > **Restore from
backup**). Esos respaldos viven dentro de la misma cuenta. La copia semanal
protege de perder la cuenta o de borrar la base por error.

Preparación, una sola vez: instala las herramientas de PostgreSQL 16 o más
nuevas en tu computador. En Windows, descarga el instalador de PostgreSQL y
deja marcado solo **Command Line Tools**.

Cada semana:

1. En DBeaver, clic derecho sobre la base `defaultdb` > **Tools** > **Backup**.
2. Marca el esquema `public` y pulsa **Next**.
3. En **Format** elige `Custom`. Elige la carpeta de destino y pulsa **Start**.
   La primera vez DBeaver pregunta por el **Local client**: indícale la carpeta
   `bin` de la instalación de PostgreSQL.
4. Sube el archivo a un lugar fuera de DigitalOcean (OneDrive, Google Drive o un
   disco externo). Conserva los de las últimas 8 semanas.

Ten en cuenta:

- El archivo trae nombres de clientes en claro, y la cédula y los teléfonos
  cifrados. Trátalo como información confidencial.
- Para leer un respaldo hace falta la llave `DATA_ENCRYPTION_KEY`. Guárdala en
  un lugar distinto al de los respaldos.
- Cada dos o tres meses comprueba que el respaldo sirve: en DBeaver, **Tools** >
  **Restore** sobre una base de prueba.

## Paso 11. Apagar Supabase

Cuando la plataforma lleve unos días funcionando bien con la base nueva, pausa
o borra el proyecto de Supabase para que no quede una copia olvidada de los
datos de prueba.

## Datos de la empresa en las páginas legales

La política de datos personales (`/legal/privacidad`) debe decir quién responde
por los datos. Esos datos los pones tú, una sola vez:

1. En la app, abre el componente `frontend-ui` y entra a **Settings** >
   **Environment Variables** > **Edit**.
2. Agrega estas variables con los datos reales de la empresa:
   `VITE_LEGAL_RAZON_SOCIAL`, `VITE_LEGAL_NIT`, `VITE_LEGAL_DOMICILIO` (ciudad),
   `VITE_LEGAL_DIRECCION`, `VITE_LEGAL_CORREO`, `VITE_LEGAL_TELEFONO`,
   `VITE_LEGAL_AREA` (quién atiende las solicitudes) y `VITE_LEGAL_VIGENCIA`
   (desde cuándo rige). Si la empresa ya tiene una política publicada, agrega
   también su dirección en `VITE_LEGAL_POLITICA_URL`.
3. Guarda. El sitio se vuelve a compilar solo y en unos minutos la página muestra
   los datos. Compruébalo en `https://tu-dominio/legal/privacidad`: ya no debe
   salir el aviso de datos pendientes.

Antes de darla por definitiva, pide a un abogado que revise el texto. Lo que
falta resolver está en el
[informe](INFORME_SEGURIDAD_RENDIMIENTO.md#pendientes-legales).

## Cómo crecer cuando haga falta

Señales de que hace falta: llegan avisos de procesador, la prueba de carga
muestra `p95 ms` por encima de 1000, o la base pasa del 70 % de procesador por
ratos largos.

| Qué | Dónde | Costo |
| --- | --- | --- |
| Más copias de un servicio | **Apps** > el servicio > **Settings** > **Resource Size**, sube el número de contenedores. O cambia `instance_count` en el App Spec. | 12 USD por copia |
| Copias más grandes | Mismo lugar, cambia el tamaño. | 25 USD la de 2 GB |
| Copias que se agregan solas en horas pico | Quita los `#` del bloque `autoscaling` en el App Spec. Exige procesador dedicado. | Desde 29 USD por copia |
| Más disco para la base | **Databases** > `tipificador-db` > **Settings** > **Resize**. | Cerca de 0,22 USD por GB |
| Base más grande | La edición Standard llega hasta 4 GB. El paso siguiente es la edición Advanced, de 8 GB. | Desde 130 USD |
| Nodo en espera para la base | También exige la edición Advanced: el nodo en espera cuesta lo mismo que el principal. | Desde 260 USD |

El servicio que primero conviene reforzar es el de cola y gestión
(`leads-queue-service`), y después el de ingreso (`gateway-auth-service`), por
el que pasan todas las peticiones.

Cada copia abre como máximo `DB_MAX_CONNS` conexiones hacia el pool. El pool
tiene 50 conexiones de las 97 que da la base de 4 GB; si agregas muchas copias,
sube el tamaño del pool en **Connection Pools**.

## Qué pasa si algo falla

| Situación | Qué ocurre |
| --- | --- |
| Una copia de un servicio se cae | La otra copia sigue atendiendo. DigitalOcean reinicia la que falló. |
| Se despliega una versión nueva | DigitalOcean enciende las copias nuevas, comprueba que responden y solo entonces apaga las anteriores. No hay corte. |
| La base se reinicia (por ejemplo, en una actualización) | Unos 15 segundos de errores y la plataforma se recupera sola, sin reiniciar servicios. Medido en la prueba local. |
| El nodo de la base falla | La plataforma queda sin base hasta que DigitalOcean lo reemplaza y recupera los datos de sus respaldos. No hay un tiempo garantizado: depende del tamaño de la base. Es el riesgo que cubre el nodo en espera. |
| Un despliegue sale mal | DigitalOcean deja funcionando la versión anterior y avisa por correo. |

**Hora de mantenimiento.** DigitalOcean revisa y aplica las actualizaciones de
la base en una hora fija de la semana. En **Databases** > `tipificador-db` >
**Settings**, elige un día y una hora sin operación, por ejemplo el domingo de
madrugada.

**Pasar a la edición Advanced** (base más grande o nodo en espera) no se probó
aquí. Antes de hacerlo, revisa en el panel si ofrece el cambio sobre la misma
base o si hay que crear una nueva y copiar los datos.

## Si algo no sale como dice la guía

| Mensaje o síntoma | Causa y arreglo |
| --- | --- |
| El despliegue falla y en **Runtime Logs** dice `DATABASE_URL quedó sin reemplazar` | El nombre de la base o el del pool no coincide. Deben ser `tipificador-db` y `poolapp`, o cambia esos nombres en el App Spec. |
| `JWT_SECRET debe tener al menos 32 caracteres` o `DATA_ENCRYPTION_KEY inválida` | Quedó el texto `REEMPLAZAR_EN_DIGITALOCEAN`. Pon los valores reales (paso 6). |
| `BOOTSTRAP_ADMIN_USERNAME inválido` | Debe ser una cédula, solo números. |
| DBeaver no conecta | Tu dirección IP no está en **Trusted sources**, o falta marcar SSL con modo `require`. |
| DBeaver ejecuta solo una parte del archivo | Usaste Ctrl + Enter. Usa Alt + X. Si sigue igual, selecciona todo el texto (Ctrl + A) y entonces sí pulsa Ctrl + Enter. |
| `function gen_salt does not exist` al cargar usuarios de prueba | Ejecuta antes `CREATE EXTENSION IF NOT EXISTS pgcrypto;` |
| La prueba de carga dice que el primer usuario no pudo ingresar | Falta ejecutar `usuarios.sql`, la contraseña no es la de la última vez que lo ejecutaste, o la dirección está mal. |
| No aparece **Prueba de carga** en Actions | Todavía no se ha fusionado el pull request (paso 5). |

Esta configuración se preparó con la documentación vigente de DigitalOcean y se
probó en una réplica local, pero no se ha validado todavía contra una cuenta
real. Al guardar el App Spec el panel lo revisa: si rechaza algún campo, el
mensaje dice cuál.
