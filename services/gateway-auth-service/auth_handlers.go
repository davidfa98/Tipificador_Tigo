package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/config"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/governance"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/sla"
)

const (
	refreshCookie = "tt_refresh"
	bcryptCost    = 12
	// Cabecera que el frontend envía en refresh/logout. Un formulario de otro
	// sitio no puede añadirla, lo que refuerza SameSite=Strict contra CSRF.
	clientHeader = "X-TT-Client"
)

// dummyHash iguala el tiempo de respuesta cuando el usuario no existe.
var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("contraseña-inexistente"), bcryptCost)

type userRecord struct {
	ID           int64
	Username     string
	PasswordHash string
	FullName     string
	Role         string
	TiendaID     *int64
	Tienda       *string
	RegionalID   *int64
	Regional     *string
	EntidadID    *int64
	Entidad      *string
	// Entidad de Call Center (ABAI, Emtelco, Tigo) y si es la general.
	EntidadCallID      *int64
	EntidadCall        *string
	EntidadCallGeneral bool
	IsActive           bool
	MustChangePassword bool
	LockedUntil        *time.Time
	// Verificación en dos pasos: el secreto TOTP cifrado y si ya se enroló.
	MFASecret   *string
	MFAEnrolled bool
}

type profile struct {
	ID       int64   `json:"id"`
	Username string  `json:"username"`
	FullName string  `json:"full_name"`
	Role     string  `json:"role"`
	TiendaID *int64  `json:"tienda_id"`
	Tienda   *string `json:"tienda"`
	// Regional: la de la tienda asignada. Es el alcance de los roles de tienda.
	RegionalID *int64  `json:"regional_id"`
	Regional   *string `json:"regional"`
	// Entidad: la operación a la que queda limitado un usuario de Call Center.
	// Sin entidad (null) es Mixto, que solo vale si MixtoEnabled.
	EntidadID *int64  `json:"entidad_id"`
	Entidad   *string `json:"entidad"`
	// MixtoEnabled indica si la entidad Mixto se puede asignar. Con false la
	// interfaz no la ofrece.
	// Entidad de Call Center del usuario (ABAI, Emtelco, Tigo). Con
	// EntidadCallGeneral en true, o sin ser de Call Center, ve todas las
	// entidades y puede filtrar por una; si no, solo ve la suya.
	EntidadCallID      *int64   `json:"entidad_call_id"`
	EntidadCall        *string  `json:"entidad_call"`
	EntidadCallGeneral bool     `json:"entidad_call_general"`
	MixtoEnabled       bool     `json:"mixto_enabled"`
	MustChangePassword bool     `json:"must_change_password"`
	CreatableRoles     []string `json:"creatable_roles"`
	// Semaforo: umbrales del semáforo de antigüedad que pinta la interfaz en
	// Gestión, Búsqueda e Informes.
	Semaforo sla.Config `json:"semaforo"`
	// Modules son los módulos que el rol puede usar según la matriz de permisos
	// vigente. La interfaz arma el menú con esta lista; el backend la hace
	// cumplir en cada petición.
	Modules []string `json:"modules"`
}

type sessionResponse struct {
	AccessToken        string  `json:"access_token"`
	ExpiresAt          string  `json:"expires_at"`
	IdleTimeoutSeconds int     `json:"idle_timeout_seconds"`
	User               profile `json:"user"`
	// BackupCodes son los códigos de respaldo recién creados al enrolarse en
	// la verificación en dos pasos. Se entregan esta única vez.
	BackupCodes []string `json:"backup_codes,omitempty"`
	// BackupCodesRemaining es cuántos códigos de respaldo le quedan a quien
	// acaba de ingresar con uno.
	BackupCodesRemaining *int `json:"backup_codes_remaining,omitempty"`
}

