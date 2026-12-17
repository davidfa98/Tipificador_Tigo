# Pruebas por fuera y mediciones

Pruebas que usan la plataforma como la usa una persona o un atacante: por la
API y por el navegador. Complementan las pruebas en Go de `services/`.

**No las corras contra la operación real.** Registran solicitudes de prueba,
crean y desactivan usuarios, y bloquean a propósito cuentas inventadas. Son
para un entorno local (`docker compose up`) o de pruebas, con los usuarios de
`database/seed_dev_users.sql`.

## Qué hay

| Carpeta | Qué comprueba |
| --- | --- |
| `api/` | 77 pruebas contra la API: sesiones y tokens, permisos de cada rol sobre cada ruta, quién administra usuarios (el Administrador, el Líder y el Back de Accesos; el Supervisor Call solo crea y consulta asesores de su entidad), alcance por operación, por entidad de Call Center (cola compartida, y un aliado que no ve ni toca lo de otro) y por regional, las entidades que solo cambia el Administrador, el motivo de escalamiento del formulario y su informe, la recuperación de contraseña (misma respuesta exista o no la cédula, y enlaces inventados que no sirven), inyección SQL y texto malicioso, datos personales en respuestas y errores, caché y respuestas 304, la toma automática con varios asesores a la vez, el correo obligatorio y único de cada usuario, la mesa de ayuda del ingreso (sin sesión, sin decir si una cédula existe y avisando solo al correo registrado) y su bandeja (quién la ve, el correo registrado y los avisos de cada caso, atender, restablecer y cerrar un caso, y qué cuentas no se pueden tocar). |
| `navegador/` | 36 pruebas en un navegador real (Playwright): el ingreso con cédula y la verificación en dos pasos sin pasos nuevos, la recuperación de contraseña, el motivo de escalamiento y las entidades de Call Center en escritorio y en celular, la mesa de ayuda del ingreso y su bandeja en Usuarios, cada pantalla con sus datos, estilos y tiempo, el refresco de la cola, el menú y las rutas de cada rol, y las pantallas en celular. |
| `medicion/` | Mediciones que no aprueban ni reprueban por sí solas: tiempo de cada endpoint, tiempo y peso de cada pantalla, y memoria de la pestaña en un turno de 8 horas. |

## Cómo correrlas

Necesitan Node 22. Las de API no instalan nada; las de navegador y las
mediciones de pantalla usan Playwright.

```bash
cd tests
npm ci && npx playwright install chromium   # solo para navegador y mediciones de pantalla

export E2E_URL=http://localhost:8080        # la plataforma levantada con Docker
npm run api
npm run navegador
```

| Variable | Por defecto | Para qué |
| --- | --- | --- |
| `E2E_URL` | `http://localhost:8080` | Dirección de la plataforma. |
| `E2E_PASSWORD` | la de `seed_dev_users.sql` | Contraseña de los usuarios de prueba. |
| `E2E_LIMITE_MS` | `300` | Tiempo máximo de una pantalla en las pruebas de navegador. |
| `E2E_ENTORNO` | la dirección | Nombre con el que se guardan los secretos de la verificación en dos pasos, cuando la misma plataforma se prueba por dos direcciones. |

El Administrador, el Líder y el Back de Accesos de prueba tienen verificación en
dos pasos. La primera corrida los enrola y guarda sus secretos en
`tests/.estado/` (fuera del repositorio). Si esa carpeta se pierde, reinicia la
verificación de esos tres usuarios o usa una base nueva.

Los usuarios de un solo uso de las pruebas los crea y los desactiva el Back de
Accesos (`1000000010`), como en la operación: los supervisores no editan ni
desactivan usuarios. Los usuarios de Call Center de prueba de Tigo son de
Emtelco y los de Coltel de ABAI; `1000000011` es un Supervisor Call de la
entidad general (Tigo), que ve todas.

El ciclo completo de la recuperación de contraseña (el enlace del correo, un
solo uso, vencimiento, desbloqueo, verificación en dos pasos y límites) se
prueba en Go, en `services/gateway-auth-service`, porque el token solo existe
en el correo. Aquí se prueba lo que se ve por fuera.

Las pruebas hacen muchos ingresos y búsquedas seguidas. Con los límites por
minuto de producción esperan y reintentan, y tardan más; para correrlas rápido
sube `LOGIN_RATE_PER_MINUTE`, `SEARCH_RATE_PER_MINUTE`,
`SEARCH_DETAIL_RATE_PER_MINUTE`, `FORM_RATE_PER_MINUTE` y
`FORM_LOOKUP_RATE_PER_MINUTE` en el `.env` local. Las de la mesa de ayuda envían
unos 12 casos por corrida; si las repites varias veces en una hora, sube
también `HELPDESK_RATE_PER_HOUR`.

## Mediciones

```bash
npm run medir:endpoints -- --veces 20              # cada endpoint, por pantalla
npm run medir:pantallas -- --veces 5               # cada pantalla en el navegador
npm run medir:pantallas -- --veces 5 --celular     # celular de gama media con datos lentos
npm run medir:memoria                              # turno de 8 horas de un asesor de call
npm run medir:memoria -- --celular
```

- `medir:pantallas` mide la carga inicial (tiempo, peticiones y peso de JS,
  CSS, fuentes y logo), el ingreso, y cada pantalla desde el clic en el menú
  hasta que queda completa y deja de cambiar.
- `medir:memoria` adelanta el reloj del navegador 8 horas: dispara los cerca de
  2 900 refrescos de la cola de un turno, va y vuelve de Búsqueda cada 5
  minutos, y anota cada hora la memoria que queda viva después de forzar el
  recolector. Termina con error si la memoria sigue creciendo.
- `medicion/servidor.mjs` sirve una carpeta `dist` ya compilada, comprimida y
  con `/api` reenviado al gateway, para medir una compilación sin Docker:
  `node medicion/servidor.mjs --dist ../frontend-ui/dist --puerto 4173`.

Para medir con un volumen grande de datos, ver "Volumen simulado" en
[services/loadtest/README.md](../services/loadtest/README.md). Los resultados
de la última auditoría están en
[docs/AUDITORIA_RENDIMIENTO_SEGURIDAD.md](../docs/AUDITORIA_RENDIMIENTO_SEGURIDAD.md).
