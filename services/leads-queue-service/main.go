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
)

const serviceName = "leads-queue-service"

type app struct {
	pool         *pgxpool.Pool
	loc          *time.Location
	abandonAfter time.Duration
	// returnSkip: tiempo durante el que la toma automática evita darle a un
	// asesor una solicitud que él mismo devolvió a la cola.
	returnSkip    time.Duration
	summaryCache  *httpx.TTLCache[[]agentSummary]
	queueCache    *httpx.TTLCache[queueSnapshot]
	queueMaxItems int
}

func main() {
	httpx.SetupLogger(serviceName)
	if err := run(); err != nil {
		slog.Error("el servicio terminó con error", "err", err)
		os.Exit(1)
	}
}

func run() error {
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
	pool, err := db.Connect(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()

	a := &app{
		pool:          pool,
		loc:           loc,
		abandonAfter:  config.Minutes("LEAD_ABANDON_MINUTES", 30),
		returnSkip:    config.Minutes("LEAD_RETURN_SKIP_MINUTES", 30),
		summaryCache:  httpx.NewTTLCache[[]agentSummary](config.Seconds("AGENT_SUMMARY_CACHE_SECONDS", 15)),
		queueCache:    httpx.NewTTLCache[queueSnapshot](config.Seconds("QUEUE_CACHE_SECONDS", 3)),
		queueMaxItems: config.Int("QUEUE_PAGE_SIZE", 50),
	}
	// Bases creadas antes de la acción DEVOLUCION: se actualiza la regla del
	// historial sin intervención manual. Si no se puede, el servicio arranca
	// igual y solo el botón de devolver avisa que falta actualizar la base.
	if err := ensureHistorialActions(ctx, pool); err != nil {
		slog.Error("no se pudo actualizar la regla de acciones del historial; ejecuta database/schema.sql", "err", err)
	}
	go a.releaseAbandonedLoop(ctx)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", httpx.Health(serviceName, pool))

	// Captura desde el Módulo Formulario.
	mux.Handle("POST /api/solicitudes", guard.Require(auth.RolesFormulario, a.handleCreate))

	// Módulo Gestión. BLOQUEO DURO: solo ASESOR_CALL y ADMINISTRADOR. Ningún rol
	// de tienda ni de supervisión puede tomar, actualizar, cerrar, retomar o reabrir.
	g := auth.RolesGestion
	mux.Handle("GET /api/queue", guard.Require(g, a.handleQueue))
	mux.Handle("POST /api/queue/take-next", guard.Require(g, a.handleTakeNext))
	mux.Handle("POST /api/queue/{id}/take", guard.Require(g, a.handleTakeManual))
	mux.Handle("GET /api/gestion/mine", guard.Require(g, a.handleMine))
	mux.Handle("POST /api/gestion/{id}/retomar", guard.Require(g, a.handleRetomar))
	mux.Handle("POST /api/gestion/{id}/heartbeat", guard.Require(g, a.handleHeartbeat))
	mux.Handle("PATCH /api/gestion/{id}", guard.Require(g, a.handleSaveProgress))
	mux.Handle("POST /api/gestion/{id}/close", guard.Require(g, a.handleClose))
	mux.Handle("POST /api/gestion/{id}/devolver", guard.Require(g, a.handleReturn))
	mux.Handle("POST /api/gestion/{id}/reopen", guard.Require(g, a.handleReopen))

	// Resumen rápido por agente (solo lectura).
	mux.Handle("GET /api/gestion/agents-summary", guard.Require(auth.RolesResumenAgentes, a.handleAgentsSummary))

	return httpx.Run(serviceName, 8083, mux)
}

// startOfToday devuelve el inicio del día en la zona horaria de la operación.
func (a *app) startOfToday() time.Time {
	now := time.Now().In(a.loc)
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, a.loc)
}
