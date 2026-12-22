# Plataforma Operativa de Gestión de Cancelaciones

Herramienta interna para registrar solicitudes de cancelación en tienda y gestionarlas desde el Call Center en orden de llegada. Está construida con microservicios en Go, una interfaz en React con Semantic UI y PostgreSQL. En producción corre completa en DigitalOcean: los servicios en App Platform, con dos copias de cada uno, y la base en PostgreSQL gestionado.

No es un sitio comercial: no tiene landing, banners ni comparadores. Es una herramienta de trabajo rápida para asesores y supervisores.

## Contenido

- [Celular y escritorio](#celular-y-escritorio)
- [Arquitectura](#arquitectura)
- [Roles y permisos](#roles-y-permisos)
- [Entidades de Call Center](#entidades-de-call-center)
- [Mesa de ayuda](#mesa-de-ayuda)
- [Recuperar la contraseña](#recuperar-la-contraseña)
- [Datos personales, cookies y avisos legales](#datos-personales-cookies-y-avisos-legales)
- [Reglas de negocio](#reglas-de-negocio)
- [Ejecutar en local](#ejecutar-en-local)
- [Pruebas](#pruebas)
- [Despliegue en DigitalOcean](#despliegue-en-digitalocean)
- [Operación diaria](#operación-diaria)
- [Capacidad y escalamiento](#capacidad-y-escalamiento)
- [Seguridad](#seguridad)
- [Pendientes y límites conocidos](#pendientes-y-límites-conocidos)

La referencia de la API está en [docs/API.md](docs/API.md) y la guía de despliegue paso a paso en [docs/DIGITALOCEAN.md](docs/DIGITALOCEAN.md).

## Celular y escritorio

La interfaz se adapta sola al tamaño de la pantalla, sin instalar nada: se entra por la misma dirección desde el navegador del celular o del computador.

- **Celular y tableta vertical (hasta 860 px de ancho):** el menú de módulos pasa a una barra inferior, las tablas se muestran como tarjetas, los campos y botones tienen tamaño cómodo para el dedo y los teléfonos del cliente se pueden tocar para llamar.
- **Tableta horizontal y ventanas angostas (hasta 1020 px):** las tablas siguen como tarjetas, en dos columnas.
- **Escritorio:** menú superior, tablas completas y dos columnas de trabajo.

Todo el tema visual (paleta Tigo, encabezados, tarjetas y reglas de celular) vive en `frontend-ui/src/theme.css`.

El ingreso y sus variantes (recuperar la contraseña y cambio obligatorio) comparten `frontend-ui/src/components/AuthShell.tsx`: fondo azul con los círculos de la marca girando en órbitas alrededor del logo, y el formulario en una tarjeta blanca con el saludo y la fecha. La animación es solo CSS (`transform` y `opacity`), así que la mueve el compositor del navegador sin ejecutar código en cada cuadro; se queda quieta si el sistema pide reducir el movimiento y descansa sola tras tres minutos sin actividad.

![Ingreso en escritorio](docs/capturas/escritorio-1-ingreso.png)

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
                  PostgreSQL gestionado (pool de conexiones en modo transacción)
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
├── .github/workflows/
│   ├── ci.yml                Pruebas automáticas
│   └── prueba-de-carga.yml   Prueba de carga contra el despliegue, lanzada a mano
├── database/
│   ├── schema.sql            Tablas, restricciones e índices
│   ├── seed_catalogs.sql     Catálogos iniciales
│   ├── revertir_motivo_autogestion_entidades.sql   Vuelta atrás del motivo, las entidades y los enlaces de contraseña
│   ├── revertir_primera_toma.sql   Vuelta atrás de la primera toma que usan los informes
│   ├── eliminar_datos_dos_pasos.sql   Borrado opcional y manual de los datos archivados de la verificación en dos pasos
│   └── seed_dev_users.sql    Usuarios de prueba (solo local)
├── services/                 Microservicios en Go
│   └── loadtest/             Herramienta de prueba de carga
├── frontend-ui/              React + Semantic UI
├── tests/                    Pruebas por fuera (API y navegador) y mediciones
└── docs/
    ├── API.md                Contratos REST
    ├── DIGITALOCEAN.md       Guía de despliegue paso a paso
    ├── INFORME_SEGURIDAD_RENDIMIENTO.md     Revisión de diciembre de 2026: seguridad, rendimiento con 1.480 usuarios, retiro de los dos pasos y pendientes legales
    └── AUDITORIA_RENDIMIENTO_SEGURIDAD.md   Auditoría anterior: mediciones antes y después, y hallazgos de seguridad
```

## Roles y permisos

Los permisos por módulo son **configurables**. El Administrador los cambia en **Usuarios > Roles y permisos**, con una matriz de roles contra módulos. Se guardan en la base de datos (`role_permissions`), el backend los valida en cada petición (no solo el menú) y cada cambio queda en el historial con quién, cuándo y qué cambió (`permission_audit`).

Matriz inicial:

| Rol | Formulario | Gestión | Búsqueda | Informes | Usuarios | Catálogos |
| --- | :-: | :-: | :-: | :-: | :-: | :-: |
| Administrador | Fijo: sí | Fijo: sí | Fijo: sí | Fijo: sí | Fijo: sí | Fijo: sí |
| Líder | | | Sí | Sí | Sí | Sí |
| Back de Accesos | Fijo: no | Fijo: no | Fijo: no | Fijo: no | Fijo: sí | Fijo: no |
| Supervisor Call | | | Sí | Sí | Sí | |
| Supervisor Tienda | | Fijo: no | Sí | Sí | Fijo: no | |
| Asesor Call Center | | Sí | Sí | | Fijo: no | |
| Asesor Tienda | Sí | Fijo: no | Sí | | Fijo: no | |

Las casillas marcadas como fijas no se pueden cambiar, ni desde la pantalla ni llamando a la API:

- **El Administrador siempre conserva acceso total**, para no quedar bloqueado. "Roles y permisos" es exclusivo del Administrador.
- **Bloqueo duro de gestión:** Asesor Tienda y Supervisor Tienda nunca pueden tomar, actualizar, cerrar, retomar ni reabrir una solicitud. Reciben `403` del backend aunque llamen a la API directamente.
- **Control de accesos centralizado:** el Supervisor Tienda y los asesores no tienen el módulo Usuarios. Editar, activar, desactivar y restablecer contraseñas es solo del Administrador, el Líder y el Back de Accesos; cualquier otro recibe `403` del backend aunque llame a la API directamente. El Supervisor Call tiene el módulo solo para crear y consultar a los Asesores Call de su propia entidad (ver [Entidades de Call Center](#entidades-de-call-center)).
- **El Back de Accesos solo administra usuarios.** Es el rol puntual del equipo que atiende las solicitudes de acceso: no ve solicitudes de clientes, informes ni catálogos.

Además:

- **Correo de cada usuario.** Es obligatorio al crear un usuario y no se repite: dos usuarios no pueden tener el mismo. Se guarda cifrado. Solo lo escriben y lo cambian quienes administran usuarios, nunca el propio usuario, porque ahí le llegan los avisos de la [Mesa de ayuda](#mesa-de-ayuda). Los usuarios creados antes de este cambio, los de prueba de `seed_catalogs.sql` y el Administrador inicial quedan sin correo hasta que se lo pongan en **Usuarios > Editar** (al Administrador se lo pone otro Administrador, porque nadie se administra a sí mismo). Para muchos a la vez, por ejemplo después de cargar usuarios por SQL (donde el correo no se puede escribir porque va cifrado), el Administrador, el Líder y el Back de Accesos usan **Usuarios > Cargar correos**: pegan las columnas cédula y correo copiadas de Excel, revisan qué va a pasar y confirman. Solo se completan correos vacíos; uno que ya existe no se cambia.
- **Quién crea usuarios.** El Administrador, el Líder y el Back de Accesos, de cualquier entidad y regional. El Supervisor Call, solo Asesores Call de su entidad y su operación. El Administrador puede quitarle el módulo Usuarios al Líder o al Supervisor Call desmarcando la casilla; a nadie más se le puede dar.
- **Sin escalamiento de privilegios.** Tener el módulo Usuarios no permite crear cualquier rol ni administrar a cualquier usuario. El Administrador crea todos los roles. El Líder y el Back de Accesos crean y administran supervisores y asesores, de cualquier entidad y regional, pero no a Administradores, Líderes ni otros Back de Accesos: a quienes administran usuarios solo los crea el Administrador. Nadie se administra a sí mismo. El rol de un usuario que ya existe solo lo cambia el Administrador (ver [Operación diaria](#operación-diaria)). El Supervisor Call solo crea Asesores Call de su entidad y no cambia a nadie. El backend rechaza cualquier otro caso con `403`.
- **Cómo se pide un usuario.** Las altas, los cambios, los retiros y los restablecimientos de contraseña se piden al equipo de accesos con el formato de solicitud de accesos (documento de operación, fuera del repositorio), que también fija las políticas de acceso y los tiempos de respuesta (ANS).
- **El Administrador usa todos los módulos.** Como no pertenece a una tienda, en el Formulario elige la regional y la tienda. Lo que gestione o registre aparece a su nombre en los informes.
- Un cambio de permisos aplica en el backend en segundos (`PERMISSIONS_CACHE_SECONDS`, 5 por defecto), sin que nadie tenga que salir y volver a entrar. El menú de quien ya está dentro se ajusta solo: de inmediato si intenta usar un módulo que ya no tiene, o en la siguiente renovación de su sesión (máximo 10 minutos).
- La matriz inicial y las casillas fijas están en `services/shared/auth`.

### Alcance por entidad y por regional

Además del módulo, cada usuario tiene un **alcance**: qué solicitudes ve. Lo define su rol junto con su operación, su entidad de Call Center o su regional, y lo aplica el servidor en cada consulta (no solo la pantalla). El Administrador, el Líder y el Back de Accesos administran usuarios de todas las entidades y regionales.

> **Cómo se llama cada cosa.** En las pantallas, Tigo o Coltel es la **Operación** del usuario, y ABAI, Emtelco o Tigo es su **Entidad** (la empresa de Call Center a la que pertenece, ver [Entidades de Call Center](#entidades-de-call-center)). En esta sección, "entidad" a secas es la operación: así se llama todavía en la base y en la API (`users.entidad_id`, `?entidad=`), que no cambiaron de nombre para no romper nada.

- **Entidad (operación):** una operación del catálogo (`OPERACION`): Tigo o Coltel. Solo aplica a los roles de Call Center (Asesor Call Center y Supervisor Call).
- **Entidad de Call Center:** ABAI, Emtelco o Tigo (catálogo `ENTIDAD`). También solo para los roles de Call Center, y se suma a la operación.
- **Regional:** la de la tienda del usuario (en el catálogo, cada `TIENDA` pertenece a una `REGIONAL`). Solo aplica a los roles de tienda (Asesor Tienda y Supervisor Tienda).

| Rol | Qué solicitudes ve | A quién crea y administra |
| --- | --- | --- |
| Administrador | Todas | Todos los roles |
| Líder | Todas | Supervisores y asesores; elige la entidad o la regional de cada uno |
| Back de Accesos | Ninguna | Supervisores y asesores; elige la entidad o la regional de cada uno |
| Supervisor Call | Solo las de su operación y, si es de un aliado, las que gestiona su entidad de Call Center (Búsqueda e Informes) | Crea y consulta Asesores Call de su entidad y su operación. No los edita |
| Asesor Call Center | Solo las de su operación: la cola compartida y las que gestiona su entidad de Call Center (cola, tomas, retoma y Búsqueda) | Nadie |
| Supervisor Tienda | Solo las de su regional (Búsqueda e Informes) | Nadie |
| Asesor Tienda | Solo las de su regional (Búsqueda). Registra solicitudes de cualquier operación | Nadie |

**Solicitudes.** El filtro va en todas las consultas: la cola, las tomas, la retoma, la reapertura, la búsqueda por documento, teléfono, nombre o ID, el detalle con su historial y los informes. Una solicitud fuera del alcance se responde como si no existiera (`404 not_found`), con el mismo mensaje que un número inexistente, para que no se pueda averiguar qué hay en otra entidad o regional probando números.

**Usuarios.** El Líder y el Back de Accesos ven, crean, editan, activan, desactivan y restablecen la contraseña de supervisores y asesores de todas las entidades y regionales. En la pestaña **Mesa de ayuda** atienden los casos de quienes no pueden entrar (ver [Mesa de ayuda](#mesa-de-ayuda)). Al crear eligen la entidad y la operación (roles de Call Center) o la regional y la tienda (roles de tienda). El Supervisor Call solo lista y crea Asesores Call de su entidad y su operación. Un Supervisor Tienda o un asesor que llame a `/api/users` recibe `403`, aunque se manipule la petición o alguien le marque la casilla directamente en la base.

**Cambio inmediato.** El alcance se lee de la base en cada petición. Si a un asesor le cambian la entidad, aplica en su siguiente consulta, sin volver a entrar: deja de ver las solicitudes de la entidad anterior, incluidas las que tenía por retomar, que puede asumir otro asesor de esa entidad buscándolas en **Búsqueda**. La gestión que tenga en curso en ese momento sí la puede terminar.

**Informes.** El Supervisor Call ve el informe de su operación y de su entidad de Call Center, y no puede cambiar esos filtros. El Supervisor Tienda ve el de su regional. Líder y Administrador ven todo, con filtro por entidad, por operación y por motivo de escalamiento, y la tarjeta "Cola por operación".

#### Entidad Mixto (desactivada)

Mixto era la entidad "todas las operaciones": un usuario de Call Center sin entidad (`users.entidad_id` en `NULL`). Está **desactivada**: no aparece en las listas ni se puede asignar. La lógica se conserva en el código y en la base, y se vuelve a activar con `ENTIDAD_MIXTO_ENABLED=true` en `gateway-auth-service`, `leads-queue-service` y `search-reporting-service` (el mismo valor en los tres).

Mientras esté desactivada, un Asesor Call Center o un Supervisor Call que siga sin entidad no ve solicitudes ni informes: la pantalla le avisa que le falta la entidad. Nada se reasigna solo. `database/usuarios_en_mixto.sql` lista esos usuarios, con lo que ha gestionado cada uno por entidad, y trae las plantillas para pasarlos a Tigo o a Coltel. También se puede hacer en **Usuarios**, con el filtro "Sin entidad".

## Entidades de Call Center

Cada Asesor Call Center y cada Supervisor Call pertenece a una **entidad de Call Center**, además de su operación (Tigo o Coltel). Las entidades son un catálogo en la base (`ENTIDAD`), así que se agregan sin tocar código:

| Entidad | Tipo | Qué ve su gente |
| --- | --- | --- |
| ABAI | Aliado de Call Center | Solo lo de ABAI |
| Emtelco | Aliado de Call Center | Solo lo de Emtelco |
| Tigo | Entidad general | Todas las entidades |

**Quién las administra.** Solo el Administrador, en **Catálogos > Entidades de Call Center**: crea aliados nuevos, les cambia el nombre, marca cuál es entidad general y las activa o desactiva. El Líder las consulta, pero no las cambia; cualquier otro recibe `403`. Una entidad con usuarios activos no se puede desactivar: primero se pasan a otra en **Usuarios**.

**Reparto de solicitudes: cola compartida.** Una solicitud pendiente no es de ninguna entidad. Le aparece a todos los asesores de su operación (Tigo o Coltel, la regla de siempre), sean de ABAI o de Emtelco, y es de quien la toma primero, por orden de llegada. Al tomarla queda marcada con la entidad de ese asesor (`solicitudes_cancelacion.entidad_call_id`) y desde ese momento el otro aliado ya no la ve ni la toca. Si se devuelve a la cola, vuelve a ser de todos. Si un aliado atiende solo una operación (por ejemplo, ABAI solo Coltel y Emtelco solo Tigo), basta con configurar así a sus usuarios: cada solicitud le llega únicamente al aliado de su operación.

**Qué ve cada quién.**

- **Asesor Call de un aliado:** la cola compartida de su operación y las gestiones de su entidad. Una gestión del otro aliado se le responde como si no existiera (`404`), en Búsqueda, en el detalle y al intentar tomarla, retomarla o reabrirla.
- **Supervisor Call de un aliado:** informes, agentes, búsquedas y usuarios solo de su entidad. En Informes la entidad viene fija; pedir otra por la API responde `403`. En Usuarios crea y consulta Asesores Call de su entidad y su operación; no los edita, no los desactiva y no les restablece la contraseña (eso sigue en el equipo de accesos y en [Recuperar la contraseña](#recuperar-la-contraseña)), y no ve la bandeja de la mesa de ayuda.
- **Supervisor Call de la entidad general (Tigo), Líder y Administrador:** ven todas las entidades, con un filtro por entidad en Informes, Usuarios y Búsqueda. El Supervisor Call general sigue limitado a su operación.
- **Roles de tienda:** no tienen entidad de Call Center; su alcance sigue siendo la regional.

**Reglas al crear o editar usuarios.** Un rol de Call Center lleva siempre entidad y operación. Un Asesor Call es de un aliado, nunca de la entidad general; un Supervisor Call puede ser de un aliado o de la general. Si a un usuario lo pasan de entidad, el cambio aplica en su siguiente consulta y sus gestiones abiertas pasan con él.

**Todo se aplica en el servidor.** El alcance se lee de la base en cada petición, no del token ni de la pantalla: cambiar la dirección o llamar a la API directamente no muestra ni deja tocar nada de otra entidad. Un Asesor Call o un Supervisor Call sin entidad asignada no ve solicitudes ni informes hasta que se la asignen.

**Al actualizar desde una versión anterior** los usuarios de Call Center que ya existían quedan en ABAI, una sola vez, para que nadie pierda el acceso. Los de Emtelco se pasan después desde **Usuarios > Editar** (ver [Actualizar la versión](#actualizar-la-versión)).

## Mesa de ayuda

En la pantalla de ingreso, debajo del botón **Ingresar**, está el botón **Mesa de ayuda**. Abre un formulario corto para quien no puede entrar: motivo, cédula, nombre, celular de contacto y una descripción. No pide correo: el número de caso y la respuesta le llegan al correo registrado en su usuario (ver [Avisos por correo](#avisos-por-correo)). También aparece en el paso del código de la verificación en dos pasos. No necesita sesión.

| Motivo | Descripción |
| --- | --- |
| Olvidé mi contraseña | Opcional |
| Mi usuario está bloqueado | Opcional. El formulario recuerda que el bloqueo se quita solo a los 15 minutos |
| La aplicación muestra un error | Obligatoria |
| Otro motivo | Obligatoria |

Para agregar o cambiar un motivo se edita la lista `helpDeskReasons` de `services/gateway-auth-service/mesa_ayuda.go`; la interfaz y la base no cambian.

**Dónde se atienden los casos.** Cada envío es una fila de la tabla `mesa_ayuda_casos`, en estado `ABIERTO`, y aparece en **Usuarios > Mesa de ayuda**. La bandeja la tienen quienes administran usuarios: el Administrador, el Líder y el Back de Accesos. Es sencilla a propósito:

- **Se consulta al abrirla y con el botón Actualizar.** No pregunta sola cada pocos segundos, así que no carga el servidor.
- **Abiertos**, del más antiguo al más reciente, que es el orden en que se atienden. Los que llevan más de 2 horas (el ANS de contraseñas, desbloqueos y reinicios) se marcan en ámbar. **Cerrados**, los últimos cerrados primero, con quién lo cerró y su nota.
- **Cada caso trae la cuenta de esa cédula**, si existe: nombre en la plataforma, rol, tienda o entidad, si está activa o bloqueada y su último ingreso. Así se compara con lo que escribió la persona antes de tocar nada. De una cuenta que quien atiende no administra solo se ve el rol.
- **Atender ahí mismo.** "Lo atiendo yo" pone el caso `EN_PROCESO` a su nombre, para que los demás lo vean. Desde el caso se **restablece la contraseña** (también quita el bloqueo y cierra sus sesiones; la temporal se muestra una vez para dictarla por llamada).
- **Solo cuentas que administra, activas y ajenas.** El Back de Accesos y el Líder atienden supervisores y asesores; el Administrador, todos. Nadie se atiende a sí mismo. Una cuenta desactivada no se restablece: su jefe pide la reactivación. El Back de Accesos solo reinicia la verificación desde un caso abierto: fuera de la bandeja sigue siendo del Administrador y el Líder.
- **Cerrar** pide el resultado (resuelto o descartado) y una nota de qué se hizo, que se llena sola con lo que se hizo en el caso. La nota le llega a la persona en el aviso de cierre, así que la bandeja rechaza una nota que contenga una contraseña temporal. Restablecer, reiniciar y cerrar los puede hacer cualquiera de los tres aunque otra persona tenga el caso, para que no quede atascado. Un caso cerrado no se reabre: si la persona vuelve a escribir, llega como caso nuevo.

**Lo que el formulario no hace, a propósito.** No restablece contraseñas ni desbloquea cuentas: solo guarda el caso. Sus datos los escribe cualquiera que abra la pantalla de ingreso, sin verificar. **Quien atienda un caso debe confirmar la identidad de la persona** (por ejemplo, con su supervisor) antes de cambiarle algo, y no entregar una contraseña temporal al celular del formulario sin esa confirmación. La bandeja lo recuerda encima de los botones.

**Protecciones.**

- **No revela si una cédula tiene cuenta.** Responde siempre lo mismo, tenga o no la cédula un usuario con correo, y no entrega el número de caso en la respuesta (le llega por correo) ni avisa si ya había uno. La búsqueda del correo registrado va en la misma sentencia que guarda el caso, así que tampoco tarda distinto.
- **Límite por dirección IP:** `HELPDESK_RATE_PER_HOUR` (20) envíos por hora, por copia del servicio. Una sede completa sale a internet por una sola dirección: súbelo si su gente llega al tope.
- **Tope diario:** `HELPDESK_MAX_PER_DAY` (1000) casos nuevos en 24 horas entre todas las direcciones.
- **Un caso abierto por cédula y motivo.** Insistir no crea otro ni cambia el celular del primero (así nadie desvía un caso ajeno a su número); suma un reintento en `reintentos` y `ultimo_intento_at`.
- La misma verificación anti-bot del ingreso (Turnstile), si está activa.
- Solo acepta el envío desde la propia interfaz, valida y limpia cada campo, y no escribe la cédula, el celular ni el correo en los registros del servicio.
- **El celular se guarda cifrado** con `DATA_ENCRYPTION_KEY`, como los teléfonos de los clientes, y la copia del correo del usuario también. Los casos de antes de los avisos conservan su celular sin cifrar y no tienen correo.

### Avisos por correo

Cada caso tiene un número, `MA-000123`, que la persona recibe por correo. Los avisos son solo informativos: salen de `no-responder@avisos.gestioncancelaciones.com`, que no recibe respuestas.

| Aviso | Cuándo | Qué dice |
| --- | --- | --- |
| Recibido | Al llegar un caso nuevo | Número de caso, motivo, fecha y el ANS de 2 horas hábiles. En los motivos de acceso, que la llamarán al celular terminado en los 3 últimos dígitos que dejó |
| Cierre | Al cerrar el caso | Si quedó resuelto o se cerró, la nota de quien lo atendió y el botón para ingresar |

Todos saludan con el nombre registrado en la plataforma y llevan el recordatorio de que nunca se le pedirá ni enviará su contraseña. En **Usuarios > Mesa de ayuda** cada caso muestra el correo registrado y cómo va cada aviso: enviado, en cola, no se pudo enviar o no se envió (con el motivo).

**A qué correo.** Al del usuario de la cédula que escribieron en el formulario, el que registró el equipo de accesos en **Usuarios** (ver [Correo de cada usuario](#roles-y-permisos)). El formulario no pide correo, así que nadie puede desviar los avisos a otra dirección.

- **Cédula sin usuario o usuario sin correo:** el caso llega igual, sin avisos, y la bandeja dice "Sin correo registrado" para avisarle por llamada. La persona ve el mismo mensaje en los dos casos.
- **Alguien usa la cédula de otra persona:** el aviso le llega al dueño de la cédula, que así se entera. El de recibido le pide avisarle a su supervisor si no hizo la solicitud.
- **El caso guarda una copia cifrada del correo que tenía el usuario al llegar.** Si después se lo cambian, el aviso de cierre de ese caso va al correo de antes; los casos nuevos, al nuevo.

**Cómo se envían.** Con [Resend](https://resend.com), por su API web: DigitalOcean bloquea los puertos de correo. El plan gratuito alcanza para 3.000 correos al mes y 100 al día; el Pro, 20 USD al mes por 50.000. Guardar el caso no espera al proveedor: el aviso queda en la tabla `mesa_ayuda_correos` y el servicio lo envía en segundo plano. Si el proveedor falla, reintenta al minuto, a los 5, 15 y 60 minutos y a las 3 horas; un rechazo definitivo (por ejemplo, una dirección inválida) o el último intento lo dejan como fallido. Con dos copias del servicio cada aviso lo envía una sola, y la llave de idempotencia evita duplicados si una copia se cae a mitad de un envío.

**Para activarlos:**

1. Crear la cuenta en Resend y agregar el dominio `avisos.gestioncancelaciones.com` (Domains > Add domain). Si el dominio está en Cloudflare, "Sign in to Cloudflare" crea los registros DNS solo; si no, se copian a mano. Luego, Verify DNS Records.
2. Crear una API key con permiso de solo envío (Sending access).
3. En DigitalOcean, en el componente `gateway-auth-service`, agregar `RESEND_API_KEY` con la llave, marcada como **Encrypt**. Nunca en el repositorio ni en un chat.
4. Agregar en el DNS el registro DMARC, que Resend no crea: tipo TXT, nombre `_dmarc`, contenido `v=DMARC1; p=none;`. Sin él los correos caen con más facilidad en no deseados (ver abajo).

Sin `RESEND_API_KEY` no se envía nada: los casos llegan igual, la bandeja avisa que los correos no están activos y los avisos esperan en cola. Un aviso que pasa 24 horas sin salir ya no se envía. Variables: `MAIL_FROM` (remitente, del dominio verificado), `APP_PUBLIC_URL` (para el botón del aviso de cierre; en DigitalOcean es `${APP_URL}`), `HELPDESK_MAIL_PER_ADDRESS` y `MAIL_TIMEOUT_SECONDS`.

**Si los correos llegan a no deseados.** Un dominio nuevo no tiene historial y los proveedores (sobre todo Outlook y Hotmail) desconfían al principio. Lo que más pesa, en orden:

1. **Registro DMARC** (paso 4 de arriba). Resend configura SPF y DKIM al verificar el dominio, pero no DMARC. Puesto en `_dmarc.gestioncancelaciones.com` cubre también a `avisos`. Cuando lleve unas semanas pasando, se puede endurecer a `p=quarantine`.
2. **Sin seguimiento de clics ni de aperturas.** En Resend viene apagado: no activarlo para este dominio (Domains > el dominio > Configuration > Enable tracking metrics). El seguimiento cambia el enlace del correo por otro y agrega una imagen invisible, y los proveedores lo tratan como publicidad o como suplantación.
3. **Que los primeros destinatarios lo marquen como "No es correo no deseado"** y agreguen el remitente a sus contactos. Si los usuarios tienen correo corporativo, pedirle a su área de sistemas que permita el dominio `avisos.gestioncancelaciones.com`.
4. **El contenido ya cumple:** lleva versión en texto además del HTML, pesa unos 4 KB, no tiene imágenes y su único enlace va al dominio propio. Los fondos de la plantilla se declaran como `background-color` y `bgcolor` porque, con la forma corta `background`, los filtros toman el texto blanco del encabezado por texto oculto.

**Para que nadie lo use para llenar de correos a alguien.** El formulario es público, pero solo manda avisos a correos registrados por el equipo de accesos. Además:

- Solo un caso nuevo manda aviso de recibido. Insistir con la misma cédula y motivo no manda otro.
- Tope de `HELPDESK_MAIL_PER_ADDRESS` (3) avisos de recibido a un mismo usuario en 24 horas, entre todos los motivos. Pasado el tope el caso llega igual, sin aviso, y su aviso de cierre tampoco sale.
- El correo no copia lo que escribió la persona: lleva el nombre registrado, el motivo de la lista, los 3 últimos dígitos del celular que dejó y datos del caso. Sigue valiendo el límite por dirección IP y el tope diario del formulario.

## Recuperar la contraseña

En la pantalla de ingreso, el enlace **¿Olvidaste tu contraseña o estás bloqueado?** deja que cada persona cree su contraseña nueva sin esperar a la mesa de ayuda. También quita el bloqueo por intentos fallidos.

1. Pide **solo la cédula**. La respuesta es siempre la misma, exista o no la cédula y tenga o no correo: "Si la cédula tiene un correo registrado, te llegará un enlace…". El trabajo que depende de la cuenta se hace después de responder, así que tampoco tarda distinto. Nadie puede usarla para adivinar usuarios.
2. Al correo registrado del usuario (el que puso el equipo de accesos en **Usuarios**) llega un **enlace de un solo uso que vence en 15 minutos**. En la base solo se guarda la huella (hash) del token; el token completo solo existe en ese correo. Pedir otro enlace anula el anterior, y usarlo lo gasta.
3. Con el enlace (`/restablecer`), la persona escribe su contraseña nueva, **con las mismas reglas de siempre**. El token viaja en el fragmento de la dirección, que el navegador no envía al servidor ni a otros sitios, y la pantalla lo quita de la barra en cuanto lo lee.
4. Al cambiarla **se cierran todas sus sesiones abiertas** y se quita el bloqueo si lo tenía. La pantalla lo confirma y el cambio queda en la auditoría; no se envía un correo de confirmación, así que **cada recuperación gasta un solo correo**: el del enlace.

**Si la cédula no tiene correo registrado** (o la cuenta está desactivada) no se envía nada. El mensaje, que es el mismo para todos, invita a escribir a la [Mesa de ayuda](#mesa-de-ayuda), cuyo botón queda en la misma pantalla.

**Límites.**

- `PASSWORD_RESET_PER_HOUR` (3) solicitudes por cédula por hora y `PASSWORD_RESET_IP_PER_HOUR` (20) por dirección IP por hora. Pasado el límite la respuesta no cambia: simplemente no sale otro correo. Se cuentan en la base, así que valen igual con varias copias del servicio. Una sede completa sale a internet por una sola dirección: sube el de la IP si su gente llega al tope.
- `PASSWORD_RESET_ATTEMPTS_PER_MINUTE` (20) intentos de usar un enlace por dirección IP por minuto.
- `PASSWORD_RESET_REQUESTS_PER_MINUTE` (10) solicitudes de enlace por dirección IP por minuto, por copia. Se cuenta en memoria y responde `429` antes de consultar la base, para que nadie ocupe las conexiones del ingreso ni llene la auditoría repitiendo la llamada.
- `PASSWORD_RESET_MINUTES` (15) es la vigencia del enlace.
- La misma verificación anti-bot del ingreso (Turnstile), si está activa, y solo se acepta el envío desde la propia interfaz.

**Auditoría.** Cada paso queda en `password_reset_audit`, con fecha, dirección IP y resultado: solicitud, límite alcanzado, enlace enviado o envío fallido, cédula sin usuario, sin correo o inactiva, enlace inválido, verificación fallida, contraseña cambiada y cuenta desbloqueada. La cédula de una solicitud se guarda como huella, no en claro.

**Correos.** Usan la misma plataforma (Resend) y la misma plantilla de la mesa de ayuda, con `RESEND_API_KEY`, `MAIL_FROM` y `APP_PUBLIC_URL`. Sin `RESEND_API_KEY` o sin `APP_PUBLIC_URL` no se envía ningún enlace (queda en la auditoría como envío fallido) y la pantalla responde igual: en ese caso la recuperación la sigue atendiendo la mesa de ayuda.

## Datos personales, cookies y avisos legales

La plataforma guarda datos personales de clientes (nombre, documento, teléfonos) y del personal (cédula, nombre, correo, actividad). En Colombia eso lo rigen la Ley 1581 de 2012 y el Decreto 1377 de 2013 (compilado en el Decreto 1074 de 2015); no hay una ley específica de cookies, así que estas se tratan dentro de la misma política.

**Qué trae la plataforma.** Tres páginas públicas, enlazadas desde la pantalla de ingreso y desde el menú del usuario:

| Página | Contenido |
| --- | --- |
| `/legal/privacidad` | Quién responde por los datos, qué se guarda y para qué, derechos del titular, cómo ejercerlos y en qué plazos (consultas: 10 días hábiles; reclamos: 15), dónde están los datos, cómo se protegen y vigencia. |
| `/legal/cookies` | Lo único que se guarda en el navegador: la cookie de sesión `tt_refresh` (técnica, `HttpOnly`, `Secure`, `SameSite=Strict`) y la ruta de inicio en `localStorage` (`tt:inicio`, sin datos personales). Explica la verificación anti-bot de Cloudflare cuando está activa. |
| `/legal/terminos` | Condiciones de uso para el personal: cuenta personal, confidencialidad de los datos de clientes, registro de la actividad y consecuencias del mal uso. |

En el ingreso hay además un aviso fijo: la plataforma solo usa una cookie técnica para la sesión. **No hay un panel para aceptar o rechazar cookies porque no hay cookies opcionales**: ni analítica, ni publicidad, ni redes sociales, ni peticiones a terceros (salvo Cloudflare Turnstile si se activa). Si algún día se agrega analítica, antes hay que pedir consentimiento.

**Qué tiene que poner la empresa.** La política debe identificar al responsable (artículo 13 del Decreto 1377). Esos datos no están en el repositorio: se configuran con `VITE_LEGAL_RAZON_SOCIAL`, `VITE_LEGAL_NIT`, `VITE_LEGAL_DOMICILIO`, `VITE_LEGAL_DIRECCION`, `VITE_LEGAL_CORREO`, `VITE_LEGAL_TELEFONO`, `VITE_LEGAL_AREA`, `VITE_LEGAL_VIGENCIA` y, si la empresa ya tiene una política publicada, `VITE_LEGAL_POLITICA_URL`. En DigitalOcean van en el sitio estático `frontend-ui` como variables de compilación (están comentadas en `.do/app.yaml`); con Docker, en `.env` como `LEGAL_*`. También se pueden inyectar sin recompilar con `window.__APP_CONFIG__ = { legal: { razonSocial: '…', … } }`. **Mientras falten la razón social, el domicilio, la dirección, el correo y el teléfono, la página muestra un aviso de "datos del responsable pendientes de publicar".**

Los textos están en `frontend-ui/src/pages/Legal.tsx`. Describen lo que hace el código (qué datos, qué cookie, qué proveedores): si eso cambia, hay que cambiarlos. Son una base de trabajo, **no reemplazan la revisión de un abogado**. Lo que el código no puede resolver está en [Pendientes y límites conocidos](#pendientes-y-límites-conocidos).

## Reglas de negocio

- **Motivo de escalamiento:** al registrar una solicitud la tienda elige por qué la escala al Call Center. Es obligatorio y sale de un catálogo en la base (`MOTIVO_ESCALAMIENTO`, se administra en **Catálogos**). Con "Otro motivo" aparece el campo obligatorio "¿Cuál otro motivo?" (máximo 200 caracteres, texto normalizado); con cualquier otro motivo ese texto no se guarda. El motivo se ve en Gestión, en Búsqueda, en el detalle y en el historial de la solicitud, y en Informes hay una distribución por motivo y un filtro por motivo. Las solicitudes anteriores al cambio quedan sin motivo.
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
- **Datos ocultos:** en Búsqueda, en la cola y en las solicitudes por retomar, la cédula y los teléfonos solo muestran los últimos 3 dígitos (`******789`) y el nombre sale parcial, para todos los roles. Se puede buscar por la cédula o el teléfono completos y el resultado sale oculto igual. El estado y las observaciones de la gestión se ven completos. El Asesor Call Center ve los datos completos únicamente de la solicitud que tiene tomada. El ocultamiento se hace en el servidor: los datos completos no viajan al navegador de quien no debe verlos.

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
| `1000000002` | Líder |
| `1000000010` | Back de Accesos |
| `1000000003` | Supervisor Call, Emtelco, operación Tigo |
| `1000000009` | Supervisor Call, ABAI, operación Coltel |
| `1000000011` | Supervisor Call de la entidad general (Tigo), operación Tigo: ve todas las entidades |
| `1000000004` | Supervisor Tienda (Bogota, regional Bogota) |
| `1000000005` | Asesor Call Center, ABAI, operación Coltel |
| `1000000006` | Asesor Call Center, Emtelco, operación Tigo |
| `1000000007` | Asesor Tienda (Bogota, regional Bogota) |
| `1000000008` | Asesor Tienda (Medellin, regional Norte) |

Son cédulas inventadas, solo para desarrollo.

Todos los usuarios de prueba entran solo con su cédula y su contraseña.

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
export DATA_ENCRYPTION_KEY="c29sby1kZXNhcnJvbGxvLWxvY2FsLTAwMDAwMDAwMDA="   # solo desarrollo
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

# Por fuera, contra la plataforma levantada (nunca contra la operación real):
# la API como la llamaría un atacante y la interfaz en un navegador real
cd tests && npm run api
cd tests && npm ci && npx playwright install chromium && npm run navegador
```

Las pruebas de integración lanzan 20 asesores a la vez contra la cola y comprueban que nadie recibe una solicitud repetida, que se respeta el orden FIFO y que una solicitud abandonada vuelve a su lugar. También hay pruebas por rol de la matriz de permisos (incluidas las casillas fijas y el historial), del alcance por entidad y por regional (que ningún rol puede ver, buscar, tomar, retomar ni crear fuera del suyo, y que la cola y los filtros usan sus índices), de los datos ocultos, del cifrado de lo que ya existía, del bloqueo de intentos de ingreso y de los límites de envío. GitHub Actions ejecuta todo en cada pull request y además levanta la plataforma completa con Docker Compose.

En producción los servicios llegan a la base por un pool de conexiones en modo transacción (PgBouncer), que no admite funciones de sesión. Por eso GitHub Actions repite las pruebas de integración de los cuatro servicios a través de un PgBouncer real.

**Pruebas por fuera.** `tests/api` (77 pruebas) llama a la API con cada rol y comprueba, entre otras cosas, que Asesor Tienda y Supervisor Tienda nunca gestionan ni cambian estados, que solo el Administrador, el Líder y el Back de Accesos administran usuarios, que los catálogos solo los administra el Líder, que nadie ve datos de otra entidad u otra regional, que un token deja de servir al cerrar la sesión, y que la inyección SQL y el texto malicioso no pasan. `tests/navegador` (43 pruebas) abre cada pantalla en un navegador real, en escritorio y en celular, y comprueba que todos los roles ingresan en un solo paso, con cédula y contraseña. GitHub Actions las corre contra la plataforma levantada con Docker Compose. `tests/medicion` mide el tiempo de cada endpoint y de cada pantalla y la memoria de la pestaña en un turno completo. Ver [tests/README.md](tests/README.md).

**Prueba de carga.** `services/loadtest` simula asesores de tienda, asesores de call y supervisores conectados a la vez, y mide tiempos y fallos. Se corre desde un computador o, sin instalar nada, desde la pestaña Actions de GitHub. Nunca con la plataforma en operación. Ver [services/loadtest/README.md](services/loadtest/README.md).

## Despliegue en DigitalOcean

Toda la plataforma corre en DigitalOcean. **La guía paso a paso, pensada para seguirla desde el panel sin usar la terminal, está en [docs/DIGITALOCEAN.md](docs/DIGITALOCEAN.md).** Este es el resumen.

| Pieza | Copias | Tamaño | Costo al mes |
| --- | --- | --- | --- |
| Cada uno de los 4 servicios | 2 | 1 procesador compartido, 1 GB (`apps-s-1vcpu-1gb`) | 24 USD por servicio |
| Interfaz | Sitio estático | | Sin costo |
| PostgreSQL gestionado, versión 16 | 1 nodo | 2 procesadores, 4 GB | 61 USD |
| **Total aproximado** | | | **157 USD** |

1. **Base de datos.** Se crea en el panel (**Databases**) con el nombre `tipificador-db`, en el mismo centro de datos de la app (NYC1), junto con un pool de conexiones llamado `poolapp` en modo transacción.
2. **Esquema.** Con un cliente SQL (por ejemplo DBeaver) conectado directo a la base, se ejecutan `database/schema.sql` y `database/seed_catalogs.sql`. **No ejecutes `seed_dev_users.sql`**: son usuarios de prueba con contraseña conocida.
3. **Aplicación.** `.do/app.yaml` describe los servicios, sus copias, las comprobaciones de salud, los avisos y la conexión a la base. Se pega en **Settings > App Spec > Edit** (o `doctl apps create --spec .do/app.yaml` para una app nueva) y se llenan estos valores en el panel, nunca en el repositorio:

   | Variable | Dónde | Valor |
   | --- | --- | --- |
   | `JWT_SECRET` | Nivel de app | Genera una con `openssl rand -base64 48` |
   | `DATA_ENCRYPTION_KEY` | Nivel de app | Llave de cifrado de la cédula y los teléfonos de los clientes y del correo de los usuarios. Genera una con `openssl rand -base64 32` y **guarda una copia en un lugar seguro** |
   | `BOOTSTRAP_ADMIN_USERNAME` | `gateway-auth-service` | Cédula del primer Administrador, solo números |
   | `BOOTSTRAP_ADMIN_PASSWORD` | `gateway-auth-service` | Contraseña temporal del primer Administrador (8 o más caracteres, con letras y números) |

   `DATABASE_URL` no se escribe a mano: el valor `${db.poolapp.DATABASE_URL}` le pide a App Platform la cadena de conexión del pool, y al conectar la base así la app queda sola entre las fuentes de confianza de la base.

El despliegue falla a propósito mientras esas variables tengan el texto `REEMPLAZAR_EN_DIGITALOCEAN`: los servicios no arrancan con una llave corta ni con una base inválida, y App Platform deja corriendo la versión anterior.

**Guardar el App Spec reemplaza toda la configuración.** En una app que ya existe, copia primero el bloque `domains:` y las variables cifradas (`EV[...]`) de la configuración anterior; lo que no esté en el archivo nuevo se pierde.

**Llave de cifrado.** Si `DATA_ENCRYPTION_KEY` se pierde, la cédula y los teléfonos ya guardados no se pueden recuperar, tampoco los de un respaldo. No la cambies después de salir en vivo: la plataforma no tiene rotación de llave.

**Verificación anti-bot (opcional).** En el panel de Cloudflare, sección **Turnstile**, crea un widget para el dominio de la app. Agrega en `gateway-auth-service` las variables `TURNSTILE_SITE_KEY` (pública) y `TURNSTILE_SECRET_KEY` (cifrada). Con las dos definidas, el ingreso exige la verificación; sin ellas, no la pide. Deben ir las dos o ninguna.

**HTTPS.** App Platform entrega el certificado y redirige `http` a `https` en el borde. Con `COOKIE_SECURE=true` el gateway agrega la cabecera HSTS y la cookie de sesión solo viaja por HTTPS. Con `DB_REQUIRE_TLS=true` la conexión con la base siempre va cifrada: si `DATABASE_URL` no lo pide, los servicios lo fuerzan y dejan un aviso en el registro.

**Salud de cada copia.** Cada servicio responde dos comprobaciones. `/healthz` consulta la base: mientras falle, App Platform no le envía tráfico a esa copia. `/livez` no toca la base: si deja de responder, App Platform reinicia la copia. Así una caída de la base no reinicia los servicios, que se reconectan solos cuando vuelve.

**Respaldos.** DigitalOcean guarda un respaldo diario y permite volver a cualquier momento de los últimos 7 días. La guía explica además cómo sacar una copia semanal fuera de DigitalOcean.

### Primer ingreso

1. Entra con la cédula que pusiste en `BOOTSTRAP_ADMIN_USERNAME` y la contraseña temporal. La plataforma te obliga a cambiar la contraseña en ese primer ingreso. Esa variable debe ser una cédula (solo números): con otro valor el servicio no arranca mientras no exista un Administrador.
2. Crea al Líder y al usuario Back de Accesos. Ellos crean a los supervisores y a los asesores con las solicitudes que lleguen por el formato de accesos. Ambos también enrolan su celular en su primer ingreso.
3. Cuando el Administrador ya exista puedes borrar `BOOTSTRAP_ADMIN_PASSWORD` en DigitalOcean; solo se usa si no hay ningún Administrador.

### Actualizar la versión

Cada cambio fusionado en `main` se despliega solo. Los servicios ajustan la base al arrancar (tablas de permisos, entidad por usuario y columnas de cifrado); no hay que ejecutar SQL a mano. `.do/app.yaml` solo se usa cuando se pega en el panel: si una versión trae variables nuevas, agrégalas en **Settings** antes de fusionarla.

**Si la base viene de una versión con verificación en dos pasos** (el código del celular para el Administrador, el Líder y el Back de Accesos):

1. No hay SQL manual. La verificación en dos pasos se retiró: desde esta versión todos los roles ingresan solo con su cédula y su contraseña. Desaparecen la pantalla del código, el QR, los códigos de respaldo, la pestaña **Usuarios > Verificación en dos pasos** y el botón de reiniciarla en la mesa de ayuda.
2. **No se borra ningún dato.** Las columnas `mfa_*` de `users` y las tablas `mfa_role_settings`, `mfa_exclusions`, `mfa_backup_codes` y `mfa_audit` quedan en la base con todo su contenido, como archivo: la aplicación ya no las lee ni las escribe. Al arrancar, `gateway-auth-service` solo les deja una nota (`COMMENT`) que dice que están retiradas. Los usuarios, sus contraseñas y sus sesiones no cambian. Una base nueva ya no crea esas tablas ni columnas.
3. Borra de **Settings** las variables `MFA_ISSUER` y `MFA_CHALLENGE_MINUTES` de `gateway-auth-service`: ya no se leen (dejarlas no hace daño).
4. Avisa al Administrador, a los Líderes y al Back de Accesos: ya no necesitan la app del celular para entrar. Durante los minutos del despliegue, si la pantalla les dice que la plataforma se está actualizando, basta esperar un minuto e intentar de nuevo.
5. Los casos de la mesa de ayuda que ya existían con el motivo "Problema con el código de dos pasos" se siguen viendo y cerrando; el formulario ya no ofrece ese motivo.
6. Para volver a la versión anterior basta desplegarla: como nada se borró, cada quien sigue con el celular que tenía enrolado.
7. Cuando ya no se vaya a volver atrás (por ejemplo, un mes después), conviene borrar ese archivo con `database/eliminar_datos_dos_pasos.sql`, a mano y conectado directo a la base. **Ese archivo sí borra datos** (los secretos, los códigos de respaldo, la configuración y el historial de la verificación) y no tiene vuelta atrás; no toca usuarios ni contraseñas.

La misma versión que retira los dos pasos trae además:

- **Índices nuevos** para la cola, el resumen por agente y los informes. Se crean solos al arrancar y reemplazan a los dos índices de fecha que había. Mientras se crean no se puede registrar ni gestionar: con el volumen de hoy es instantáneo; medido con 1 millón de solicitudes y 5 millones de registros de historial tardó 3 segundos en total. Para volver a la versión anterior no hay que quitarlos.
- **`PASSWORD_RESET_REQUESTS_PER_MINUTE`** (10), opcional, solo de `gateway-auth-service`: tope por dirección IP al pedir el enlace de contraseña.
- **Páginas legales.** Configura las variables `VITE_LEGAL_*` del sitio `frontend-ui`; ver [Datos personales, cookies y avisos legales](#datos-personales-cookies-y-avisos-legales).

**Si la base viene de una versión anterior a la primera toma en la solicitud** (la que aceleró Informes):

1. No hay SQL manual ni variables nuevas. Al arrancar, `leads-queue-service` y `search-reporting-service` agregan a las solicitudes la columna `primera_toma_at`, crean el disparador que la mantiene y, una sola vez, la llenan con la primera toma que ya está en el historial. Los números de Informes son los mismos de antes.
2. Ese llenado bloquea la tabla de solicitudes mientras dura: cerca de 12 segundos por cada 200 000 solicitudes ya tomadas, medido en local. Con pocos miles es instantáneo. Si la base ya es grande, fusiona en un horario tranquilo.
3. Para volver a la versión anterior basta desplegarla: ignora la columna y sigue calculando desde el historial. Solo si además quieres quitar la columna, ejecuta después `database/revertir_primera_toma.sql`. No borra información: la fecha es una copia de lo que ya está en el historial.

**Si la base viene de una versión anterior al motivo de escalamiento, las entidades de Call Center y la recuperación de contraseña:**

1. No hay SQL manual. Al arrancar, los servicios crean los catálogos `MOTIVO_ESCALAMIENTO` y `ENTIDAD` con sus valores, las columnas y los índices nuevos, y las tablas `password_resets` y `password_reset_audit`. Los pasos son idempotentes: se pueden repetir sin daño.
2. Los Asesores Call y Supervisores Call que ya existían quedan en **ABAI**, una sola vez. Después de desplegar, pasa a Emtelco (o a Tigo, la entidad general, si es un Supervisor Call que debe ver todo) a quienes corresponda, en **Usuarios > Editar**.
3. El Supervisor Call recibe el módulo Usuarios, una sola vez, para crear y consultar asesores de su entidad. Si no lo quieres, el Administrador lo desmarca en **Usuarios > Roles y permisos**.
4. Variables nuevas, todas opcionales y solo de `gateway-auth-service`: `PASSWORD_RESET_MINUTES` (15), `PASSWORD_RESET_PER_HOUR` (3), `PASSWORD_RESET_IP_PER_HOUR` (20) y `PASSWORD_RESET_ATTEMPTS_PER_MINUTE` (20). Para que salgan los enlaces deben estar `RESEND_API_KEY` y `APP_PUBLIC_URL`, las mismas de los avisos de la mesa de ayuda.
5. Las solicitudes anteriores quedan sin motivo de escalamiento y, si están pendientes, en la cola compartida. Las que ya estaban en gestión o cerradas quedan con la entidad del asesor que las tiene o las cerró.
6. Para volver a la versión anterior basta desplegarla: ignora las columnas y tablas nuevas, y no hay que tocar la base. Solo si además quieres quitar esos cambios de la base, ejecuta después `database/revertir_motivo_autogestion_entidades.sql`. **Ese archivo borra datos** (los motivos registrados, la entidad de cada usuario y gestión, y la auditoría de contraseñas): léelo antes. Se puede ejecutar más de una vez, y al final muestra una verificación que debe dar cero en sus cuatro filas.

**Si la base viene de una versión anterior al alcance por entidad y regional** (no aplica a una base recién creada), antes de desplegar esa versión:

1. Ejecuta `database/usuarios_en_mixto.sql` en la base de producción. Solo lista: no cambia nada.
2. Reasigna a Tigo o a Coltel a cada Asesor Call Center y Supervisor Call activo que aparezca en la consulta 3, con las plantillas del mismo archivo. Con Mixto desactivado, quien siga sin entidad no verá solicitudes al entrar.
3. Revisa que cada Supervisor Tienda y cada Asesor Tienda tenga tienda, y que cada tienda del catálogo tenga su regional (**Catálogos**): la regional del usuario es la de su tienda.
4. No hay variables nuevas obligatorias. `ENTIDAD_MIXTO_ENABLED` vale `false` si no existe. `REPORT_SCOPE_SUPERVISOR_TIENDA` ahora acepta `REGIONAL` (por defecto) o `TIENDA`; el valor anterior `ALL` se trata como `REGIONAL`.
5. Fusiona. Al arrancar, los servicios crean el índice `solicitudes_abiertas_regional_idx` y le dan el módulo Usuarios al Supervisor Tienda una sola vez, salvo que el Administrador ya hubiera cambiado esa casilla.

**Si la base viene de una versión anterior al control de accesos centralizado** (los supervisores creaban a sus asesores):

1. No hay SQL manual ni variables nuevas. Al arrancar, `gateway-auth-service` agrega el rol `BACK` a los roles que admite la base. No cambia usuarios, contraseñas ni la matriz de permisos.
2. Avisa antes a los supervisores: al desplegar dejan de ver el módulo Usuarios y ya no crean asesores ni restablecen contraseñas. Desde ese momento todo se pide con el formato de solicitud de accesos.
3. Después de desplegar, el Administrador crea al usuario (o los usuarios) **Back de Accesos** en **Usuarios**. Mientras no exista, las solicitudes las atienden el Administrador y el Líder.
4. Para volver a la versión anterior: desactiva primero a los usuarios Back de Accesos (la versión anterior no conoce el rol y los dejaría sin módulos) y despliega la versión anterior. No hay SQL que revertir: las casillas de Usuarios de los supervisores siguen guardadas en `role_permissions` como estaban y la versión anterior las vuelve a usar.

**Si la base viene de una versión anterior al rol Líder** (rol Coordinador):

1. No hay SQL manual. Al arrancar, los servicios cambian en una sola transacción el rol `COORDINADOR` por `LIDER` en los usuarios, en sus permisos (incluidos los que el Administrador haya cambiado) y en el historial de permisos. Los usuarios, sus contraseñas y sus permisos quedan iguales.
2. `gateway-auth-service` ahora usa `DATA_ENCRYPTION_KEY`. En DigitalOcean ya está a nivel de app, así que no hay que agregarla; en otro entorno, dásela al gateway con el mismo valor que la cola y la búsqueda.
3. Mientras App Platform cambia las copias viejas por las nuevas (un par de minutos), un Líder que esté dentro puede tener que volver a entrar. Hazlo en un horario tranquilo. Al terminar, las sesiones que sigan abiertas funcionan: un token con el rol anterior se acepta como Líder.
4. Para volver a la versión anterior: despliega la versión anterior y, apenas termine, ejecuta `database/revertir_rol_lider.sql`, que devuelve el rol a `COORDINADOR`. No borra nada.

## Operación diaria

**Ajustar catálogos.** Solo el Líder y el Administrador lo hacen desde el módulo **Catálogos**; el cambio aplica de inmediato. También se puede por SQL:

```sql
-- Nuevo resultado que cierra la gestión
INSERT INTO catalog_items (catalog_type, code, label, sort_order, estado_resultante)
VALUES ('RESULTADO_GESTION', 'CANCELADO_PARCIAL', 'Cancelacion parcial', 70, 'GESTIONADO');

-- Quitar un valor de los formularios sin borrar el historial
UPDATE catalog_items SET is_active = FALSE
 WHERE catalog_type = 'MOTIVO_CANCELACION' AND code = 'OTRO';
```

Los resultados y motivos incluidos son **simulados**. Reemplázalos cuando el cliente entregue la lista final. Los cambios hechos por SQL tardan hasta 30 segundos en verse por la caché de catálogos.

**Exigir la verificación a otro rol.** En la misma pantalla, enciende el interruptor del rol. Para dejar por fuera a una persona puntual, búscala y pulsa **Excluir**.

**Cambiar el rol de un usuario.** El Administrador entra a **Usuarios**, pulsa **Editar** en el usuario y elige el rol nuevo. Si pasa a un rol de tienda, la pantalla pide la regional y la tienda; si pasa a uno de Call Center, la entidad y la operación. Al guardar se cierran las sesiones de la persona: vuelve a ingresar con la misma contraseña y ve los módulos del rol nuevo. Las gestiones que tuviera abiertas vuelven a la cola: la que estaba en curso recupera su lugar y las que tenía por retomar las asume otro asesor desde **Búsqueda**. El Líder y el Back de Accesos no ven el selector de rol.

**Cambiar permisos de un rol.** El Administrador entra a **Usuarios > Roles y permisos**, marca o desmarca las casillas y guarda. La pantalla muestra los cambios antes de confirmarlos y el historial queda al final de la misma página.

**Apoyar una cola represada.** En **Informes**, la tarjeta "Cola por entidad" muestra cuánto hay pendiente en cada operación. Para mover asesores, el Líder (o el Back de Accesos, con la solicitud del Líder) entra a **Usuarios**, edita al asesor y le cambia la entidad. Aplica de inmediato.

**Informes del Supervisor Tienda.** Ve las tiendas de su regional. Para limitarlo solo a su tienda, pon `REPORT_SCOPE_SUPERVISOR_TIENDA=TIENDA` en `search-reporting-service`.

**Reactivar Mixto.** Pon `ENTIDAD_MIXTO_ENABLED=true` en `gateway-auth-service`, `leads-queue-service` y `search-reporting-service`. Mixto vuelve a aparecer en **Usuarios** y los usuarios de Call Center sin entidad vuelven a atender todas las operaciones.

**Logo.** Reemplaza `frontend-ui/public/logo.png`, o define `VITE_LOGO_URL` con otra ruta, URL o data URI. También se puede inyectar sin recompilar definiendo `window.__APP_CONFIG__ = { logoUrl: '…' }` antes de cargar la app. El logo se descarga una vez y se reutiliza en memoria; en el encabezado azul se muestra en blanco.

**Tiempos de sesión y de abandono.** `SESSION_IDLE_MINUTES`, `SESSION_MAX_MINUTES`, `LOGIN_MAX_ATTEMPTS`, `LOGIN_LOCK_MINUTES` y `LEAD_ABANDON_MINUTES`. Todas las variables están explicadas en `.env.example`.

**Límites contra bots.** `LOGIN_RATE_PER_MINUTE`, `LOGIN_IP_MAX_FAILURES` y `LOGIN_IP_BLOCK_MINUTES` para el ingreso; `FORM_RATE_PER_MINUTE` y `FORM_LOOKUP_RATE_PER_MINUTE` para el formulario; `SEARCH_RATE_PER_MINUTE` y `SEARCH_DETAIL_RATE_PER_MINUTE` para la búsqueda. Los valores por defecto están pensados para una persona trabajando rápido; súbelos solo si alguien legítimo llega al tope. Los límites del ingreso cuentan por dirección IP: si toda una sede sale a internet por la misma dirección, los intentos de todos suman. Con muchas personas entrando a la vez (un cambio de turno), sube `LOGIN_RATE_PER_MINUTE` y `LOGIN_IP_MAX_FAILURES`; en `.do/app.yaml` el primero ya va en 120.

**Turno de ingreso.** Comprobar una contraseña ocupa el procesador cerca de un cuarto de segundo. Para que un pico de ingresos no frene al resto de la plataforma, cada copia de `gateway-auth-service` comprueba pocas contraseñas a la vez (`LOGIN_CONCURRENCY`, 1 por defecto) y las demás esperan su turno hasta 12 segundos. Quien no alcanza recibe el aviso "Hay muchas personas ingresando en este momento" y puede reintentar en unos segundos; no cuenta como intento fallido. Súbelo solo si el servicio pasa a tener más procesadores.

## Capacidad y escalamiento

La meta es atender 200 usuarios conectados y 10 solicitudes por segundo, con cerca de 8000 solicitudes al día, sin que la plataforma se caiga.

- **Backend.** Cada servicio en Go usa pocos megabytes de memoria y no guarda estado, así que escala agregando copias. En producción hay dos de cada uno: si una falla o se reinicia en un despliegue, la otra sigue atendiendo.
- **Base de datos.** Las consultas frecuentes usan índices y las lecturas repetidas se sirven desde cachés cortas (cola 3 s, resumen por agente 15 s y catálogos 30 s). Cuando varias personas piden lo mismo a la vez, la consulta corre una sola vez y todas reciben esa respuesta. Los informes no recorren el histórico completo ni se calculan en cada clic: cada alcance y rango se sirve de una copia en memoria que el servicio recalcula solo, en segundo plano, cada `REPORT_CACHE_SECONDS` (60 en producción) mientras alguien la consulte.
- **Lo que no cambió no viaja.** La cola, "mis gestiones", el resumen por agente, los informes y los catálogos responden `304` sin cuerpo cuando no hay nada nuevo, y la interfaz no vuelve a pintar. En un turno de 8 horas un asesor descarga cerca de 2,8 MB en refrescos, en vez de 13 MB.
- **Interfaz.** Se sirve completa desde la plataforma, sin pedir nada a terceros: solo los componentes de Semantic UI que se usan y la fuente empaquetada. Las pantallas de supervisión (Informes, Usuarios y Catálogos) se descargan aparte, así que el ingreso y los asesores no las bajan. Las tablas largas pintan 100 filas y el resto bajo pedido.
- **Conexiones.** Cada copia abre como máximo `DB_MAX_CONNS` conexiones contra el pool en modo transacción (5 en ingreso, 4 en catálogos, 10 en cola y 6 en búsqueda). El pool reparte 50 de las 97 conexiones que da la base de 4 GB.
- **Disco.** Medido con 400 000 solicitudes de prueba: cada solicitud ocupa cerca de 2 KB con su historial y sus índices. Con 8000 diarias son unos 17 MB por día, cerca de 6 GB al año.

**Medición.** En una réplica local de esta arquitectura, 200 usuarios y 10 registros por segundo durante 3 minutos dieron 0 fallos y respuestas por debajo de 25 ms en el 99 % de las peticiones; con el cuádruple de carga (800 usuarios y 40 registros por segundo) tampoco hubo fallos. La base reiniciada en plena prueba causó unos 15 segundos de errores y la plataforma se recuperó sola. Los detalles y la forma de repetir la prueba contra el despliegue real están en [services/loadtest/README.md](services/loadtest/README.md).

**Con 100 veces el volumen.** En diciembre de 2026 se midió con 200 000 solicitudes y un millón de registros de historial: ningún endpoint ni pantalla pasó de 300 ms, la prueba de 200 usuarios terminó sin fallos, hubo 7 951 tomas sin una sola colisión y la memoria de los servicios y de la pestaña se mantuvo estable. Las tablas de antes y después están en [docs/AUDITORIA_RENDIMIENTO_SEGURIDAD.md](docs/AUDITORIA_RENDIMIENTO_SEGURIDAD.md). El 17 de diciembre se repitió la medición después del tablero visual de Informes, las entidades de Call Center y la mesa de ayuda: calcular Informes a 30 días había subido a entre 1,6 y 2,3 segundos y volvió a quedar entre 0,35 y 0,5 (quien consulta lo recibe de memoria en milisegundos), y la prueba de 200 usuarios volvió a pasar sin fallos.

**Con toda la operación conectada.** El 21 de diciembre se midió con 1.480 usuarios a la vez y 1 millón de solicitudes: unas 4.200 gestiones por hora al ritmo normal y 9.100 en el pico, sin fallos, con la base por debajo del 25 % de uso. Lo primero que se llena es el ingreso, si todos entran en menos de 5 minutos. Las tablas están en [docs/INFORME_SEGURIDAD_RENDIMIENTO.md](docs/INFORME_SEGURIDAD_RENDIMIENTO.md).

Para crecer: más copias del servicio que lo necesite (`instance_count` en el App Spec, 12 USD por copia), empezando por `leads-queue-service` y `gateway-auth-service`, por el que pasan todas las peticiones. El escalado automático queda preparado y comentado en `.do/app.yaml`; exige copias de procesador dedicado. La base Standard llega hasta 4 GB; el paso siguiente, igual que el nodo en espera, exige la edición Advanced. Ver [docs/DIGITALOCEAN.md](docs/DIGITALOCEAN.md#cómo-crecer-cuando-haga-falta).

## Seguridad

- Contraseñas con bcrypt (costo 12). Las contraseñas temporales se muestran una sola vez y nunca se guardan en claro.
- Token de acceso de 10 minutos que vive solo en la memoria del navegador. La sesión se renueva con una cookie `HttpOnly`, `Secure` y `SameSite=Strict` que JavaScript no puede leer.
- Cierre de sesión a los 30 minutos de inactividad y tope de 8 horas por sesión. Desactivar un usuario o restablecer su contraseña cierra sus sesiones.
- **Un token no sobrevive a su sesión:** al cerrar sesión, desactivar a un usuario, cambiarle el rol o restablecer su contraseña, el token que tenía deja de servir de inmediato en el ingreso y en máximo 10 segundos en los demás servicios (`SESSION_CHECK_SECONDS`), aunque le quedaran minutos de vigencia.
- **El ingreso no revela quién tiene cuenta:** una cédula que no existe responde igual que una que sí, incluido el bloqueo tras los intentos fallidos. Los registros de los servicios identifican a las personas por su id interno, no por la cédula.
- **Cabeceras de seguridad** en toda respuesta de la API (`nosniff`, `X-Frame-Options: DENY`, política de contenido que no permite cargar nada ni mostrarse en un marco, `Cross-Origin-Resource-Policy`). La interfaz no pide nada a terceros y se niega a mostrarse dentro de un marco de otra página.
- **Ingreso protegido contra bots:** bloqueo de la cuenta 15 minutos tras 5 intentos fallidos; límite de intentos por minuto por dirección IP (20 por defecto, 120 por copia en producción); bloqueo de 15 minutos de la dirección IP que acumule 100 fallos en 15 minutos aunque pruebe con cédulas distintas; y verificación anti-bot con Cloudflare Turnstile cuando se configuran sus llaves.
- **Límite de envíos:** cada usuario puede registrar hasta 10 solicitudes por minuto en el formulario y hacer hasta 30 búsquedas por minuto. Al pasarse recibe `429` y un aviso para esperar.
- **Recuperación de contraseña sin abrir huecos en el ingreso:** pedir el enlace responde siempre lo mismo, exista o no la cédula; el enlace es de un solo uso, vence en 15 minutos y en la base solo queda su huella; cierra todas las sesiones al cambiar la contraseña; con límites por cédula y por dirección IP, y auditoría de cada paso. Ver [Recuperar la contraseña](#recuperar-la-contraseña).
- **Alcance por entidad de Call Center en el servidor:** un aliado (ABAI, Emtelco) no ve ni toca gestiones, agentes, informes ni usuarios de otro, aunque cambie la dirección o llame a la API directamente. Ver [Entidades de Call Center](#entidades-de-call-center).
- **Mesa de ayuda sin abrir huecos en el ingreso:** el formulario público solo guarda un caso. No dice si una cédula tiene cuenta, no cambia ninguna cuenta y tiene límite de envíos por dirección IP, tope diario y un solo caso abierto por persona y motivo. Ver [Mesa de ayuda](#mesa-de-ayuda).
- **Permisos validados en el servidor:** cada servicio consulta la matriz de Roles y permisos en cada petición. Quitarle un módulo a un rol lo bloquea también para quien llame a la API directamente.
- **Datos ocultos según el caso:** la cédula y los teléfonos salen del servidor ya ocultos (solo los últimos 3 dígitos) en Búsqueda, en la cola y en los listados, para todos los roles. Solo el asesor que tiene tomada una solicitud recibe sus datos completos.
- **Cifrado en la base de datos:** la cédula y los teléfonos (contacto 1, contacto 2 y número del QR) se guardan cifrados con AES-256-GCM. Para buscar y evitar duplicados se guarda aparte una huella HMAC que no permite reconstruir el dato. Quien obtenga una copia de la base sin la llave `DATA_ENCRYPTION_KEY` no puede leerlos. El nombre del cliente no se cifra, para poder buscar por nombre. El correo de los usuarios y el celular de los casos de la mesa de ayuda también van cifrados.
- **Todo el tráfico por HTTPS:** certificado y redirección en el borde de App Platform, cabecera HSTS, cookie `Secure` y conexión cifrada con la base de datos (forzada con `DB_REQUIRE_TLS=true`). La base solo acepta conexiones de la app y de las direcciones autorizadas (fuentes de confianza).
- Cambio de contraseña obligatorio en el primer ingreso; hasta hacerlo, el backend no permite usar ningún módulo.
- Todas las consultas SQL usan parámetros. El cuerpo de las solicitudes se limita a 1 MB y se rechazan campos desconocidos. Los textos se limpian de caracteres de control antes de guardarse, y la interfaz los muestra siempre como texto. Cada petición tiene un tiempo máximo de 25 segundos.
- Ningún secreto está en el repositorio. `.env` está excluido por `.gitignore`.

## Pendientes y límites conocidos

- **Tratamiento de datos (legal).** La plataforma publica la política, el aviso de cookies y las condiciones de uso (ver [Datos personales, cookies y avisos legales](#datos-personales-cookies-y-avisos-legales)), pero estos puntos dependen de la empresa y siguen abiertos:
  - **Autorización del cliente.** La plataforma no registra la autorización de tratamiento de datos del cliente (Ley 1581 de 2012, artículo 9); se retiró a pedido de la operación. Hay que confirmar con el área jurídica que el responsable la obtiene por otro canal (contrato del servicio, formato en tienda) y puede probarla. Si no, hay que volver a incluirla en el formulario.
  - **Responsable o encargado.** Definir por escrito si la empresa que opera la plataforma trata los datos de los clientes como responsable o como encargada del operador (Tigo, Coltel), con el contrato de transmisión correspondiente (Decreto 1377 de 2013, artículo 25).
  - **Proveedores en el exterior.** La base y los servicios están en DigitalOcean (Estados Unidos), los correos salen por Resend y el ingreso puede usar Cloudflare Turnstile. Hay que tener firmados sus acuerdos de tratamiento de datos y dejar la transmisión internacional cubierta por contrato.
  - **Datos del responsable.** Configurar las variables `VITE_LEGAL_*`; sin ellas la política no identifica a nadie.
  - **Registro Nacional de Bases de Datos.** Revisar si la empresa está obligada a registrar sus bases ante la SIC (sociedades con activos superiores a 100.000 UVT) y, de serlo, incluir esta.
  - **Autorización del personal.** El uso de la cédula, el correo y el registro de actividad de los empleados debe estar cubierto por la autorización que firman con su empleador.
  - **Datos archivados de la verificación en dos pasos.** Los secretos y códigos de respaldo que quedaron en la base ya no se usan: conviene borrarlos con `database/eliminar_datos_dos_pasos.sql` cuando la versión nueva esté estable.
- **Catálogos de resultados y motivos:** son simulados.
- **Verificación anti-bot:** la integración con Cloudflare Turnstile está probada con un servidor simulado, no contra Cloudflare real. Hay que crear las llaves y probar el ingreso una vez en el dominio definitivo.
- **Llave de cifrado:** no hay rotación de llave. El nombre del cliente y las observaciones no se cifran.
- **Red interna:** entre el gateway y los demás servicios el tráfico va por la red privada de App Platform, sin TLS propio. El tráfico del navegador y el de la base de datos sí van cifrados.
- **Despliegue:** `.do/app.yaml` se preparó según la documentación de App Platform y se probó en una réplica local, pero esta versión (varias copias, base gestionada y pool de conexiones) no se ha validado todavía contra una cuenta real. Puede requerir ajustes menores al guardarla en el panel.
- **Base sin nodo en espera:** si el nodo de la base falla, la plataforma queda sin base hasta que DigitalOcean lo reemplaza. El nodo en espera exige la edición Advanced (desde 260 USD al mes).
- **Usuario de la base:** los servicios se conectan con el usuario administrador de la base (`doadmin`), que es el dueño de las tablas. Un usuario propio con menos privilegios queda como mejora.
- **Límites en memoria:** los límites de intentos y el turno de ingreso se cuentan en cada copia. Con dos copias, el tope efectivo por dirección IP es el doble.
- **Retención de datos:** no hay archivado automático de solicitudes antiguas. Conviene definir una política antes de que la base crezca.
- **Informes:** no hay exportación a Excel, por decisión del proyecto, para no cargar la base de datos.
- **Mesa de ayuda:** al equipo no le llega aviso cuando entra un caso: se ve al abrir la bandeja (la persona sí recibe su correo, si su usuario tiene uno registrado). El ANS de 2 horas se marca por horas corridas, no hábiles. Los casos de antes de los avisos conservan su celular sin cifrar. No hay borrado automático de casos antiguos.
