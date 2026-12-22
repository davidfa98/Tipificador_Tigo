# Prueba de carga

Simula un día de operación con muchos usuarios conectados a la vez y mide cuánto
tarda cada tipo de petición y cuántas fallan. Sirve para confirmar que la
infraestructura aguanta la carga esperada antes de abrirla a la operación, y
para volver a medir después de cambiar el tamaño de los servicios o de la base.

> **Nunca con la plataforma en operación.** La prueba registra solicitudes de
> mentira y crea 1.600 usuarios de carga. Córrela en un entorno local o de
> pruebas, y en el despliegue real solo antes de abrirlo a la operación (o con
> la operación detenida). Al terminar, borra siempre lo que dejó con
> `limpiar.sql`.

## Qué simula

| Usuario | Cantidad por defecto | Qué hace |
| --- | --- | --- |
| Asesor de tienda | 80 | Entre todos registran 10 solicitudes por segundo. Antes de guardar consultan si el cliente ya tiene una abierta, como el formulario. |
| Asesor de call center | 100 | Consultan la cola cada 10 segundos, su gestión cada 30 y el resumen cada 60, como la pantalla de Gestión. Toman la solicitud más antigua, la trabajan y la cierran. |
| Supervisor | 20 | Abren Informes cada minuto y buscan cada 15 segundos. |

## Los tres pasos

1. **Crear los usuarios de carga.** Ejecuta [`usuarios.sql`](usuarios.sql) en la
   base de datos. Al final muestra la **contraseña de esa corrida**, que la base
   inventa en el momento: cópiala. No hay ninguna contraseña fija.
2. **Correr la prueba** con esa contraseña (abajo, las dos formas).
3. **Borrar lo que dejó.** Ejecuta [`limpiar.sql`](limpiar.sql): borra los
   usuarios de carga, las solicitudes que registraron y su historial. No toca a
   los demás usuarios ni sus solicitudes.

### Sin instalar nada, desde GitHub

Para probar el despliegue real. En el repositorio, pestaña **Actions** >
**Prueba de carga** > **Run workflow**. Escribe la dirección de la plataforma y
la contraseña del paso 1, marca la casilla de confirmación y pulsa **Run
workflow**. Tarda unos 7 minutos, o 25 con la opción de 1.480 usuarios. Al terminar, abre la corrida: la tabla de
resultados queda en la página de resumen. El paso a paso está en
[`docs/DIGITALOCEAN.md`](../../docs/DIGITALOCEAN.md).

### Desde un computador con Go

```bash
cd services
export CARGA_PASSWORD='la contraseña que mostró usuarios.sql'
go run ./loadtest -url http://localhost:8080

# Toda la operación conectada a la vez, al ritmo normal
go run ./loadtest -url http://localhost:8080 -tienda 900 -call 480 -sup 100 -rps 0.5 -think 5m -ramp 5m -duration 8m
```

| Opción | Por defecto | Para qué |
| --- | --- | --- |
| `-url` | `http://localhost:8080` | Dirección de la plataforma. Varias separadas por coma se usan por turnos. |
| `-tienda`, `-call`, `-sup` | 80, 100, 20 | Usuarios conectados de cada tipo (máximo 1.000, 500 y 100). |
| `-rps` | 10 | Solicitudes registradas por segundo, entre todos los asesores de tienda. |
| `-duration` | `3m` | Duración de la operación simultánea. |
| `-ramp` | `1m` | Tiempo en el que van ingresando los usuarios. |
| `-think` | `6s` | Tiempo promedio que un asesor de call tarda con cada solicitud. |
| `-password` | variable `CARGA_PASSWORD` | Contraseña de los usuarios de carga. |

El ingreso tiene un límite de intentos por minuto desde una misma dirección IP
(`LOGIN_RATE_PER_MINUTE`, por cada copia del servicio). La prueba sale toda de
una sola dirección: si la plataforma le pide esperar, espera y vuelve a
intentar, y lo cuenta aparte en la fila "Ingreso: espera y reintenta". Para que
no pase, usa una rampa de al menos un minuto por cada 100 usuarios. La
verificación anti-bot (Turnstile) debe estar desactivada durante la prueba.

## Volumen simulado

Para saber cómo responde la plataforma cuando los datos crezcan, `volumen`
llena una base **local o de pruebas** con solicitudes ya gestionadas y su
historial, repartidas entre las operaciones, regionales, tiendas y productos
activos del catálogo y a lo largo de varios meses. Los datos son inventados y
se guardan como los reales (documento y teléfonos cifrados, con su huella).

