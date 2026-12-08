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
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/config"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/db"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/governance"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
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
	ID                 int64
	Username           string
	PasswordHash       string
	FullName           string
	Role               string
	TiendaID           *int64
	Tienda             *string
	RegionalID         *int64
	IsActive           bool
	MustChangePassword bool
	LockedUntil        *time.Time
}

type profile struct {
	ID                 int64   `json:"id"`
	Username           string  `json:"username"`
	FullName           string  `json:"full_name"`
	Role               string  `json:"role"`
	TiendaID           *int64  `json:"tienda_id"`
	Tienda             *string `json:"tienda"`
	RegionalID         *int64  `json:"regional_id"`
	MustChangePassword bool    `json:"must_change_password"`
	// MustSetCedula marca a los usuarios creados antes de que el ingreso fuera
	// con la cédula: deben registrarla una vez para seguir.
	MustSetCedula  bool     `json:"must_set_cedula"`
	CreatableRoles []string `json:"creatable_roles"`
}

type sessionResponse struct {
	AccessToken        string  `json:"access_token"`
	ExpiresAt          string  `json:"expires_at"`
	IdleTimeoutSeconds int     `json:"idle_timeout_seconds"`
	User               profile `json:"user"`
}

const userSelect = `
SELECT u.id, u.username, u.password_hash, u.full_name, u.role, u.tienda_id, t.label, t.parent_id,
       u.is_active, u.must_change_password, u.locked_until
  FROM users u LEFT JOIN catalog_items t ON t.id = u.tienda_id `

func scanUser(row pgx.Row) (userRecord, error) {
	var u userRecord
	err := row.Scan(&u.ID, &u.Username, &u.PasswordHash, &u.FullName, &u.Role, &u.TiendaID, &u.Tienda,
		&u.RegionalID, &u.IsActive, &u.MustChangePassword, &u.LockedUntil)
	return u, err
}

func (u userRecord) profile() profile {
	roles := auth.CreatableRoles(u.Role)
	if roles == nil {
		roles = []string{}
	}
	return profile{ID: u.ID, Username: u.Username, FullName: u.FullName, Role: u.Role, TiendaID: u.TiendaID,
		Tienda: u.Tienda, RegionalID: u.RegionalID, MustChangePassword: u.MustChangePassword,
		MustSetCedula: !governance.ValidCedula(u.Username), CreatableRoles: roles}
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (a *app) issue(w http.ResponseWriter, u userRecord, sessionID string) {
	token, exp, err := auth.Sign(a.guard.Secret(), auth.Claims{
		UserID: u.ID, Username: u.Username, FullName: u.FullName, Role: u.Role, TiendaID: u.TiendaID,
		SessionID: sessionID, MustChangePassword: u.MustChangePassword,
	}, a.cfg.accessTTL)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, "internal_error", "No se pudo emitir la sesión.")
		return
	}
	httpx.JSON(w, http.StatusOK, sessionResponse{
		AccessToken:        token,
		ExpiresAt:          exp.UTC().Format(time.RFC3339),
		IdleTimeoutSeconds: int(a.cfg.idleTimeout.Seconds()),
		User:               u.profile(),
	})
}

func (a *app) setRefreshCookie(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: refreshCookie, Value: value, Path: "/api/auth", MaxAge: maxAge,
		HttpOnly: true, Secure: a.cfg.cookieSecure, SameSite: http.SameSiteStrictMode,
	})
}

