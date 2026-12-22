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
	"github.com/davidfa98/Tipificador_Tigo/services/shared/dbschema"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/pii"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/ratelimit"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/scope"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/sla"
)

const serviceName = "search-reporting-service"

type app struct {
	pool *pgxpool.Pool
	// cipher descifra los datos del cliente (para mostrarlos ocultos) y
	// calcula la huella con la que se buscan el documento y los teléfonos.
	cipher *pii.Cipher
	loc    *time.Location
	// true: el Supervisor Tienda solo ve en Informes los datos de su tienda,
	// en vez de los de toda su regional.
	supervisorTiendaOwnStore bool
	// mixto indica si la entidad Mixto está activada (ENTIDAD_MIXTO_ENABLED).
	// Desactivada, un usuario de Call Center sin entidad no alcanza nada.
	mixto bool
	cache *httpx.SnapshotCache
	// sla: umbrales del semáforo y del nivel de servicio de los informes.
	sla sla.Config
	// searchLimiter y detailLimiter limitan las búsquedas y las consultas de
	// detalle por usuario y por minuto, para que la búsqueda no sirva para
	// recorrer la base cliente por cliente.
	searchLimiter *ratelimit.Limiter
	detailLimiter *ratelimit.Limiter
}

func main() {
	httpx.SetupLogger(serviceName)
	if err := run(); err != nil {
		slog.Error("el servicio terminó con error", "err", err)
		os.Exit(1)
	}
}

func run() error {
	started := time.Now()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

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
	// Sin llave no se arranca: no se podría buscar por documento ni teléfono.
	cipher, err := pii.FromEnv()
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

	// La búsqueda usa las huellas del documento y los teléfonos, y los
	// informes la entidad de cada usuario y la primera toma de cada solicitud:
	// sin esas columnas no se arranca.
	required := []string{dbschema.UserEntity.Name, dbschema.EncryptedData.Name, dbschema.EscalationReason.Name,
		dbschema.CallEntities.Name, dbschema.FirstTake.Name}
	if err := dbschema.Prepare(ctx, pool, schemaSteps(), required, started, time.Minute); err != nil {
		return err
	}

	a := &app{
		pool:                     pool,
		cipher:                   cipher,
		loc:                      loc,
		supervisorTiendaOwnStore: strings.EqualFold(config.Get("REPORT_SCOPE_SUPERVISOR_TIENDA", "REGIONAL"), "TIENDA"),
		mixto:                    scope.MixtoEnabled(),
		sla:                      sla.FromEnv(),
		cache:                    httpx.NewSnapshotCache(config.Seconds("REPORT_CACHE_SECONDS", 30)),
		searchLimiter:            ratelimit.New(config.Int("SEARCH_RATE_PER_MINUTE", 30), time.Minute),
		detailLimiter:            ratelimit.New(config.Int("SEARCH_DETAIL_RATE_PER_MINUTE", 60), time.Minute),
	}
	// Los informes en uso se recalculan en segundo plano: nadie espera ese
	// cálculo al abrir o refrescar el tablero.
	go a.cache.Run(ctx)
	return httpx.Run(serviceName, 8084, a.routes(guard))
}

// schemaSteps son los ajustes que dejan una base creada con una versión
// anterior como la espera este servicio.
func schemaSteps() []dbschema.Step {
	steps := append(dbschema.Common(), dbschema.Entities()...)
	steps = append(steps, dbschema.FirstTake)
	// Los índices de los informes van al final: usan columnas que crean los
	// pasos anteriores. No son indispensables para arrancar.
	return append(steps, dbschema.Performance()...)
}

// routes registra las rutas del servicio con el permiso que exige cada una.
func (a *app) routes(guard *auth.Guard) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", httpx.Health(serviceName, a.pool))

	// Búsqueda: siempre en solo lectura, limitada al alcance de quien busca
	// (su entidad o su regional) y con los datos del cliente ocultos para
	// todos los roles. Este servicio no expone ninguna operación de escritura
	// sobre las solicitudes.
	b := auth.ModuleBusqueda
	mux.Handle("GET /api/search", guard.RequireModule(b, a.handleSearch))
	mux.Handle("GET /api/search/solicitudes/{id}", guard.RequireModule(b, a.handleDetail))

	// Informes: también limitados al alcance de quien los consulta.
	mux.Handle("GET /api/reports/dashboard", guard.RequireModule(auth.ModuleInformes, a.handleDashboard))
	return mux
}
