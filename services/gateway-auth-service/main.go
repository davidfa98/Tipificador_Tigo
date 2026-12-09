// gateway-auth-service: autenticación, sesiones, RBAC, administración de
// usuarios y puerta de entrada (gateway) hacia los demás microservicios.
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

const serviceName = "gateway-auth-service"

// Cada cuánto se reintenta un ajuste del esquema que quedó pendiente.
const schemaRetryEvery = 5 * time.Minute

type settings struct {
	accessTTL       time.Duration
	idleTimeout     time.Duration
	absoluteTimeout time.Duration
	maxAttempts     int
	lockDuration    time.Duration
	cookieSecure    bool
}

type app struct {
	pool    *pgxpool.Pool
	guard   *auth.Guard
	cfg     settings
	limiter *rateLimiter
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

	a := &app{
		pool:  pool,
		guard: guard,
		cfg: settings{
			accessTTL:       config.Minutes("ACCESS_TOKEN_MINUTES", 10),
			idleTimeout:     config.Minutes("SESSION_IDLE_MINUTES", 30),
			absoluteTimeout: config.Minutes("SESSION_MAX_MINUTES", 480),
			maxAttempts:     config.Int("LOGIN_MAX_ATTEMPTS", 5),
			lockDuration:    config.Minutes("LOGIN_LOCK_MINUTES", 15),
			cookieSecure:    config.Bool("COOKIE_SECURE", true),
		},
		limiter: newRateLimiter(config.Int("LOGIN_RATE_PER_MINUTE", 20), time.Minute),
	}

	if err := a.bootstrapAdmin(ctx); err != nil {
		return err
	}
	// Base creada con una versión anterior: se deja la regla de que el usuario
	// de ingreso es la cédula. Si aún queda algún usuario con letras se
	// reintenta hasta que lo corrijan; mientras tanto ese usuario no ingresa.
	pending := dbschema.Apply(ctx, pool, []dbschema.Step{dbschema.CedulaUsernames}, 0)
	go dbschema.Maintain(ctx, pool, pending, started, schemaRetryEvery)
	go a.cleanupSessionsLoop(ctx)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", httpx.Health(serviceName, pool))

	// Autenticación y sesión.
	mux.HandleFunc("POST /api/auth/login", a.handleLogin)
	mux.HandleFunc("POST /api/auth/refresh", a.handleRefresh)
	mux.HandleFunc("POST /api/auth/logout", a.handleLogout)
	mux.Handle("GET /api/auth/me", guard.RequireAllowPending(auth.AllRoles, a.handleMe))
	mux.Handle("POST /api/auth/change-password", guard.RequireAllowPending(auth.AllRoles, a.handleChangePassword))

	// Usuarios: solo roles de supervisión, cada uno dentro de su alcance.
	mux.Handle("GET /api/users", guard.Require(auth.RolesSupervision, a.handleListUsers))
	mux.Handle("POST /api/users", guard.Require(auth.RolesSupervision, a.handleCreateUser))
	mux.Handle("PATCH /api/users/{id}", guard.Require(auth.RolesSupervision, a.handleUpdateUser))
	mux.Handle("POST /api/users/{id}/reset-password", guard.Require(auth.RolesSupervision, a.handleResetPassword))

	// Gateway hacia los microservicios internos.
	if err := registerProxies(mux, guard); err != nil {
		return err
	}

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		httpx.Error(w, http.StatusNotFound, "not_found", "Ruta no encontrada.")
	})

	return httpx.Run(serviceName, 8081, mux)
}
