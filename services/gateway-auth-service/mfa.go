package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"
	"rsc.io/qr"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/db"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/pii"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/totp"
)

// Verificación en dos pasos con una app autenticadora (TOTP).
//
// El ingreso queda en dos pasos para los usuarios cuyo rol la exige y que no
// están en la lista de exclusión (mfa_admin.go):
//
//  1. POST /api/auth/login con cédula y contraseña. Si son correctas no se
//     abre la sesión: se responde un reto firmado, válido unos minutos, que
//     prueba que la contraseña ya se verificó.
//  2. POST /api/auth/mfa/verify con el reto y el código de 6 dígitos de la app
//     (o un código de respaldo). Si es correcto se abre la sesión.
//
// La primera vez, el reto trae un secreto nuevo con su QR para enrolar el
// celular, y la sesión se abre en POST /api/auth/mfa/enroll cuando el usuario
// confirma un código. Ahí se guarda el secreto, cifrado con
// DATA_ENCRYPTION_KEY, y se entregan 10 códigos de respaldo de un solo uso, de
// los que solo queda la huella.
//
// Los códigos errados cuentan en su propio contador y, al llegar a
// LOGIN_MAX_ATTEMPTS, bloquean la cuenta LOGIN_LOCK_MINUTES, igual que la
// contraseña. Un código ya usado no vuelve a servir.

const (
	mfaIssuer     = "tipificador-mfa"
	mfaModeVerify = "verify"
	mfaModeEnroll = "enroll"
)

// mfaConfig es la configuración de la verificación en dos pasos.
type mfaConfig struct {
	// issuer es el nombre con el que la cuenta aparece en la app del celular.
	issuer string
	// challengeTTL es cuánto dura el reto entre la contraseña y el código.
	challengeTTL time.Duration
}

// mfaClaims es el contenido del reto. No sirve como token de acceso: lo firma
// la misma llave, pero con otro emisor, y auth.Parse lo rechaza.
type mfaClaims struct {
	UserID int64  `json:"uid"`
	Mode   string `json:"mode"`
	// Pending es el secreto propuesto para enrolar el celular, ya cifrado. Va
	// en el reto y no en la base para que cada ingreso muestre un QR nuevo y
	// nadie pueda leer un secreto a medio enrolar de otra persona.
	Pending string `json:"ps,omitempty"`
	// PasswordTag es una huella corta de la contraseña vigente: si la cambian
	// o la restablecen mientras tanto, el reto deja de servir.
	PasswordTag string `json:"pv"`
	jwt.RegisteredClaims
}

func passwordTag(hash string) string {
	sum := sha256.Sum256([]byte(hash))
	return hex.EncodeToString(sum[:8])
}

func (a *app) signChallenge(u userRecord, mode, pending string) (string, error) {
	now := time.Now()
	return jwt.NewWithClaims(jwt.SigningMethodHS256, mfaClaims{
		UserID: u.ID, Mode: mode, Pending: pending, PasswordTag: passwordTag(u.PasswordHash),
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    mfaIssuer,
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(a.mfa.challengeTTL)),
		},
	}).SignedString(a.guard.Secret())
}

func (a *app) parseChallenge(token, mode string) (*mfaClaims, error) {
	var c mfaClaims
	_, err := jwt.ParseWithClaims(token, &c, func(*jwt.Token) (any, error) { return a.guard.Secret(), nil },
		jwt.WithValidMethods([]string{"HS256"}), jwt.WithIssuer(mfaIssuer), jwt.WithExpirationRequired())
	if err != nil {
		return nil, err
	}
	if c.UserID <= 0 || c.Mode != mode || (mode == mfaModeEnroll && c.Pending == "") {
		return nil, errors.New("reto inválido")
	}
	return &c, nil
}

// mfaDefaultRequired es el estado inicial por rol: obligatoria para el
// Administrador, el Líder y el Back de Accesos, que son quienes administran
// usuarios. Debe coincidir con lo que siembran los pasos "verificación en dos
// pasos" y "rol Back de Accesos" de shared/dbschema.
var mfaDefaultRequired = []string{auth.RoleAdministrador, auth.RoleLider, auth.RoleBack}

