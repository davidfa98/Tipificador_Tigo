// catalog-form-service: catálogos dinámicos en base de datos y reglas de
// gobernanza de datos del formulario.
package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/config"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/db"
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
	secret, err := config.Must("JWT_SECRET")
	if err != nil {
		return err
	}
	guard, err := auth.NewGuard(secret)
	if err != nil {
		return err
	}
	pool, err := db.Connect(context.Background())
	if err != nil {
		return err
	}
	defer pool.Close()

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
	mux.Handle("GET /api/catalogs", guard.Require(auth.AllRoles, a.handleActiveCatalogs))
	mux.Handle("GET /api/form/rules", guard.Require(auth.AllRoles, a.handleFormRules))
	mux.Handle("POST /api/form/validate", guard.Require(auth.RolesFormulario, a.handleValidateForm))

	// Administración: solo el Coordinador y el Administrador.
	mux.Handle("GET /api/catalogs/items", guard.Require(auth.RolesCatalogos, a.handleListItems))
	mux.Handle("POST /api/catalogs/items", guard.Require(auth.RolesCatalogos, a.handleCreateItem))
	mux.Handle("PATCH /api/catalogs/items/{id}", guard.Require(auth.RolesCatalogos, a.handleUpdateItem))
	return mux
}