const userSelect = `
SELECT u.id, u.username, u.password_hash, u.full_name, u.role, u.tienda_id, t.label, t.parent_id, r.label,
       u.entidad_id, e.label, u.is_active, u.must_change_password, u.locked_until,
       u.mfa_secret, u.mfa_enrolled_at IS NOT NULL,
       u.entidad_call_id, ec.label, COALESCE(ec.alcance_general, FALSE)
  FROM users u
  LEFT JOIN catalog_items t ON t.id = u.tienda_id
  LEFT JOIN catalog_items r ON r.id = t.parent_id
  LEFT JOIN catalog_items e ON e.id = u.entidad_id
  LEFT JOIN catalog_items ec ON ec.id = u.entidad_call_id `

func scanUser(row pgx.Row) (userRecord, error) {
	var u userRecord
	err := row.Scan(&u.ID, &u.Username, &u.PasswordHash, &u.FullName, &u.Role, &u.TiendaID, &u.Tienda,
		&u.RegionalID, &u.Regional, &u.EntidadID, &u.Entidad, &u.IsActive, &u.MustChangePassword, &u.LockedUntil,
		&u.MFASecret, &u.MFAEnrolled, &u.EntidadCallID, &u.EntidadCall, &u.EntidadCallGeneral)
	return u, err
}

// profileOf arma el perfil con los módulos que la matriz vigente le da al rol.
func (a *app) profileOf(ctx context.Context, u userRecord) (profile, error) {
	matrix, err := a.guard.Permissions().Matrix(ctx)
	if err != nil {
		return profile{}, err
	}
	// Sin el módulo Usuarios el rol no crea a nadie. Es el caso de un Líder al
	// que el Administrador se lo haya quitado: la jerarquía de roles se lo
	// permitiría si se lo vuelve a activar.
	roles := []string{}
	if matrix.Allowed(u.Role, auth.ModuleUsuarios) {
		roles = append(roles, auth.CreatableRoles(u.Role)...)
	}
	return profile{ID: u.ID, Username: u.Username, FullName: u.FullName, Role: u.Role, TiendaID: u.TiendaID,
		Tienda: u.Tienda, RegionalID: u.RegionalID, Regional: u.Regional, EntidadID: u.EntidadID, Entidad: u.Entidad,
		EntidadCallID: u.EntidadCallID, EntidadCall: u.EntidadCall, EntidadCallGeneral: u.EntidadCallGeneral,
		MixtoEnabled: a.mixto, MustChangePassword: u.MustChangePassword, CreatableRoles: roles,
		Semaforo: sla.FromEnv(), Modules: matrix.Modules(u.Role)}, nil
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// issue entrega el token de acceso de la sesión. extra, si no es nil, completa
// la respuesta (por ejemplo, con los códigos de respaldo recién creados).
func (a *app) issue(w http.ResponseWriter, r *http.Request, u userRecord, sessionID string, extra ...func(*sessionResponse)) {
	prof, err := a.profileOf(r.Context(), u)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	token, exp, err := auth.Sign(a.guard.Secret(), auth.Claims{
		UserID: u.ID, Username: u.Username, FullName: u.FullName, Role: u.Role, TiendaID: u.TiendaID,
		SessionID: sessionID, MustChangePassword: u.MustChangePassword,
	}, a.cfg.accessTTL)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, "internal_error", "No se pudo emitir la sesión.")
		return
	}
	resp := sessionResponse{
		AccessToken:        token,
		ExpiresAt:          exp.UTC().Format(time.RFC3339),
		IdleTimeoutSeconds: int(a.cfg.idleTimeout.Seconds()),
		User:               prof,
	}
	for _, fn := range extra {
		fn(&resp)
	}
	httpx.JSON(w, http.StatusOK, resp)
}

func (a *app) setRefreshCookie(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: refreshCookie, Value: value, Path: "/api/auth", MaxAge: maxAge,
		HttpOnly: true, Secure: a.cfg.cookieSecure, SameSite: http.SameSiteStrictMode,
	})
}

// handleAuthConfig entrega al navegador, antes de iniciar sesión, lo que
// necesita para mostrar el ingreso: la llave pública de la verificación
// anti-bot, si está activa. No expone nada secreto.
func (a *app) handleAuthConfig(w http.ResponseWriter, _ *http.Request) {
	var siteKey *string
	if a.turnstile.enabled() {
		siteKey = &a.turnstile.siteKey
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"turnstile_site_key": siteKey})
}

