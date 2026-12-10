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
	"github.com/davidfa98/Tipificador_Tigo/services/shared/ratelimit"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/scope"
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
	pool  *pgxpool.Pool
	guard *auth.Guard
	// perms es la matriz de permisos por rol. Este servicio es el único que la
	// cambia; los demás la leen de la base.
	perms *auth.DBPermissions
	cfg   settings
	// limiter limita los intentos de ingreso por dirección IP y por minuto.
	limiter *ratelimit.Limiter
	// failures cuenta los ingresos fallidos por dirección IP: al llegar al tope
	// esa dirección queda bloqueada un rato, aunque pruebe con cédulas distintas.
	failures *ratelimit.Limiter
	// turnstile es la verificación anti-bot del ingreso (opcional).
	turnstile *turnstile
	// passwords hace que las contraseñas se verifiquen por turnos, para que un
	// pico de ingresos no frene el tráfico que pasa por este servicio.
	passwords *passwordGate
	// mixto indica si la entidad Mixto está activada (ENTIDAD_MIXTO_ENABLED).
	// Desactivada, no se puede asignar a nadie.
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

	ts, err := newTurnstile(config.Get("TURNSTILE_SITE_KEY", ""), config.Get("TURNSTILE_SECRET_KEY", ""),
		config.Get("TURNSTILE_VERIFY_URL", ""))
	if err != nil {
		return err
	}
	perms := auth.NewDBPermissions(pool, config.Seconds("PERMISSIONS_CACHE_SECONDS", 5))
	guard.WithPermissions(perms)

	a := &app{
		pool:  pool,
		guard: guard,
		perms: perms,
		cfg: settings{
			accessTTL:       config.Minutes("ACCESS_TOKEN_MINUTES", 10),
			idleTimeout:     config.Minutes("SESSION_IDLE_MINUTES", 30),
			absoluteTimeout: config.Minutes("SESSION_MAX_MINUTES", 480),
			maxAttempts:     config.Int("LOGIN_MAX_ATTEMPTS", 5),
			lockDuration:    config.Minutes("LOGIN_LOCK_MINUTES", 15),
			cookieSecure:    config.Bool("COOKIE_SECURE", true),
		},
		limiter: ratelimit.New(config.Int("LOGIN_RATE_PER_MINUTE", 20), time.Minute),
		failures: ratelimit.New(config.Int("LOGIN_IP_MAX_FAILURES", 100),
			config.Minutes("LOGIN_IP_BLOCK_MINUTES", 15)),
		turnstile: ts,
		passwords: newPasswordGate(config.Int("LOGIN_CONCURRENCY", 1), passwordGateWait),
		mixto:     scope.MixtoEnabled(),
	}
	if !ts.enabled() && a.cfg.cookieSecure {
		slog.Warn("verificación anti-bot desactivada: define TURNSTILE_SITE_KEY y TURNSTILE_SECRET_KEY para activarla en el ingreso")
	}

	if err := a.bootstrapAdmin(ctx); err != nil {
		return err
	}
	// Una base creada con una versión anterior se actualiza sola al arrancar.
	// La entidad por usuario es indispensable para este servicio. La regla de
	// la cédula puede quedar pendiente si aún hay algún usuario con letras: se
	// reintenta hasta que lo corrijan y mientras tanto ese usuario no ingresa.
	steps := append([]dbschema.Step{dbschema.CedulaUsernames}, dbschema.Common()...)
	if err := dbschema.Prepare(ctx, pool, steps, []string{dbschema.UserEntity.Name}, started, schemaRetryEvery); err != nil {
		return err
	}
	go a.cleanupSessionsLoop(ctx)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", httpx.Health(serviceName, pool))

	a.routes(mux)

	// Gateway hacia los microservicios internos.
	if err := registerProxies(mux, guard); err != nil {
		return err
	}

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		httpx.Error(w, http.StatusNotFound, "not_found", "Ruta no encontrada.")
	})

	return httpx.Run(serviceName, 8081, a.httpsOnly(mux))
}

// routes registra las rutas propias del servicio con el permiso de cada una.
func (a *app) routes(mux *http.ServeMux) {
	guard := a.guard

	// Autenticación y sesión.
	mux.HandleFunc("GET /api/auth/config", a.handleAuthConfig)
	mux.HandleFunc("POST /api/auth/login", a.handleLogin)
	mux.HandleFunc("POST /api/auth/refresh", a.handleRefresh)
	mux.HandleFunc("POST /api/auth/logout", a.handleLogout)
	mux.Handle("GET /api/auth/me", guard.RequireAuthAllowPending(a.handleMe))
	mux.Handle("POST /api/auth/change-password", guard.RequireAuthAllowPending(a.handleChangePassword))

	// Usuarios: quien tenga el módulo en la matriz de permisos, cada uno dentro
	// de su alcance: qué roles puede crear y administrar y, los supervisores,
	// solo de su entidad o de su regional.
	u := auth.ModuleUsuarios
	mux.Handle("GET /api/users", guard.RequireModule(u, a.handleListUsers))
	mux.Handle("POST /api/users", guard.RequireModule(u, a.handleCreateUser))
	mux.Handle("PATCH /api/users/{id}", guard.RequireModule(u, a.handleUpdateUser))
	mux.Handle("POST /api/users/{id}/reset-password", guard.RequireModule(u, a.handleResetPassword))

	// Roles y permisos: exclusivo del Administrador y no configurable, para que
	// nadie pueda darse permisos a sí mismo.
	admin := []string{auth.RoleAdministrador}
	mux.Handle("GET /api/permissions", guard.RequireRole(admin, a.handleGetPermissions))
	mux.Handle("PUT /api/permissions", guard.RequireRole(admin, a.handleUpdatePermissions))
	mux.Handle("GET /api/permissions/audit", guard.RequireRole(admin, a.handlePermissionsAudit))
}

// httpsOnly refuerza el uso de HTTPS en producción (COOKIE_SECURE=true): pide
// al navegador que nunca vuelva a usar http con este sitio (HSTS). La
// redirección de http a https la hace el borde (DigitalOcean App Platform la
// aplica siempre); aquí no se redirige porque, detrás de un proxy que termina
// TLS, este servicio no ve de forma confiable con qué protocolo llegó la
// petición original.
func (a *app) httpsOnly(next http.Handler) http.Handler {
	if !a.cfg.cookieSecure {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		next.ServeHTTP(w, r)
	})
}
