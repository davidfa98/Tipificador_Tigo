# Microservicios

Un solo módulo de Go con cuatro binarios independientes y un paquete común.

| Carpeta | Qué contiene |
| --- | --- |
| `gateway-auth-service/` | Login, sesiones, usuarios y reenvío hacia los demás servicios. |
| `catalog-form-service/` | Catálogos dinámicos y reglas del formulario. |
| `leads-queue-service/` | Registro de solicitudes, cola FIFO y gestión. |
| `search-reporting-service/` | Búsqueda de solo lectura e informes. |
| `shared/auth` | Roles, matriz de permisos y validación de tokens. |
| `shared/governance` | Normalización y validación de datos. |
| `shared/formrules` | Validación del formulario contra catálogos activos. |
| `shared/solicitud` | Lectura de solicitudes e historial. |
| `shared/httpx`, `shared/db`, `shared/config` | Utilidades HTTP, base de datos y configuración. |

```bash
go build ./...
go vet ./...
go test ./...
```

Cada imagen se construye con la carpeta `services/` como contexto:

```bash
docker build -f gateway-auth-service/Dockerfile -t gateway-auth-service .
```
