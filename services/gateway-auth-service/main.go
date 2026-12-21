// gateway-auth-service: autenticación, sesiones, RBAC, administración de
// usuarios y puerta de entrada (gateway) hacia los demás microservicios.
package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"time"
	_ "time/tzdata" // zona horaria embebida: la imagen no trae tzdata (fechas de los avisos por correo)

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/config"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/db"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/dbschema"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/pii"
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
	// sessions comprueba que la sesión de cada token siga viva. Este servicio
	// es el que revoca sesiones: al hacerlo olvida lo que recordaba, para que
	// la revocación le aplique de inmediato.
	sessions *auth.DBSessions
	cfg      settings
	// limiter limita los intentos de ingreso por dirección IP y por minuto.
	limiter *ratelimit.Limiter
	// failures cuenta los ingresos fallidos por dirección IP: al llegar al tope
	// esa dirección queda bloqueada un rato, aunque pruebe con cédulas distintas.
	failures *ratelimit.Limiter
	// unknown cuenta los ingresos fallidos con cédulas que no existen, para
	// responderles con el mismo bloqueo que a una cuenta real (ver
	// handleLogin): así el bloqueo no revela qué cédulas están registradas.
	unknown *ratelimit.Limiter
	// turnstile es la verificación anti-bot del ingreso (opcional).
	turnstile *turnstile
	// passwords hace que las contraseñas se verifiquen por turnos, para que un
	// pico de ingresos no frene el tráfico que pasa por este servicio.
	passwords *passwordGate
	// mixto indica si la entidad Mixto está activada (ENTIDAD_MIXTO_ENABLED).
	// Desactivada, no se puede asignar a nadie.
	mixto bool
	// cipher cifra el secreto de la verificación en dos pasos y calcula la
	// huella de los códigos de respaldo (DATA_ENCRYPTION_KEY).
	cipher *pii.Cipher
	// mfa es la configuración de la verificación en dos pasos.
	mfa mfaConfig
	// helpdesk son los límites de la mesa de ayuda del ingreso (mesa_ayuda.go).
	helpdesk *helpDesk
	// mailCfg y mailer son los avisos por correo de la mesa de ayuda
	// (mesa_ayuda_correo.go). Sin RESEND_API_KEY no se envían.
	mailCfg mailConfig
	mailer  *helpDeskMailer
	// resets es la autogestión de contraseña desde el ingreso
	// (clave_autogestion.go).
	resets *passwordReset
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
	// La verificación en dos pasos guarda el secreto de cada usuario cifrado:
	// sin la llave el servicio no arranca.
	cipher, err := pii.FromEnv()
	if err != nil {
		return err
	}
	perms := auth.NewDBPermissions(pool, config.Seconds("PERMISSIONS_CACHE_SECONDS", 5))
	guard.WithPermissions(perms)
	// Un token solo vale mientras su sesión siga viva: cerrar sesión,
	// desactivar al usuario o restablecer su contraseña lo dejan sin efecto en
	// segundos, sin esperar a que venza.
	sessions := auth.NewDBSessions(pool, config.Seconds("SESSION_CHECK_SECONDS", 10))
	guard.WithSessions(sessions)

	a := &app{
		pool:     pool,
		guard:    guard,
		perms:    perms,
		sessions: sessions,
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
		unknown:   ratelimit.New(config.Int("LOGIN_MAX_ATTEMPTS", 5), config.Minutes("LOGIN_LOCK_MINUTES", 15)),
		turnstile: ts,
		passwords: newPasswordGate(config.Int("LOGIN_CONCURRENCY", 1), passwordGateWait),
		mixto:     scope.MixtoEnabled(),
		cipher:    cipher,
		mfa: mfaConfig{
			issuer:       config.Get("MFA_ISSUER", "Tipificador Tigo"),
			challengeTTL: config.Minutes("MFA_CHALLENGE_MINUTES", 5),
		},
	}
	if !ts.enabled() && a.cfg.cookieSecure {
		slog.Warn("verificación anti-bot desactivada: define TURNSTILE_SITE_KEY y TURNSTILE_SECRET_KEY para activarla en el ingreso")
	}
	// Mesa de ayuda del ingreso: envíos por dirección IP y por hora, y tope de
	// casos nuevos en 24 horas entre todas las direcciones.
	a.helpdesk = newHelpDesk(config.Int("HELPDESK_RATE_PER_HOUR", 20), config.Int("HELPDESK_MAX_PER_DAY", 1000))
	a.mailCfg = mailConfigFromEnv()
	a.mailer = newHelpDeskMailer(pool, cipher, a.mailCfg, a.helpDeskLabels)
	a.resets = newPasswordReset()
	if a.mailCfg.enabled() && a.mailCfg.appURL == "" {
		// Sin la dirección pública no se puede armar el enlace: la pantalla
		// responde igual pero ningún correo de recuperación sale.
		slog.Error("recuperación de contraseña desactivada: falta APP_PUBLIC_URL (en DigitalOcean, ${APP_URL})")
	}

	if err := a.bootstrapAdmin(ctx); err != nil {
		return err
	}
	// Una base creada con una versión anterior se actualiza sola al arrancar.
	// Son indispensables para este servicio la entidad por usuario, el nombre
	// nuevo del rol Líder y las tablas de la verificación en dos pasos: sin
	// ellos no arranca y, en un despliegue, sigue atendiendo la versión
	// anterior. La regla de la cédula puede quedar pendiente si aún hay algún
	// usuario con letras: se reintenta hasta que lo corrijan y mientras tanto
	// ese usuario no ingresa. El rol Back de Accesos tampoco frena el arranque:
	// mientras la base no lo admita solo falla crear un usuario con ese rol. Y
	// las tablas de la mesa de ayuda y de sus avisos por correo tampoco son
	// indispensables: si quedan pendientes, solo el formulario y la bandeja de
	// la mesa de ayuda fallan hasta que se creen.
	steps := append([]dbschema.Step{dbschema.CedulaUsernames}, dbschema.Common()...)
	steps = append(steps, dbschema.Entities()...)
	steps = append(steps, dbschema.TwoStepVerification, dbschema.RoleBack, dbschema.HelpDesk, dbschema.HelpDeskMail,
		dbschema.UserEmail, dbschema.PasswordReset)
	required := []string{dbschema.UserEntity.Name, dbschema.RoleLider.Name, dbschema.TwoStepVerification.Name,
		dbschema.CallEntities.Name}
	if err := dbschema.Prepare(ctx, pool, steps, required, started, schemaRetryEvery); err != nil {
		return err
	}
	go a.cleanupSessionsLoop(ctx)
	go a.mailer.run(ctx)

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
	// Segundo paso del ingreso (verificación en dos pasos, mfa.go). No piden
	// token: los protege el reto firmado que entrega el login.
	mux.HandleFunc("POST /api/auth/mfa/verify", a.handleMFAVerify)
	mux.HandleFunc("POST /api/auth/mfa/enroll", a.handleMFAEnroll)

	// Usuarios: el control de accesos está centralizado. Solo tienen el módulo
	// el Administrador, el Líder y el Back de Accesos (para los demás roles la
	// casilla es fija, ver auth.Locked), y cada uno administra los roles que
	// puede crear (auth.CanManageRole), de cualquier entidad y regional.
	u := auth.ModuleUsuarios
	mux.Handle("GET /api/users", guard.RequireModule(u, a.handleListUsers))
	mux.Handle("POST /api/users", guard.RequireModule(u, a.handleCreateUser))
	mux.Handle("PATCH /api/users/{id}", guard.RequireModule(u, a.handleUpdateUser))
	mux.Handle("POST /api/users/{id}/reset-password", guard.RequireModule(u, a.handleResetPassword))
	// Carga de correos en bloque (users_email_import.go): solo quien administra
	// a todos, y solo completa correos vacíos.
	mux.Handle("POST /api/users/emails", guard.RequireModule(u, a.handleImportEmails))

	// Roles y permisos: exclusivo del Administrador y no configurable, para que
	// nadie pueda darse permisos a sí mismo.
	admin := []string{auth.RoleAdministrador}
	mux.Handle("GET /api/permissions", guard.RequireRole(admin, a.handleGetPermissions))
	mux.Handle("PUT /api/permissions", guard.RequireRole(admin, a.handleUpdatePermissions))
	mux.Handle("GET /api/permissions/audit", guard.RequireRole(admin, a.handlePermissionsAudit))

	// Verificación en dos pasos: interruptores por rol, lista de exclusión,
	// reinicio e historial. Solo Administrador y Líder (mfa_admin.go).
	a.routesMFA(mux)

	// Mesa de ayuda del ingreso. Rutas públicas: quien no puede entrar no
	// tiene sesión (mesa_ayuda.go).
	a.routesHelpDesk(mux)
	// Bandeja de la mesa de ayuda, donde se atienden esos casos. Con sesión y
	// el módulo Usuarios (mesa_ayuda_bandeja.go).
	a.routesHelpDeskTray(mux)

	// Autogestión de contraseña y desbloqueo desde el ingreso. Rutas públicas
	// (clave_autogestion.go).
	a.routesPasswordReset(mux)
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