func (a *app) handleLogin(w http.ResponseWriter, r *http.Request) {
	if !a.limiter.allow(httpx.ClientIP(r)) {
		httpx.Error(w, http.StatusTooManyRequests, "too_many_requests", "Demasiados intentos. Espera un minuto e intenta de nuevo.")
		return
	}
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	ctx := r.Context()
	const invalid = "Cédula o contraseña incorrectas."
	username := governance.NormalizeUsername(in.Username)

	u, err := scanUser(a.pool.QueryRow(ctx, userSelect+"WHERE u.username = $1", username))
	if errors.Is(err, pgx.ErrNoRows) {
		_ = bcrypt.CompareHashAndPassword(dummyHash, []byte(in.Password))
		httpx.Error(w, http.StatusUnauthorized, "invalid_credentials", invalid)
		return
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if u.LockedUntil != nil && u.LockedUntil.After(time.Now()) {
		mins := int(math.Ceil(time.Until(*u.LockedUntil).Minutes()))
		httpx.Error(w, http.StatusLocked, "account_locked",
			fmt.Sprintf("Cuenta bloqueada por intentos fallidos. Intenta de nuevo en %d min o pide a tu supervisor que restablezca la contraseña.", mins))
		return
	}
	if len(in.Password) > governance.PasswordMaxLen ||
		bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(in.Password)) != nil {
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
		if locked {
			slog.Warn("cuenta bloqueada por intentos fallidos", "username", u.Username, "ip", httpx.ClientIP(r))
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
	err = a.pool.QueryRow(ctx, `
		WITH upd AS (
			UPDATE users SET failed_attempts = 0, locked_until = NULL, last_login_at = now()
			 WHERE id = $1::bigint)
		INSERT INTO user_sessions (user_id, refresh_token_hash, ip, user_agent, expires_at)
		VALUES ($1::bigint, $2, $3, $4, now() + make_interval(secs => $5::int))
		RETURNING id::text`,
		u.ID, hashToken(refresh), httpx.ClientIP(r), ua, int(a.cfg.absoluteTimeout.Seconds())).Scan(&sessionID)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	a.setRefreshCookie(w, refresh, int(a.cfg.absoluteTimeout.Seconds()))
	a.issue(w, u, sessionID)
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
	a.issue(w, u, sessionID)
}

func (a *app) handleLogout(w http.ResponseWriter, r *http.Request) {
	if ck, err := r.Cookie(refreshCookie); err == nil && ck.Value != "" && r.Header.Get(clientHeader) != "" {
		if _, err := a.pool.Exec(r.Context(),
			`UPDATE user_sessions SET revoked_at = now() WHERE refresh_token_hash = $1 AND revoked_at IS NULL`,
			hashToken(ck.Value)); err != nil {
			slog.Error("no se pudo revocar la sesión", "err", err)
		}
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
	httpx.JSON(w, http.StatusOK, u.profile())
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
	if len(in.CurrentPassword) > governance.PasswordMaxLen ||
		bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(in.CurrentPassword)) != nil {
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
	hash, err := bcrypt.GenerateFromPassword([]byte(in.NewPassword), bcryptCost)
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
	u.MustChangePassword = false
	a.issue(w, u, c.SessionID)
}

// handleSetCedula deja la cédula como usuario de ingreso de quien todavía entra
// con un usuario anterior (con letras). Se hace una sola vez y pide la
// contraseña actual. Después, una corrección la hace quien administra al usuario.
func (a *app) handleSetCedula(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	var in struct {
		Cedula          string `json:"cedula"`
		CurrentPassword string `json:"current_password"`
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
	if governance.ValidCedula(u.Username) {
		httpx.Error(w, http.StatusConflict, "cedula_already_set",
			"Tu usuario ya es tu cédula. Si quedó mal escrita, pide a tu supervisor que la corrija.")
		return
	}
	cedula := governance.NormalizeUsername(in.Cedula)
	if !governance.ValidCedula(cedula) {
		httpx.FieldErrors(w, map[string]string{"cedula": governance.CedulaRuleMessage})
		return
	}
	if len(in.CurrentPassword) > governance.PasswordMaxLen ||
		bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(in.CurrentPassword)) != nil {
		httpx.FieldErrors(w, map[string]string{"current_password": "La contraseña no es correcta."})
		return
	}
	if in.CurrentPassword == cedula {
		httpx.FieldErrors(w, map[string]string{"cedula": "Tu contraseña no puede ser igual a tu cédula. Cambia primero la contraseña."})
		return
	}
	_, err = a.pool.Exec(ctx, `UPDATE users SET username = $2 WHERE id = $1::bigint`, u.ID, cedula)
	if _, dup := db.IsUniqueViolation(err); dup {
		httpx.FieldErrors(w, map[string]string{"cedula": cedulaTaken})
		return
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	slog.Info("usuario de ingreso cambiado a cédula", "user_id", u.ID)
	u.Username = cedula
	a.issue(w, u, c.SessionID)
}

// bootstrapAdmin crea el primer Administrador a partir de variables de entorno
// si todavía no existe ninguno. Queda obligado a cambiar la contraseña.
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
	if !governance.ValidUsername(username) {
		return errors.New("BOOTSTRAP_ADMIN_USERNAME inválido: usa la cédula del administrador (solo números) o 3 a 40 caracteres entre letras minúsculas, números, punto, guion o guion bajo")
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
		slog.Info("administrador inicial creado", "username", username)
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
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