// mfaRequiredExpr dice, en SQL, si a un usuario (u, con su fila s de
// mfa_role_settings) se le pide la verificación: siempre al Administrador,
// aunque por error quedara en la lista de exclusión, y a los demás si su rol
// la exige y no están en la lista. param es el parámetro con los roles que la
// exigen por defecto, por si a la tabla le faltara alguno.
func mfaRequiredExpr(param string) string {
	return `(u.role = 'ADMINISTRADOR' OR (COALESCE(s.required, u.role = ANY(` + param + `::text[]))
	AND NOT EXISTS (SELECT 1 FROM mfa_exclusions me WHERE me.user_id = u.id)))`
}

func (a *app) mfaRequired(ctx context.Context, userID int64) (bool, error) {
	var required bool
	err := a.pool.QueryRow(ctx, `
		SELECT `+mfaRequiredExpr("$2")+`
		  FROM users u LEFT JOIN mfa_role_settings s ON s.role = u.role
		 WHERE u.id = $1::bigint`, userID, mfaDefaultRequired).Scan(&required)
	return required, err
}

// mfaChallengeView es lo que recibe el navegador después de una contraseña
// correcta cuando hace falta el segundo paso.
type mfaChallengeView struct {
	Challenge string `json:"challenge"`
	// Mode: verify (pide el código) o enroll (primera vez: muestra el QR).
	Mode      string `json:"mode"`
	ExpiresIn int    `json:"expires_in"`
	FullName  string `json:"full_name"`
	// Solo al enrolar: el QR (imagen PNG en data URI), el enlace que contiene
	// y el secreto en grupos de 4 para escribirlo a mano si no se puede
	// escanear.
	QR         string `json:"qr,omitempty"`
	OtpauthURL string `json:"otpauth_url,omitempty"`
	Secret     string `json:"secret,omitempty"`
	Account    string `json:"account,omitempty"`
	// Issuer es el nombre con el que la cuenta aparece en la app.
	Issuer string `json:"issuer"`
}

// startMFA responde el reto del segundo paso.
func (a *app) startMFA(w http.ResponseWriter, r *http.Request, u userRecord) {
	view := mfaChallengeView{Mode: mfaModeVerify, ExpiresIn: int(a.mfa.challengeTTL.Seconds()), FullName: u.FullName,
		Issuer: a.mfa.issuer}
	pending := ""
	if !u.MFAEnrolled || u.MFASecret == nil {
		secret, err := totp.NewSecret()
		if err != nil {
			httpx.Internal(w, r, err)
			return
		}
		pending, err = a.cipher.Encrypt(pii.TOTPSecret, totp.EncodeSecret(secret))
		if err != nil {
			httpx.Internal(w, r, err)
			return
		}
		link := totp.URL(a.mfa.issuer, u.Username, secret)
		code, err := qr.Encode(link, qr.M)
		if err != nil {
			httpx.Internal(w, r, err)
			return
		}
		code.Scale = 6
		view.Mode = mfaModeEnroll
		view.QR = "data:image/png;base64," + base64.StdEncoding.EncodeToString(code.PNG())
		view.OtpauthURL = link
		view.Secret = totp.GroupSecret(totp.EncodeSecret(secret))
		view.Account = u.Username
	}
	challenge, err := a.signChallenge(u, view.Mode, pending)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	view.Challenge = challenge
	w.Header().Set("Cache-Control", "no-store")
	httpx.JSON(w, http.StatusOK, map[string]any{"mfa_required": true, "mfa": view})
}

// mfaAttempt carga y valida lo común a verificar y enrolar: el reto, el
// usuario y su estado. Si algo falla ya respondió y devuelve ok=false.
func (a *app) mfaAttempt(w http.ResponseWriter, r *http.Request, mode string) (userRecord, *mfaClaims, string, bool) {
	ip := httpx.ClientIP(r)
	if !a.loginAllowed(w, ip) {
		return userRecord{}, nil, "", false
	}
	var in struct {
		Challenge string `json:"challenge"`
		Code      string `json:"code"`
	}
	if !httpx.Decode(w, r, &in) {
		return userRecord{}, nil, "", false
	}
	expired := func() {
		httpx.Error(w, http.StatusUnauthorized, "mfa_challenge_expired",
			"Tu ingreso venció. Escribe de nuevo tu cédula y contraseña.")
	}
	c, err := a.parseChallenge(in.Challenge, mode)
	if err != nil {
		expired()
		return userRecord{}, nil, "", false
	}
	u, err := scanUser(a.pool.QueryRow(r.Context(), userSelect+"WHERE u.id = $1::bigint", c.UserID))
	if errors.Is(err, pgx.ErrNoRows) {
		expired()
		return userRecord{}, nil, "", false
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return userRecord{}, nil, "", false
	}
	if passwordTag(u.PasswordHash) != c.PasswordTag {
		expired()
		return userRecord{}, nil, "", false
	}
	if !u.IsActive {
		httpx.Error(w, http.StatusForbidden, "user_inactive", "Tu usuario está inactivo. Comunícate con tu supervisor.")
		return userRecord{}, nil, "", false
	}
	if accountLocked(w, u) {
		return userRecord{}, nil, "", false
	}
	return u, c, in.Code, true
}