```bash
cd services
# Conexión directa a la base (no por el pool) y la misma llave de cifrado de los servicios.
export DATABASE_URL='postgres://tipificador:tipificador@localhost:5432/tipificador?sslmode=disable'
export DATA_ENCRYPTION_KEY='la del .env'
go run ./loadtest/volumen -sin-operacion
```

| Opción | Por defecto | Para qué |
| --- | --- | --- |
| `-solicitudes` | 200000 | Solicitudes que crea. |
| `-historial` | 1000000 | Filas de historial, repartidas entre esas solicitudes. |
| `-dias` | 180 | Días hacia atrás entre los que reparte las fechas. |
| `-pendientes`, `-retomar` | 0.03, 0.015 | Parte de las solicitudes que deja en la cola y por retomar. |
| `-lote` | 10000 | Filas por lote. |
| `-sin-operacion` | | Obligatoria: confirma que la base no es la de la operación. |

Necesita los usuarios de carga del paso 1. Todo lo que crea queda a nombre de
ellos, así que `limpiar.sql` lo borra completo. Después se mide con
`tests/medicion` (ver [tests/README.md](../../tests/README.md)) o con la prueba
de carga de arriba.

## Cómo leer el resultado

```
Petición                           Cantidad   p50 ms   p95 ms   p99 ms   máx ms  Respuestas
GET /api/queue                         1905        3        6       10       25  200: 1905
POST /api/solicitudes                  1800        5        9       14       31  201: 1800
...
RESULTADO: PASÓ. Ninguna petición falló.
```

- **RESULTADO** es lo primero que hay que mirar. `PASÓ` significa que ninguna
  petición falló. `FALLÓ` indica cuántas tuvieron error o no tuvieron conexión.
- **p95 ms** es el tiempo en milisegundos por debajo del cual respondió el 95 %
  de las peticiones. Como referencia, contra un despliegue real debería quedar
  por debajo de 1000 (un segundo) en todas las filas.
- En **Respuestas**, `404` y `409` al tomar o cerrar son normales: la cola
  estaba vacía o dos asesores fueron por la misma solicitud y ganó uno.
- **Ritmo de la prueba** son los registros y las gestiones por hora mientras duró
  la operación simulada, para compararlos con la meta. Lo fija la prueba
  (`-rps` y `-think`), no el límite de la plataforma.
- "Token vencido: renueva y repite" sale en pruebas de más de 10 minutos: la
  sesión se renueva sola, como en el navegador. No es un fallo.
- "Cierre al terminar la prueba" son los cierres que todos los asesores hacen a
  la vez cuando se acaba el tiempo. No representan la operación normal.

## Resultados de referencia

Medidos el 10 de diciembre de 2026 en una réplica local de la arquitectura de
producción: varias copias de cada servicio, cada una limitada a un procesador,
con PostgreSQL 16 detrás de PgBouncer en modo transacción. No reemplazan la
medición sobre el despliegue real.

| Copias (ingreso, catálogos, cola, búsqueda) | Carga | Peticiones | Fallos | p99 de la operación | Uso de un procesador |
| --- | --- | --- | --- | --- | --- |
| 2, 2, 2, 2 (la de producción) | 200 usuarios, 10 registros por segundo, 3 minutos | 13 320 | 0 | 22 ms o menos | Cola: 2 % por copia. Ingreso: 8 % por copia. Base: 16 %. |
| 2, 2, 3, 2 | 200 usuarios, 10 registros por segundo, 3 minutos | 13 408 | 0 | 25 ms o menos | Cola: 1,5 % por copia. Ingreso: 11 % por copia. Base: 18 %. |
| 2, 2, 3, 2 | 800 usuarios, 40 registros por segundo, 2 minutos | 35 929 | 0 | 56 ms o menos | Cola: 4 % por copia. Ingreso: 45 % por copia. Base: 48 %. |

El p99 no incluye el ingreso, que tarda cerca de 230 ms por la comprobación de
la contraseña. La primera fila se midió con los límites de ingreso de
producción; las otras dos, con esos límites desactivados.

El 21 de diciembre de 2026 se midió con 1.480 usuarios y 1 millón de
solicitudes: 0 fallos al ritmo normal y en el pico. Las tablas están en
[docs/INFORME_SEGURIDAD_RENDIMIENTO.md](../../docs/INFORME_SEGURIDAD_RENDIMIENTO.md).

Reinicio de la base en plena prueba: unos 15 segundos de errores y recuperación
automática, sin reiniciar ningún servicio.
