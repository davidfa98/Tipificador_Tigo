# Microservicios

Un solo módulo de Go con cuatro binarios independientes y un paquete común.

| Carpeta | Qué contiene |
| --- | --- |
| `gateway-auth-service/` | Login, sesiones, usuarios y reenvío hacia los demás servicios. |
| `catalog-form-service/` | Catálogos dinámicos y reglas del formulario. |
| `leads-queue-service/` | Registro de solicitudes, cola FIFO y gestión. |
| `search-reporting-service/` | Búsqueda de solo lectura e informes. |
| `shared/auth` | Roles, módulos, matriz de permisos configurable (inicial, casillas fijas y lectura desde la base) y validación de tokens. |
| `shared/pii` | Cifrado de cédula y teléfonos (AES-256-GCM), huellas para buscar y ocultamiento de datos. |
| `shared/ratelimit` | Límites por minuto contra envíos automatizados. |
| `shared/governance` | Normalización y validación de datos. |
| `shared/formrules` | Validación del formulario contra catálogos activos. |
| `shared/solicitud` | Lectura de solicitudes e historial. |
| `shared/dbschema` | Ajustes que llevan una base de una versión anterior al esquema actual. Los servicios los aplican solos al arrancar; son los mismos bloques de la sección 5 de `database/schema.sql`. |
| `shared/httpx`, `shared/db`, `shared/config` | Utilidades HTTP, base de datos y configuración. |
| `loadtest/` | Herramienta de prueba de carga, con los archivos SQL que crean y borran sus usuarios. No es un servicio: no se despliega. Ver su [README](loadtest/README.md). |

```bash
go build ./...
go vet ./...
go test ./...
```

Cada imagen se construye con la carpeta `services/` como contexto:

```bash
docker build -f gateway-auth-service/Dockerfile -t gateway-auth-service .
```