// mfaFailed cuenta un código errado. Al llegar a LOGIN_MAX_ATTEMPTS bloquea la
// cuenta LOGIN_LOCK_MINUTES, como la contraseña.
func (a *app) mfaFailed(w http.ResponseWriter, r *http.Request, u userRecord) {
	ip := httpx.ClientIP(r)
	var locked bool
	err := a.pool.QueryRow(r.Context(), `
		UPDATE users
		   SET locked_until = CASE WHEN mfa_failed_attempts + 1 >= $2::int
		                           THEN now() + make_interval(secs => $3::int) ELSE locked_until END,
		       mfa_failed_attempts = CASE WHEN mfa_failed_attempts + 1 >= $2::int THEN 0 ELSE mfa_failed_attempts + 1 END
		 WHERE id = $1::bigint
		RETURNING locked_until IS NOT NULL AND locked_until > now()`,
		u.ID, a.cfg.maxAttempts, int(a.cfg.lockDuration.Seconds())).Scan(&locked)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	a.failures.Hit(ip)
	if locked {
		slog.Warn("cuenta bloqueada por códigos de verificación errados", "usuario", u.ID, "ip", ip)
		httpx.Error(w, http.StatusLocked, "account_locked",
			fmt.Sprintf("Cuenta bloqueada por %d intentos fallidos. Intenta de nuevo en %d min.",
				a.cfg.maxAttempts, int(a.cfg.lockDuration.Minutes())))
		return
	}
	httpx.Error(w, http.StatusUnauthorized, "invalid_mfa_code",
		"El código no es correcto. Revisa la app e intenta de nuevo con el código que se ve ahora.")
}

// handleMFAVerify es el segundo paso del ingreso de quien ya enroló su celular.
// Acepta el código de 6 dígitos de la app o un código de respaldo.
func (a *app) handleMFAVerify(w http.ResponseWriter, r *http.Request) {
	u, _, code, ok := a.mfaAttempt(w, r, mfaModeVerify)
	if !ok {
		return
	}
	ctx := r.Context()
	if !u.MFAEnrolled || u.MFASecret == nil {
		// Le reiniciaron la verificación mientras escribía el código.
		httpx.Error(w, http.StatusConflict, "mfa_enrollment_required",
			"Tu verificación en dos pasos fue reiniciada. Ingresa de nuevo para configurarla en tu celular.")
		return
	}

	if totp.LooksLikeCode(code) {
		plain, err := a.cipher.Decrypt(pii.TOTPSecret, *u.MFASecret)
		if err != nil {
			httpx.Internal(w, r, err)
			return
		}
		secret, err := totp.DecodeSecret(plain)
		if err != nil {
			httpx.Internal(w, r, err)
			return
		}
		step, valid := totp.Verify(secret, code, time.Now())
		if !valid {
			a.mfaFailed(w, r, u)
			return
		}
		// Un código sirve una sola vez: se acepta solo si su paso es posterior
		// al último usado. La condición va en la misma sentencia, así dos
		// ingresos simultáneos con el mismo código no pasan los dos.
		tag, err := a.pool.Exec(ctx, `
			UPDATE users SET mfa_last_step = $2::bigint
			 WHERE id = $1::bigint AND (mfa_last_step IS NULL OR mfa_last_step < $2::bigint)`, u.ID, step)
		if err != nil {
			httpx.Internal(w, r, err)
			return
		}
		if tag.RowsAffected() == 0 {
			httpx.Error(w, http.StatusUnauthorized, "mfa_code_used",
				"Ese código ya se usó. Espera a que la app muestre uno nuevo e intenta de nuevo.")
			return
		}
		a.startSession(w, r, u)
		return
	}

	backup := totp.NormalizeBackupCode(code)
	if backup == "" {
		a.mfaFailed(w, r, u)
		return
	}
	var remaining int
	used := false
	err := db.InTx(ctx, a.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE mfa_backup_codes SET used_at = now()
			 WHERE user_id = $1::bigint AND code_hash = $2 AND used_at IS NULL`,
			u.ID, a.cipher.Index(pii.BackupCode, backup))
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		used = true
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM mfa_backup_codes WHERE user_id = $1::bigint AND used_at IS NULL`,
			u.ID).Scan(&remaining); err != nil {
			return err
		}
		return mfaAudit(ctx, tx, mfaEvent{Actor: u.ID, Target: &u.ID, Accion: mfaCodigoRespaldo,
			Detalle: fmt.Sprintf("Quedan %d códigos de respaldo", remaining), IP: httpx.ClientIP(r)})
	})
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if !used {
		a.mfaFailed(w, r, u)
		return
	}
	slog.Info("ingreso con código de respaldo", "usuario", u.ID, "quedan", remaining)
	a.startSession(w, r, u, func(s *sessionResponse) { s.BackupCodesRemaining = &remaining })
}