// Barreras del ingreso contra bots y fuerza bruta, en el orden en que actúan:
//
//  1. Intentos por dirección IP y por minuto (LOGIN_RATE_PER_MINUTE).
//  2. Bloqueo temporal de la dirección IP que acumula ingresos fallidos, aunque
//     pruebe con cédulas distintas (LOGIN_IP_MAX_FAILURES, LOGIN_IP_BLOCK_MINUTES).
//  3. Verificación anti-bot (Turnstile), antes de mirar la contraseña.
//  4. Bloqueo de la cuenta tras varios intentos fallidos (LOGIN_MAX_ATTEMPTS,
//     LOGIN_LOCK_MINUTES), que vive en la base de datos.
//
// Si el rol del usuario exige la verificación en dos pasos (y no está en la
// lista de exclusión), una contraseña correcta no abre la sesión: responde
// mfa_required con un reto de pocos minutos y la sesión se abre en
// /api/auth/mfa/verify o, la primera vez, en /api/auth/mfa/enroll (mfa.go).
func (a *app) handleLogin(w http.ResponseWriter, r *http.Request) {
	ip := httpx.ClientIP(r)
	if !a.loginAllowed(w, ip) {
		return
	}
	var in struct {
		Username       string `json:"username"`
		Password       string `json:"password"`
		TurnstileToken string `json:"turnstile_token"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	ctx := r.Context()
	if a.turnstile.enabled() {
		ok, err := a.turnstile.verify(ctx, in.TurnstileToken, ip)
		if err != nil {
			slog.Error("no se pudo verificar turnstile", "err", err)
			httpx.Error(w, http.StatusServiceUnavailable, "bot_check_unavailable",
				"No se pudo completar la verificación de seguridad. Intenta de nuevo en un momento.")
			return
		}
		if !ok {
			httpx.Error(w, http.StatusForbidden, "bot_check_failed",
				"No pudimos verificar que eres una persona. Completa la verificación e intenta de nuevo.")
			return
		}
	}
	const invalid = "Cédula o contraseña incorrectas."
	// Solo se ingresa con la cédula. Lo que no tenga forma de cédula se rechaza
	// sin consultar la base, con la misma respuesta y el mismo tiempo que un
	// usuario inexistente.
	username := governance.NormalizeUsername(in.Username)
	if !governance.ValidCedula(username) {
		if _, busy := a.passwords.matches(ctx, dummyHash, in.Password); busy {
			loginBusy(w)
			return
		}
		a.failures.Hit(ip)
		httpx.Error(w, http.StatusUnauthorized, "invalid_credentials", invalid)
		return
	}

	u, err := scanUser(a.pool.QueryRow(ctx, userSelect+"WHERE u.username = $1", username))
	if errors.Is(err, pgx.ErrNoRows) {
		// Una cédula que no existe recibe las mismas respuestas que una
		// cuenta real, incluido el bloqueo tras varios intentos: quien prueba
		// cédulas no puede distinguir cuáles están registradas.
		if a.unknownLocked(w, username) {
			return
		}
		if _, busy := a.passwords.matches(ctx, dummyHash, in.Password); busy {
			loginBusy(w)
			return
		}
		a.failures.Hit(ip)
		if a.unknown != nil {
			a.unknown.Hit(username)
			if blocked, _ := a.unknown.Blocked(username); blocked {
				httpx.Error(w, http.StatusLocked, "account_locked",
					fmt.Sprintf("Cuenta bloqueada por %d intentos fallidos. Intenta de nuevo en %d min.",
						a.cfg.maxAttempts, int(a.cfg.lockDuration.Minutes())))
				return
			}
		}
		httpx.Error(w, http.StatusUnauthorized, "invalid_credentials", invalid)
		return
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if accountLocked(w, u) {
		return
	}
	// Las contraseñas se verifican por turnos (ver passwordGate). Sin turno no
	// se llegó a mirar la contraseña: no cuenta como intento fallido.
	matches := false
	if len(in.Password) <= governance.PasswordMaxLen {
		var busy bool
		if matches, busy = a.passwords.matches(ctx, []byte(u.PasswordHash), in.Password); busy {
			loginBusy(w)
			return
		}
	}
	if !matches {
		var locked bool
		err := a.pool.QueryRow(ctx, `
			UPDATE users
			   SET locked_until = CASE WHEN failed_attempts + 1 >= $2::int
			                           THEN now() + make_interval(secs => $3::int) ELSE locked_until END,
			       failed_attempts = CASE WHEN failed_attempts + 1 >= $2::int THEN 0 ELSE failed_attempts + 1 END
			 WHERE id = $1::bigint
			RETURNING locked_until IS NOT NULL AND locked_until > now()`,
			u.ID, a.cfg.maxAttempts, int(a.cfg.lockDuration.Seconds())).Scan(&locked)
		if err != nil {
			httpx.Internal(w, r, err)
			return
		}
		a.failures.Hit(ip)
		if locked {
			slog.Warn("cuenta bloqueada por intentos fallidos", "usuario", u.ID, "ip", ip)
			httpx.Error(w, http.StatusLocked, "account_locked",
				fmt.Sprintf("Cuenta bloqueada por %d intentos fallidos. Intenta de nuevo en %d min.",
					a.cfg.maxAttempts, int(a.cfg.lockDuration.Minutes())))
			return
		}
		httpx.Error(w, http.StatusUnauthorized, "invalid_credentials", invalid)
		return
	}
	if !u.IsActive {
		httpx.Error(w, http.StatusForbidden, "user_inactive", "Tu usuario está inactivo. Comunícate con tu supervisor.")
		return
	}
	required, err := a.mfaRequired(ctx, u.ID)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if required {
		// La contraseña fue correcta: sus intentos fallidos vuelven a cero. Los
		// del código no, para que volver a escribir la contraseña no dé más
		// oportunidades de adivinarlo.
		if _, err := a.pool.Exec(ctx, `UPDATE users SET failed_attempts = 0 WHERE id = $1::bigint`, u.ID); err != nil {
			httpx.Internal(w, r, err)
			return
		}
		a.startMFA(w, r, u)
		return
	}
	a.startSession(w, r, u)
}

// loginAllowed aplica las dos primeras barreras del ingreso, por dirección IP.
// Las usan la contraseña y el código de la verificación en dos pasos.
func (a *app) loginAllowed(w http.ResponseWriter, ip string) bool {
	if !a.limiter.Allow(ip) {
		httpx.Error(w, http.StatusTooManyRequests, "too_many_requests", "Demasiados intentos. Espera un minuto e intenta de nuevo.")
		return false
	}
	if blocked, wait := a.failures.Blocked(ip); blocked {
		mins := max(1, int(math.Ceil(wait.Minutes())))
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
		httpx.Error(w, http.StatusTooManyRequests, "too_many_failures",
			fmt.Sprintf("Demasiados ingresos fallidos desde esta red. Intenta de nuevo en %d min.", mins))
		return false
	}
	return true
}

// lockedMessage es lo que se le dice a quien intenta ingresar con una cuenta
// bloqueada.
func lockedMessage(wait time.Duration) string {
	return fmt.Sprintf("Cuenta bloqueada por intentos fallidos. Intenta de nuevo en %d min o pide a tu supervisor que solicite el restablecimiento de la contraseña.",
		int(math.Ceil(wait.Minutes())))
}

// unknownLocked responde 423, igual que accountLocked, cuando una cédula que
// no existe ya acumuló los intentos que bloquean una cuenta real.
func (a *app) unknownLocked(w http.ResponseWriter, username string) bool {
	if a.unknown == nil {
		return false
	}
	blocked, wait := a.unknown.Blocked(username)
	if blocked {
		httpx.Error(w, http.StatusLocked, "account_locked", lockedMessage(wait))
	}
	return blocked
}

// accountLocked responde 423 si la cuenta está bloqueada por intentos fallidos.
func accountLocked(w http.ResponseWriter, u userRecord) bool {
	if u.LockedUntil == nil || !u.LockedUntil.After(time.Now()) {
		return false
	}
	httpx.Error(w, http.StatusLocked, "account_locked", lockedMessage(time.Until(*u.LockedUntil)))
	return true
}

// startSession abre la sesión de un usuario que ya pasó todas las barreras del
// ingreso: reinicia sus intentos fallidos, crea la sesión con su cookie de
// renovación y entrega el token de acceso.
func (a *app) startSession(w http.ResponseWriter, r *http.Request, u userRecord, extra ...func(*sessionResponse)) {
	ctx := r.Context()
	ip := httpx.ClientIP(r)
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		httpx.Internal(w, r, err)
		return
	}
	refresh := base64.RawURLEncoding.EncodeToString(raw)
	ua := r.UserAgent()
	if len(ua) > 300 {
		ua = ua[:300]
	}
	var sessionID string
	err := a.pool.QueryRow(ctx, `
		WITH upd AS (
			UPDATE users SET failed_attempts = 0, mfa_failed_attempts = 0, locked_until = NULL, last_login_at = now()
			 WHERE id = $1::bigint)
		INSERT INTO user_sessions (user_id, refresh_token_hash, ip, user_agent, expires_at)
		VALUES ($1::bigint, $2, $3, $4, now() + make_interval(secs => $5::int))
		RETURNING id::text`,
		u.ID, hashToken(refresh), ip, ua, int(a.cfg.absoluteTimeout.Seconds())).Scan(&sessionID)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	a.setRefreshCookie(w, refresh, int(a.cfg.absoluteTimeout.Seconds()))
	a.issue(w, r, u, sessionID, extra...)
}

// handleRefresh renueva el token de acceso mientras la sesión siga viva: no
// revocada, dentro del tope absoluto y sin superar el tiempo de inactividad.
func (a *app) handleRefresh(w http.ResponseWriter, r *http.Request) {
	fail := func() {
		a.setRefreshCookie(w, "", -1)
		httpx.Error(w, http.StatusUnauthorized, "session_expired", "Tu sesión venció. Inicia sesión de nuevo.")
	}
	ck, err := r.Cookie(refreshCookie)
	if err != nil || ck.Value == "" || r.Header.Get(clientHeader) == "" {
		fail()
		return
	}
	ctx := r.Context()
	var sessionID string
	var userID int64
	err = a.pool.QueryRow(ctx, `
		UPDATE user_sessions SET last_seen_at = now()
		 WHERE refresh_token_hash = $1 AND revoked_at IS NULL AND expires_at > now()
		   AND last_seen_at > now() - make_interval(secs => $2::int)
		RETURNING id::text, user_id`,
		hashToken(ck.Value), int(a.cfg.idleTimeout.Seconds())).Scan(&sessionID, &userID)
	if errors.Is(err, pgx.ErrNoRows) {
		fail()
		return
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	u, err := scanUser(a.pool.QueryRow(ctx, userSelect+"WHERE u.id = $1::bigint", userID))
	if err != nil || !u.IsActive {
		fail()
		return
	}
	a.issue(w, r, u, sessionID)
}

func (a *app) handleLogout(w http.ResponseWriter, r *http.Request) {
	if ck, err := r.Cookie(refreshCookie); err == nil && ck.Value != "" && r.Header.Get(clientHeader) != "" {
		if _, err := a.pool.Exec(r.Context(),
			`UPDATE user_sessions SET revoked_at = now() WHERE refresh_token_hash = $1 AND revoked_at IS NULL`,
			hashToken(ck.Value)); err != nil {
			slog.Error("no se pudo revocar la sesión", "err", err)
		}
		a.sessions.Forget()
	}
	a.setRefreshCookie(w, "", -1)
	w.WriteHeader(http.StatusNoContent)
}

func (a *app) handleMe(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	u, err := scanUser(a.pool.QueryRow(r.Context(), userSelect+"WHERE u.id = $1::bigint", c.UserID))
	if err != nil || !u.IsActive {
		httpx.Error(w, http.StatusUnauthorized, "unauthorized", "Sesión inválida o vencida. Inicia sesión de nuevo.")
		return
	}
	prof, err := a.profileOf(r.Context(), u)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, prof)
}

func (a *app) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	var in struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	ctx := r.Context()
	u, err := scanUser(a.pool.QueryRow(ctx, userSelect+"WHERE u.id = $1::bigint", c.UserID))
	if err != nil || !u.IsActive {
		httpx.Error(w, http.StatusUnauthorized, "unauthorized", "Sesión inválida o vencida. Inicia sesión de nuevo.")
		return
	}
	matches := false
	if len(in.CurrentPassword) <= governance.PasswordMaxLen {
		var busy bool
		if matches, busy = a.passwords.matches(ctx, []byte(u.PasswordHash), in.CurrentPassword); busy {
			loginBusy(w)
			return
		}
	}
	if !matches {
		httpx.FieldErrors(w, map[string]string{"current_password": "La contraseña actual no es correcta."})
		return
	}
	if msg := governance.ValidatePassword(in.NewPassword, u.Username); msg != "" {
		httpx.FieldErrors(w, map[string]string{"new_password": msg})
		return
	}
	if in.NewPassword == in.CurrentPassword {
		httpx.FieldErrors(w, map[string]string{"new_password": "La nueva contraseña debe ser distinta a la actual."})
		return
	}
	hash, busy, err := a.passwords.hash(ctx, in.NewPassword)
	if busy {
		loginBusy(w)
		return
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	// Se cierran las demás sesiones del usuario; la actual continúa.
	_, err = a.pool.Exec(ctx, `
		WITH upd AS (
			UPDATE users SET password_hash = $2, must_change_password = FALSE, password_changed_at = now()
			 WHERE id = $1::bigint)
		UPDATE user_sessions SET revoked_at = now()
		 WHERE user_id = $1::bigint AND revoked_at IS NULL AND id::text <> $3`,
		u.ID, string(hash), c.SessionID)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	a.sessions.Forget()
	u.MustChangePassword = false
	a.issue(w, r, u, c.SessionID)
}

// bootstrapAdmin crea el primer Administrador a partir de variables de entorno
// si todavía no existe ninguno. Queda obligado a cambiar la contraseña. Mientras
// exista un Administrador las variables no se leen ni se validan.
func (a *app) bootstrapAdmin(ctx context.Context) error {
	username := governance.NormalizeUsername(config.Get("BOOTSTRAP_ADMIN_USERNAME", ""))
	password := config.Get("BOOTSTRAP_ADMIN_PASSWORD", "")
	if username == "" || password == "" {
		return nil
	}
	var exists bool
	if err := a.pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM users WHERE role = 'ADMINISTRADOR')`).Scan(&exists); err != nil {
		return fmt.Errorf("no se pudo verificar el administrador inicial (¿ya ejecutaste database/schema.sql?): %w", err)
	}
	if exists {
		return nil
	}
	if !governance.ValidCedula(username) {
		return errors.New("BOOTSTRAP_ADMIN_USERNAME inválido: escribe la cédula del administrador, solo números (5 a 12 dígitos)")
	}
	if msg := governance.ValidatePassword(password, username); msg != "" {
		return fmt.Errorf("BOOTSTRAP_ADMIN_PASSWORD inválida: %s", msg)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	if err != nil {
		return err
	}
	_, err = a.pool.Exec(ctx, `
		INSERT INTO users (username, password_hash, full_name, role, must_change_password)
		VALUES ($1, $2, 'Administrador', 'ADMINISTRADOR', TRUE)
		ON CONFLICT (username) DO NOTHING`, username, string(hash))
	if err == nil {
		slog.Info("administrador inicial creado")
	}
	return err
}

// cleanupSessionsLoop borra cada hora las sesiones vencidas o revocadas hace más de un día.
func (a *app) cleanupSessionsLoop(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		if _, err := a.pool.Exec(ctx, `
			DELETE FROM user_sessions
			 WHERE expires_at < now() - interval '1 day' OR revoked_at < now() - interval '1 day'`); err != nil {
			slog.Error("limpieza de sesiones", "err", err)
		}
		a.cleanupPasswordResets(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
