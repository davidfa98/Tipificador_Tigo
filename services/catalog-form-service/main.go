// catalog-form-service: catálogos dinámicos en base de datos y reglas de
// gobernanza de datos del formulario.
package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/config"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/db"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/dbschema"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
)

const serviceName = "catalog-form-service"

type app struct {
	pool  *pgxpool.Pool
	cache *httpx.TTLCache[httpx.Encoded]
}

func main() {
	httpx.SetupLogger(serviceName)
	if err := run(); err != nil {
		slog.Error("el servicio terminó con error", "err", err)
		os.Exit(1)
	}
}

func run() error {
	ctx := context.Background()
	started := time.Now()
	secret, err := config.Must("JWT_SECRET")
	if err != nil {
		return err
	}
	guard, err := auth.NewGuard(secret)
	if err != nil {
		return err
	}
	pool, err := db.Connect(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()
	// Los permisos por rol se leen de la base en cada petición.
	guard.WithPermissions(auth.NewDBPermissions(pool, config.Seconds("PERMISSIONS_CACHE_SECONDS", 5)))
	// Un token solo vale mientras su sesión siga viva: cerrar sesión,
	// desactivar al usuario o restablecer su contraseña lo dejan sin efecto en
	// segundos, sin esperar a que venza.
	guard.WithSessions(auth.NewDBSessions(pool, config.Seconds("SESSION_CHECK_SECONDS", 10)))
	// Una base creada con una versión anterior se actualiza sola al arrancar.
	// Este servicio puede atender aunque algún paso de permisos quede
	// pendiente (mientras no exista esa tabla rige la matriz inicial), pero
	// no sin los catálogos de motivo de escalamiento y de entidades, que lee
	// en cada consulta.
	steps := append(dbschema.Common(), dbschema.Entities()...)
	required := []string{dbschema.EscalationReason.Name, dbschema.CallEntities.Name}
	if err := dbschema.Prepare(ctx, pool, steps, required, started, time.Minute); err != nil {
		return err
	}

	a := &app{
		pool:  pool,
		cache: httpx.NewTTLCache[httpx.Encoded](config.Seconds("CATALOG_CACHE_SECONDS", 30)),
	}

	return httpx.Run(serviceName, 8082, a.routes(guard))
}

// routes registra las rutas del servicio con el permiso que exige cada una.
func (a *app) routes(guard *auth.Guard) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", httpx.Health(serviceName, a.pool))

	// Lectura: cualquier usuario autenticado (el formulario y los filtros los usan).
	mux.Handle("GET /api/catalogs", guard.RequireAuth(a.handleActiveCatalogs))
	mux.Handle("GET /api/form/rules", guard.RequireAuth(a.handleFormRules))

	// Administración: quien tenga el módulo Catálogos en la matriz de permisos
	// (al inicio, solo el Líder y el Administrador).
	c := auth.ModuleCatalogos
	mux.Handle("GET /api/catalogs/items", guard.RequireModule(c, a.handleListItems))
	mux.Handle("POST /api/catalogs/items", guard.RequireModule(c, a.handleCreateItem))
	mux.Handle("PATCH /api/catalogs/items/{id}", guard.RequireModule(c, a.handleUpdateItem))
	return mux
}