// handleMFAEnroll es el segundo paso del primer ingreso con la verificación:
// confirma que el celular quedó enrolado con un código, guarda el secreto
// cifrado, crea los códigos de respaldo y abre la sesión.
func (a *app) handleMFAEnroll(w http.ResponseWriter, r *http.Request) {
	u, c, code, ok := a.mfaAttempt(w, r, mfaModeEnroll)
	if !ok {
		return
	}
	ctx := r.Context()
	if u.MFAEnrolled {
		httpx.Error(w, http.StatusConflict, "mfa_already_enrolled",
			"Tu verificación en dos pasos ya está configurada. Ingresa de nuevo con tu cédula y contraseña.")
		return
	}
	plain, err := a.cipher.Decrypt(pii.TOTPSecret, c.Pending)
	if err != nil {
		httpx.Error(w, http.StatusUnauthorized, "mfa_challenge_expired",
			"Tu ingreso venció. Escribe de nuevo tu cédula y contraseña.")
		return
	}
	secret, err := totp.DecodeSecret(plain)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	step, valid := totp.Verify(secret, code, time.Now())
	if !valid {
		a.mfaFailed(w, r, u)
		return
	}
	codes, err := totp.NewBackupCodes(totp.BackupCodes)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	enrolled := false
	err = db.InTx(ctx, a.pool, func(tx pgx.Tx) error {
		// Solo si sigue sin enrolar: si en otra pestaña ya lo hizo, no se pisa.
		tag, err := tx.Exec(ctx, `
			UPDATE users SET mfa_secret = $2, mfa_enrolled_at = now(), mfa_last_step = $3::bigint
			 WHERE id = $1::bigint AND mfa_enrolled_at IS NULL`, u.ID, c.Pending, step)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		enrolled = true
		if _, err := tx.Exec(ctx, `DELETE FROM mfa_backup_codes WHERE user_id = $1::bigint`, u.ID); err != nil {
			return err
		}
		for _, bc := range codes {
			if _, err := tx.Exec(ctx, `INSERT INTO mfa_backup_codes (user_id, code_hash) VALUES ($1::bigint, $2)`,
				u.ID, a.cipher.Index(pii.BackupCode, totp.NormalizeBackupCode(bc))); err != nil {
				return err
			}
		}
		return mfaAudit(ctx, tx, mfaEvent{Actor: u.ID, Target: &u.ID, Accion: mfaEnrolamiento,
			Detalle: fmt.Sprintf("%d códigos de respaldo nuevos", len(codes)), IP: httpx.ClientIP(r)})
	})
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if !enrolled {
		httpx.Error(w, http.StatusConflict, "mfa_already_enrolled",
			"Tu verificación en dos pasos ya está configurada. Ingresa de nuevo con tu cédula y contraseña.")
		return
	}
	slog.Info("verificación en dos pasos enrolada", "usuario", u.ID)
	u.MFAEnrolled = true
	w.Header().Set("Cache-Control", "no-store")
	a.startSession(w, r, u, func(s *sessionResponse) { s.BackupCodes = codes })
}
