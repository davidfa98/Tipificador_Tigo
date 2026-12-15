// leads-queue-service: captura de solicitudes, cola FIFO y gestión operativa
// del Asesor Call Center.
package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"time"
	_ "time/tzdata" // zona horaria embebida: la imagen no trae tzdata

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/config"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/db"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/pii"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/ratelimit"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/scope"
)

const serviceName = "leads-queue-service"

type app struct {
	pool *pgxpool.Pool
	// cipher cifra el documento y los teléfonos del cliente antes de
	// guardarlos y calcula la huella con la que se buscan.
	cipher       *pii.Cipher
	loc          *time.Location
	abandonAfter time.Duration
	// returnSkip: tiempo durante el que la toma automática evita darle a un
	// asesor una solicitud que él mismo devolvió a la cola.
	returnSkip    time.Duration
	summaryCache  *httpx.TTLCache[httpx.Encoded]
	queueCache    *httpx.TTLCache[httpx.Encoded]
	queueMaxItems int
	// formLimiter limita los registros del formulario por usuario y por minuto;
	// lookupLimiter, las consultas de "¿este cliente ya tiene una solicitud?".
	formLimiter   *ratelimit.Limiter
	lookupLimiter *ratelimit.Limiter
	// mixto indica si la entidad Mixto está activada (ENTIDAD_MIXTO_ENABLED).
	// Desactivada, un asesor sin entidad no alcanza ninguna solicitud.
	mixto bool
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
	// Sin llave no se arranca: el servicio guardaría datos personales en claro.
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

	a := &app{
		pool:          pool,
		cipher:        cipher,
		loc:           loc,
		abandonAfter:  config.Minutes("LEAD_ABANDON_MINUTES", 30),
		returnSkip:    config.Minutes("LEAD_RETURN_SKIP_MINUTES", 30),
		summaryCache:  httpx.NewTTLCache[httpx.Encoded](config.Seconds("AGENT_SUMMARY_CACHE_SECONDS", 15)),
		queueCache:    httpx.NewTTLCache[httpx.Encoded](config.Seconds("QUEUE_CACHE_SECONDS", 3)),
		queueMaxItems: config.Int("QUEUE_PAGE_SIZE", 50),
		formLimiter:   ratelimit.New(config.Int("FORM_RATE_PER_MINUTE", 10), time.Minute),
		lookupLimiter: ratelimit.New(config.Int("FORM_LOOKUP_RATE_PER_MINUTE", 30), time.Minute),
		mixto:         scope.MixtoEnabled(),
	}
	// Una base creada con una versión anterior se actualiza sola, sin ejecutar
	// SQL a mano al desplegar.
	if err := prepareSchema(ctx, pool, started); err != nil {
		return err
	}
	go a.releaseAbandonedLoop(ctx)
	// Cifra las solicitudes que existían antes del cifrado y las que alguien
	// inserte en claro directamente en la base.
	go a.encryptPendingLoop(ctx)

	return httpx.Run(serviceName, 8083, a.routes(guard))
}

// routes registra las rutas del servicio con el permiso que exige cada una.
// Cada módulo lo usa quien lo tenga en la matriz de permisos vigente.
func (a *app) routes(guard *auth.Guard) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", httpx.Health(serviceName, a.pool))

	// Captura desde el Módulo Formulario.
	f := auth.ModuleFormulario
	mux.Handle("POST /api/solicitudes", guard.RequireModule(f, a.handleCreate))
	mux.Handle("GET /api/solicitudes/abierta", guard.RequireModule(f, a.handleOpenRequest))

	// Módulo Gestión. BLOQUEO DURO: la matriz nunca se lo concede al Asesor
	// Tienda ni al Supervisor Tienda (auth.Locked), así que no pueden tomar,
	// actualizar, cerrar, retomar ni reabrir una solicitud.
	g := auth.ModuleGestion
	mux.Handle("GET /api/queue", guard.RequireModule(g, a.handleQueue))
	mux.Handle("POST /api/queue/take-next", guard.RequireModule(g, a.handleTakeNext))
	mux.Handle("POST /api/queue/{id}/take", guard.RequireModule(g, a.handleTakeManual))
	mux.Handle("GET /api/gestion/mine", guard.RequireModule(g, a.handleMine))
	mux.Handle("POST /api/gestion/{id}/retomar", guard.RequireModule(g, a.handleRetomar))
	mux.Handle("POST /api/gestion/{id}/heartbeat", guard.RequireModule(g, a.handleHeartbeat))
	mux.Handle("PATCH /api/gestion/{id}", guard.RequireModule(g, a.handleSaveProgress))
	mux.Handle("POST /api/gestion/{id}/close", guard.RequireModule(g, a.handleClose))
	mux.Handle("POST /api/gestion/{id}/devolver", guard.RequireModule(g, a.handleReturn))
	mux.Handle("POST /api/gestion/{id}/reopen", guard.RequireModule(g, a.handleReopen))

	// Resumen rápido por agente (solo lectura): lo ve quien gestiona y quien
	// supervisa desde Informes, cada uno dentro de su alcance.
	mux.Handle("GET /api/gestion/agents-summary",
		guard.RequireAnyModule([]string{auth.ModuleGestion, auth.ModuleInformes}, a.handleAgentsSummary))
	return mux
}

// startOfToday devuelve el inicio del día en la zona horaria de la operación.
func (a *app) startOfToday() time.Time {
	now := time.Now().In(a.loc)
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, a.loc)
}
