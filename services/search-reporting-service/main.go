// search-reporting-service: búsqueda operativa (solo lectura) y tableros de
// supervisión con consultas ligeras y caché.
package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"
	_ "time/tzdata" // zona horaria embebida: la imagen no trae tzdata

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/config"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/db"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
)

const serviceName = "search-reporting-service"

type app struct {
	pool *pgxpool.Pool
	loc  *time.Location
	// true: el Supervisor Tienda solo ve en Informes los datos de su tienda.
	supervisorTiendaOwnStore bool
	cache                    *httpx.TTLCache[*dashboard]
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
	loc, err := time.LoadLocation(config.Get("APP_TIMEZONE", "America/Bogota"))
	if err != nil {
		return err
	}
	pool, err := db.Connect(context.Background())
	if err != nil {
		return err
	}
	defer pool.Close()

	a := &app{
		pool:                     pool,
		loc:                      loc,
		supervisorTiendaOwnStore: strings.EqualFold(config.Get("REPORT_SCOPE_SUPERVISOR_TIENDA", "ALL"), "TIENDA"),
		cache:                    httpx.NewTTLCache[*dashboard](config.Seconds("REPORT_CACHE_SECONDS", 30)),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", httpx.Health(serviceName, pool))

	// Búsqueda: todos los roles, siempre en solo lectura. Este servicio no
	// expone ninguna operación de escritura sobre las solicitudes.
	mux.Handle("GET /api/search", guard.Require(auth.RolesBusqueda, a.handleSearch))
	mux.Handle("GET /api/search/solicitudes/{id}", guard.Require(auth.RolesBusqueda, a.handleDetail))

	// Informes: exclusivo de supervisión.
	mux.Handle("GET /api/reports/dashboard", guard.Require(auth.RolesSupervision, a.handleDashboard))

	return httpx.Run(serviceName, 8084, mux)
}
