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
	cache *httpx.TTLCache[map[string][]item]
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
	// Una base creada con una versión anterior se actualiza sola al arrancar.
	// Este servicio puede atender aunque algún paso quede pendiente: mientras
	// no exista la tabla de permisos rige la matriz inicial.
	if err := dbschema.Prepare(ctx, pool, dbschema.Common(), nil, started, time.Minute); err != nil {
		return err
	}

	a := &app{
		pool:  pool,
		cache: httpx.NewTTLCache[map[string][]item](config.Seconds("CATALOG_CACHE_SECONDS", 30)),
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
	mux.Handle("POST /api/form/validate", guard.RequireModule(auth.ModuleFormulario, a.handleValidateForm))

	// Administración: quien tenga el módulo Catálogos en la matriz de permisos
	// (al inicio, solo el Coordinador y el Administrador).
	c := auth.ModuleCatalogos
	mux.Handle("GET /api/catalogs/items", guard.RequireModule(c, a.handleListItems))
	mux.Handle("POST /api/catalogs/items", guard.RequireModule(c, a.handleCreateItem))
	mux.Handle("PATCH /api/catalogs/items/{id}", guard.RequireModule(c, a.handleUpdateItem))
	return mux
}
