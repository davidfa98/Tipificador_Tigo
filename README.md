# Plataforma Operativa de Gestión de Cancelaciones

Herramienta interna para registrar solicitudes de cancelación en tienda y gestionarlas desde el Call Center en orden de llegada. Está construida con microservicios en Go, una interfaz en React con Semantic UI y PostgreSQL (Supabase).

No es un sitio comercial: no tiene landing, banners ni comparadores. Es una herramienta de trabajo rápida para asesores y supervisores.

## Contenido

- [Celular y escritorio](#celular-y-escritorio)
- [Arquitectura](#arquitectura)
- [Roles y permisos](#roles-y-permisos)
- [Reglas de negocio](#reglas-de-negocio)
- [Ejecutar en local](#ejecutar-en-local)
- [Pruebas](#pruebas)
- [Despliegue en Supabase y DigitalOcean](#despliegue-en-supabase-y-digitalocean)
- [Operación diaria](#operación-diaria)
- [Capacidad y escalamiento](#capacidad-y-escalamiento)
- [Seguridad](#seguridad)
- [Pendientes y límites conocidos](#pendientes-y-límites-conocidos)

La referencia de la API está en [docs/API.md](docs/API.md).

## Celular y escritorio

La interfaz se adapta sola al tamaño de la pantalla, sin instalar nada: se entra por la misma dirección desde el navegador del celular o del computador.

- **Celular y tableta vertical (hasta 860 px de ancho):** el menú de módulos pasa a una barra inferior, las tablas se muestran como tarjetas, los campos y botones tienen tamaño cómodo para el dedo y los teléfonos del cliente se pueden tocar para llamar.
- **Tableta horizontal y ventanas angostas (hasta 1020 px):** las tablas siguen como tarjetas, en dos columnas.
- **Escritorio:** menú superior, tablas completas y dos columnas de trabajo.

Todo el tema visual (paleta Tigo, encabezados, tarjetas y reglas de celular) vive en `frontend-ui/src/theme.css`.

![Ingreso y gestión en celular](docs/capturas/celular-1-ingreso-y-gestion.png)

![Gestión en escritorio](docs/capturas/escritorio-2-gestion.png)

Hay más capturas en [docs/capturas](docs/capturas).

## Arquitectura

```text
                    Navegador (React + Semantic UI)
                                 │  mismo origen
                 ┌───────────────┴────────────────┐
                 │ /                              │ /api
        frontend-ui (estático)        gateway-auth-service  ← único servicio público
                                       │ login, sesiones, RBAC, usuarios
                                       │ reenvía el resto por la red interna
              ┌────────────────────────┼─────────────────────────┐
   catalog-form-service      leads-queue-service      search-reporting-service
   catálogos y reglas de     formulario, cola FIFO,   búsqueda (solo lectura)
   gobernanza de datos       gestión y liberación     e informes con caché
              └────────────────────────┼─────────────────────────┘
                              PostgreSQL (Supabase, pooler)
```

| Componente | Puerto | Responsabilidad |
| --- | --- | --- |
| `services/gateway-auth-service` | 8081 | Login, sesiones, bloqueo por intentos, cambio de contraseña, usuarios y permisos. Es la puerta de entrada: valida el token y reenvía a los demás servicios. |
| `services/catalog-form-service` | 8082 | Catálogos dinámicos en base de datos y reglas de gobernanza del formulario. |
| `services/leads-queue-service` | 8083 | Registro de solicitudes, cola FIFO, toma manual y automática, gestión, retomar y liberación de abandonadas. |
| `services/search-reporting-service` | 8084 | Búsqueda por documento, teléfono, nombre o ID, e informes de supervisión. |
| `frontend-ui` | 8080 | Interfaz con la paleta corporativa y el logo configurable. |
| `services/shared` | — | Código común: validación de tokens, matriz de permisos, reglas de gobernanza y acceso a base de datos. |

Cada servicio es un binario y una imagen independientes. Todos validan el token por su cuenta (firma HS256 con `JWT_SECRET`), así que ninguno confía ciegamente en el gateway.

### Estructura del repositorio

```text
/
├── docker-compose.yml        Ejecución local completa
├── .env.example              Variables de entorno (sin secretos)
├── .do/app.yaml              Especificación de DigitalOcean App Platform
├── .github/workflows/ci.yml  Pruebas automáticas
├── database/
│   ├── schema.sql            Tablas, restricciones e índices
│   ├── seed_catalogs.sql     Catálogos iniciales
│   └── seed_dev_users.sql    Usuarios de prueba (solo local)
├── services/                 Microservicios en Go
├── frontend-ui/              React + Semantic UI
└── docs/API.md               Contratos REST
```

## Roles y permisos

| Rol | Formulario | Gestión | Búsqueda | Informes | Catálogos | Crea y administra usuarios |
| --- | :-: | :-: | :-: | :-: | :-: | --- |
| Administrador | Sí | Sí | Lectura y acciones de gestión | Sí | Sí | Todos los roles |
| Coordinador | | | Lectura | Sí | Sí | Supervisor Call y Supervisor Tienda |
| Supervisor Call | | | Lectura | Sí | | Solo Asesor Call Center |
| Supervisor Tienda | | | Lectura | Sí | | Solo Asesor Tienda de su tienda |
| Asesor Call Center | | Sí | Lectura y acciones de gestión | | | |
| Asesor Tienda | Sí | | Lectura | | | |

- **El Administrador usa todos los módulos.** Como no pertenece a una tienda, en el Formulario elige la regional y la tienda. Lo que gestione o registre aparece a su nombre en los informes.
- **Bloqueo duro de gestión:** solo el Asesor Call Center y el Administrador pueden tomar, actualizar, cerrar, retomar o reabrir una solicitud. Los roles de tienda, los supervisores y el Coordinador reciben `403` del backend aunque llamen a la API directamente.
- **Catálogos solo para el Coordinador y el Administrador:** un cambio de catálogo afecta el formulario y la tipificación de toda la operación. Los supervisores y los asesores no ven el módulo y reciben `403` del backend si llaman a la API directamente. Todos los roles siguen leyendo los catálogos activos.
- **Sin escalamiento de privilegios:** el backend rechaza crear o modificar un usuario cuyo rol no esté en la lista permitida para quien lo crea. La interfaz solo ofrece esos roles.
- La matriz vive en un solo lugar: `services/shared/auth/auth.go`.

## Reglas de negocio

- **Cola FIFO:** las solicitudes pendientes se atienden de la más antigua a la más reciente (`created_at`, luego `id`).
- **Toma automática:** asigna de forma atómica la pendiente más antigua con `FOR UPDATE SKIP LOCKED`. Dos asesores nunca reciben la misma.
- **Toma manual:** el asesor elige una de la cola. Si otro la tomó primero recibe un aviso claro.
- **Una gestión a la vez:** un asesor no puede tener dos solicitudes en gestión. Lo garantiza un índice único en la base de datos.
- **Resultado de la gestión:** cada resultado del catálogo define si la solicitud queda `GESTIONADO` (cerrada) o `RETOMAR` (requiere otra gestión, por ejemplo "No contesta").
- **Retomar:** sirve para hacer una gestión adicional. Un Asesor Call Center (o el Administrador) puede reabrir desde Búsqueda una solicitud ya gestionada, con observación obligatoria, y queda por retomar a su nombre. Si el asesor asignado está inactivo, otro asesor puede asumirla.
- **Duplicados:** un cliente (tipo y número de documento) solo puede tener una solicitud abierta a la vez, sin importar el producto, la operación o la tienda. Mientras esté pendiente, en gestión o por retomar, el formulario no deja registrarlo de nuevo y muestra cuál es la solicitud abierta. Cuando se cierra, se puede volver a registrar. Tampoco se puede reabrir una solicitud cerrada si el cliente ya tiene otra abierta.
- **Liberación automática:** una solicitud en gestión sin actividad durante 30 minutos vuelve a la cola y conserva su posición original. Si venía de retomar, vuelve a retomar con el mismo asesor.
- **Devolver a la cola:** el asesor no tiene que esperar esos 30 minutos. Con el botón **Devolver a la cola** libera de inmediato su gestión en curso, con un motivo obligatorio que queda en el historial, y puede tomar otra. La solicitud vuelve a su posición original, disponible para cualquier asesor (si venía de retomar, vuelve a sus solicitudes por retomar). Durante 30 minutos la toma automática no le entrega a ese asesor la solicitud que devolvió, salvo que sea la única pendiente.
- **Ingreso con cédula:** el usuario de ingreso de cada persona es su cédula, solo números. No se puede entrar con un usuario de letras. Si la cédula de alguien quedó mal, quien lo administra la corrige desde **Usuarios**, con el botón Editar.
- **Usuarios:** el listado se busca por nombre o cédula, se filtra por rol y estado y se pagina de 20 en 20 en el servidor, así responde igual con pocos usuarios que con miles.
- **Gobernanza de datos:** nombres en mayúsculas, sin tildes ni espacios dobles; teléfonos de exactamente 10 dígitos; documento validado según su tipo; solo valores de catálogos activos. Las reglas se aplican en la interfaz y otra vez en el backend, y la base de datos las refuerza con restricciones `CHECK`.
- **Tienda asignada:** los asesores y supervisores de tienda tienen una tienda. El formulario la carga sola y el backend no acepta otra.

### Estados

| Estado | Significado | Color |
| --- | --- | --- |
| `PENDIENTE` | En cola, sin asesor | Ámbar `#FFBF01` |
| `EN_GESTION` | Un asesor la está atendiendo | Cian `#00C9F4` |
| `RETOMAR` | Requiere una gestión adicional | Ámbar con borde |
| `GESTIONADO` | Cerrada | Verde `#00F52D` |

## Ejecutar en local

### Con Docker (recomendado)

Requiere Docker con Compose.

```bash
cp .env.example .env
docker compose up --build
```

Abre <http://localhost:8080>. La base de datos se crea sola con el esquema, los catálogos y estos usuarios de prueba (contraseña `Prueba2026*` para todos):

| Cédula (usuario de ingreso) | Rol |
| --- | --- |
| `1000000001` | Administrador |
| `1000000002` | Coordinador |
| `1000000003` | Supervisor Call |
| `1000000004` | Supervisor Tienda (Bogota) |
| `1000000005`, `1000000006` | Asesor Call Center |
| `1000000007` | Asesor Tienda (Bogota) |
| `1000000008` | Asesor Tienda (Medellin) |

Son cédulas inventadas, solo para desarrollo.

Para empezar de cero: `docker compose down -v`.

### Sin Docker

Requiere Go 1.26, Node 22 y PostgreSQL 15 o superior.

```bash
# 1. Base de datos
createdb tipificador
psql -d tipificador -f database/schema.sql
psql -d tipificador -f database/seed_catalogs.sql
psql -d tipificador -f database/seed_dev_users.sql

# 2. Servicios (cada uno en su terminal, desde services/)
export DATABASE_URL="postgres://usuario:clave@localhost:5432/tipificador?sslmode=disable"
export JWT_SECRET="solo-desarrollo-local-cambia-este-valor-0000000000"
export COOKIE_SECURE=false
go run ./catalog-form-service
go run ./leads-queue-service
go run ./search-reporting-service
go run ./gateway-auth-service

# 3. Interfaz (desde frontend-ui/)
npm install
npm run dev        # http://localhost:5173
```

## Pruebas

```bash
# Backend: pruebas unitarias
cd services && go test ./...

# Backend: incluye las pruebas de integración de la cola (necesitan una base
# con schema.sql y seed_catalogs.sql; crean y borran sus propios datos)
TEST_DATABASE_URL="postgres://usuario:clave@localhost:5432/tipificador?sslmode=disable" go test -race ./...

# Interfaz: verificación de tipos y compilación
cd frontend-ui && npm run build
```

Las pruebas de integración lanzan 20 asesores a la vez contra la cola y comprueban que nadie recibe una solicitud repetida, que se respeta el orden FIFO y que una solicitud abandonada vuelve a su lugar. GitHub Actions ejecuta todo en cada pull request y además levanta la plataforma completa con Docker Compose.

## Despliegue en Supabase y DigitalOcean

### 1. Base de datos en Supabase

1. Crea un proyecto en Supabase. Elige una región cercana a la de DigitalOcean (por ejemplo, este de Estados Unidos si la app queda en `nyc`).
2. En **SQL Editor** ejecuta, en este orden, el contenido de `database/schema.sql` y luego `database/seed_catalogs.sql`. **No ejecutes `seed_dev_users.sql`**: son usuarios de prueba con contraseña conocida.
3. En **Connect**, copia la cadena de **Transaction pooler** (puerto `6543`) y agrégale `?sslmode=require` al final. Esa es tu `DATABASE_URL`.

El esquema activa RLS en todas las tablas sin políticas. Así la API pública de datos de Supabase no puede leer ni escribir nada; solo los microservicios, que se conectan como dueños de las tablas.

### 2. Aplicación en DigitalOcean App Platform

1. Fusiona el código en `main`.
2. Crea la app a partir de `.do/app.yaml`:
   - Con la terminal: `doctl apps create --spec .do/app.yaml`
   - O desde el panel: **Create App**, conecta el repositorio y luego pega el archivo en **Settings > App Spec > Edit**.
3. En **Settings**, edita estas variables y márcalas como cifradas (**Encrypt**):

   | Variable | Dónde | Valor |
   | --- | --- | --- |
   | `DATABASE_URL` | Nivel de app | La cadena del pooler de Supabase |
   | `JWT_SECRET` | Nivel de app | Genera una con `openssl rand -base64 48` |
   | `BOOTSTRAP_ADMIN_PASSWORD` | `gateway-auth-service` | Contraseña temporal del primer Administrador (8 o más caracteres, con letras y números) |

4. Guarda. La app se vuelve a desplegar sola.

El primer despliegue falla a propósito mientras esas variables tengan el texto `REEMPLAZAR_EN_DIGITALOCEAN`: los servicios no arrancan con una llave corta ni con una base inválida. Nunca escribas los valores reales en el archivo del repositorio.

### 3. Primer ingreso

1. Entra con la cédula que pusiste en `BOOTSTRAP_ADMIN_USERNAME` y la contraseña temporal. La plataforma te obliga a cambiarla. Esa variable debe ser una cédula (solo números): con otro valor el servicio no arranca mientras no exista un Administrador.
2. Crea al Coordinador. El Coordinador crea a los supervisores y cada supervisor crea a sus asesores.
3. Cuando el Administrador ya exista puedes borrar `BOOTSTRAP_ADMIN_PASSWORD` en DigitalOcean; solo se usa si no hay ningún Administrador.

## Operación diaria

**Ajustar catálogos.** Solo el Coordinador y el Administrador lo hacen desde el módulo **Catálogos**; el cambio aplica de inmediato. También se puede por SQL:

```sql
-- Nuevo resultado que cierra la gestión
INSERT INTO catalog_items (catalog_type, code, label, sort_order, estado_resultante)
VALUES ('RESULTADO_GESTION', 'CANCELADO_PARCIAL', 'Cancelacion parcial', 70, 'GESTIONADO');

-- Quitar un valor de los formularios sin borrar el historial
UPDATE catalog_items SET is_active = FALSE
 WHERE catalog_type = 'MOTIVO_CANCELACION' AND code = 'OTRO';
```

Los resultados y motivos incluidos son **simulados**. Reemplázalos cuando el cliente entregue la lista final. Los cambios hechos por SQL tardan hasta 30 segundos en verse por la caché de catálogos.

**Informes del Supervisor Tienda.** Por defecto ve todas las tiendas. Para limitarlo a su tienda, pon `REPORT_SCOPE_SUPERVISOR_TIENDA=TIENDA` en `search-reporting-service`.

**Logo.** Reemplaza `frontend-ui/public/logo.png`, o define `VITE_LOGO_URL` con otra ruta, URL o data URI. También se puede inyectar sin recompilar definiendo `window.__APP_CONFIG__ = { logoUrl: '…' }` antes de cargar la app. El logo se descarga una vez y se reutiliza en memoria; en el encabezado azul se muestra en blanco.

**Tiempos de sesión y de abandono.** `SESSION_IDLE_MINUTES`, `SESSION_MAX_MINUTES`, `LOGIN_MAX_ATTEMPTS`, `LOGIN_LOCK_MINUTES` y `LEAD_ABANDON_MINUTES`. Todas las variables están explicadas en `.env.example`.

## Capacidad y escalamiento

La meta es atender más de 20 solicitudes por segundo y cerca de 8000 solicitudes al día.

- **Backend.** Cada servicio en Go usa pocos megabytes de memoria y no guarda estado, así que escala agregando instancias. El tamaño más económico de App Platform solo permite una instancia por servicio; para tener varias hay que subir de tamaño.
- **Base de datos.** Las consultas frecuentes usan índices y las lecturas repetidas se sirven desde cachés cortas (cola 3 s, resumen por agente 15 s, catálogos e informes 30 s). Los informes no recorren el histórico completo: cuentan estados abiertos y rangos de fechas.
- **Conexiones.** Cada servicio abre como máximo `DB_MAX_CONNS` conexiones (5 por defecto) contra el pooler en modo transacción. Súbelo junto con el plan de Supabase.
- **Supabase Free sirve para pruebas, no para producción.** Tiene 500 MB y pausa el proyecto tras una semana sin uso. Con 8000 solicitudes diarias se estima un consumo cercano a 12 MB por día (solicitud, historial e índices), así que se llenaría en unas semanas. Es una estimación; mide el tamaño real en el panel de Supabase.

Orden sugerido para escalar: pasar Supabase a un plan pago antes de salir en vivo, subir `DB_MAX_CONNS`, y luego aumentar tamaño e instancias de `gateway-auth-service` y `leads-queue-service`, que son los que más tráfico reciben.

## Seguridad

- Contraseñas con bcrypt (costo 12). Las contraseñas temporales se muestran una sola vez y nunca se guardan en claro.
- Token de acceso de 10 minutos que vive solo en la memoria del navegador. La sesión se renueva con una cookie `HttpOnly`, `Secure` y `SameSite=Strict` que JavaScript no puede leer.
- Cierre de sesión a los 30 minutos de inactividad y tope de 8 horas por sesión. Desactivar un usuario o restablecer su contraseña cierra sus sesiones.
- Bloqueo de la cuenta 15 minutos tras 5 intentos fallidos, más un límite de intentos por dirección IP.
- Cambio de contraseña obligatorio en el primer ingreso; hasta hacerlo, el backend no permite usar ningún módulo.
- Todas las consultas SQL usan parámetros. El cuerpo de las solicitudes se limita a 1 MB y se rechazan campos desconocidos.
- Ningún secreto está en el repositorio. `.env` está excluido por `.gitignore`.

## Pendientes y límites conocidos

- **Tratamiento de datos:** la plataforma no registra la autorización de tratamiento de datos del cliente (Ley 1581 de 2012). Se retiró a pedido de la operación; si más adelante se necesita, hay que volver a incluirla.
- **Catálogos de resultados y motivos:** son simulados.
- **Despliegue:** `.do/app.yaml` se preparó según la documentación de App Platform, pero no se ha desplegado todavía en una cuenta real. Puede requerir ajustes menores en el primer despliegue.
- **Retención de datos:** no hay archivado automático de solicitudes antiguas. Conviene definir una política antes de que la base crezca.
- **Informes:** no hay exportación a Excel, por decisión del proyecto, para no cargar la base de datos.
