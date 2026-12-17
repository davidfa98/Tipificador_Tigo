package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/config"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/db"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/governance"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/pii"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/ratelimit"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/totp"
)

// Autogestión de contraseña y desbloqueo desde el ingreso.
//
// Quien olvidó su contraseña o quedó bloqueado escribe su cédula y recibe, en
// el correo que tiene registrado, un enlace para crear una contraseña nueva.
// Nadie de la mesa de ayuda interviene.
//
// Reglas de seguridad:
//
//   - La respuesta a la solicitud es siempre la misma, exista o no la cédula,
//     tenga o no correo, esté activa o no, y haya o no superado el límite: así
//     no se puede averiguar qué cédulas están registradas. Tampoco por el
//     tiempo de respuesta: lo que depende de la cuenta (buscarla, crear el
//     enlace, enviar el correo) ocurre después de responder.
//   - El enlace lleva un token aleatorio de 256 bits. En la base solo queda su
//     huella SHA-256: quien lea la base no puede usar un enlace. Va en el
//     fragmento de la dirección (#token=...), que el navegador no envía al
//     servidor ni queda en los registros de acceso.
//   - El enlace sirve una sola vez, vence en PASSWORD_RESET_MINUTES (15) y se
//     anula al pedir otro. Usarlo es una sola sentencia condicionada: dos
//     intentos simultáneos con el mismo enlace no pasan los dos.
//   - Límite de PASSWORD_RESET_PER_HOUR (3) solicitudes por cédula y de
//     PASSWORD_RESET_IP_PER_HOUR (20) por dirección IP en una hora. Se cuenta
//     en la base, así que vale para todas las copias del servicio.
//   - La contraseña nueva cumple las mismas reglas de siempre. Quien tiene
//     enrolada la verificación en dos pasos debe dar además el código de su
//     app: el correo solo no alcanza para entrar a su cuenta.
//   - Al cambiarla se cierran todas las sesiones del usuario, se levanta el
//     bloqueo por intentos fallidos y se le avisa por correo.
//   - Todo queda en password_reset_audit, con la cédula como huella.
//
// Los correos salen por la misma plataforma (Resend) y con la misma plantilla
// de la mesa de ayuda. No pasan por su cola porque el enlace no se puede
// guardar: se envían en segundo plano con unos pocos reintentos.

// Acciones de la auditoría. Deben coincidir con password_reset_audit_accion_chk.
const (
	resetSolicitud      = "SOLICITUD"
	resetLimite         = "SOLICITUD_LIMITE"
	resetEnviado        = "ENLACE_ENVIADO"
	resetEnvioFallido   = "ENVIO_FALLIDO"
	resetSinCorreo      = "SIN_CORREO"
	resetSinUsuario     = "SIN_USUARIO"
	resetInactivo       = "USUARIO_INACTIVO"
	resetEnlaceInvalido = "ENLACE_INVALIDO"
	resetMFAFallida     = "VERIFICACION_FALLIDA"
	resetCambiada       = "CONTRASENA_CAMBIADA"
	resetDesbloqueada   = "CUENTA_DESBLOQUEADA"
)

// resetRequestedMessage es la única respuesta a una solicitud de enlace.
const resetRequestedMessage = "Si la cédula tiene un correo registrado, te llegará un enlace para crear tu " +
	"contraseña nueva. Vence en %d minutos. Si no te llega o no tienes correo registrado, escribe a la mesa de ayuda."

const resetInvalidLink = "El enlace no es válido o ya venció. Pide uno nuevo desde la pantalla de ingreso."

// resetMailBackoff es la espera antes de cada intento de envío de un correo.
var resetMailBackoff = []time.Duration{0, 2 * time.Second, 6 * time.Second}

type passwordReset struct {
	ttl time.Duration
	// perCedula y perIP son los topes de solicitudes en una hora.
	perCedula, perIP int
	// mfaAttempts es cuántos códigos de verificación errados aguanta un enlace
	// antes de anularse.
	mfaAttempts int
	// attempts limita, por dirección IP, las comprobaciones y los usos de
	// enlaces: nadie puede probar tokens en masa.
	attempts *ratelimit.Limiter
	// async ejecuta lo que ocurre después de responder. Las pruebas lo
	// reemplazan para esperar a que termine.
	async func(func())
}

func newPasswordReset() *passwordReset {
	return &passwordReset{
		ttl:         config.Minutes("PASSWORD_RESET_MINUTES", 15),
		perCedula:   config.Int("PASSWORD_RESET_PER_HOUR", 3),
		perIP:       config.Int("PASSWORD_RESET_IP_PER_HOUR", 20),
		mfaAttempts: 5,
		attempts:    ratelimit.New(config.Int("PASSWORD_RESET_ATTEMPTS_PER_MINUTE", 20), time.Minute),
		async:       func(f func()) { go f() },
	}
}

func (a *app) routesPasswordReset(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/auth/password/forgot", a.handlePasswordForgot)
	mux.HandleFunc("POST /api/auth/password/reset/validate", a.handlePasswordResetValidate)
	mux.HandleFunc("POST /api/auth/password/reset", a.handlePasswordReset)
}

// resetEvent es un renglón de la auditoría.
type resetEvent struct {
	UserID  *int64
	Cedula  string
	Accion  string
	Detalle string
	IP      string
}

func (a *app) resetAudit(ctx context.Context, q execer, e resetEvent) error {
	// Cada desenlace queda también en los registros del servicio, sin la
	// cédula ni el correo: así se ve en los Runtime Logs qué pasó con una
	// solicitud sin tener que consultar la base.
	var uid any
	if e.UserID != nil {
		uid = *e.UserID
	}
	slog.Info("recuperación de contraseña", "resultado", e.Accion, "detalle", e.Detalle, "usuario", uid)
	var cedulaHash, detalle, ip *string
	if e.Cedula != "" {
		h := a.cipher.Index(pii.Document, e.Cedula)
		cedulaHash = &h
	}
	if e.Detalle != "" {
		d := clipRunes(e.Detalle, 300)
		detalle = &d
	}
	if e.IP != "" {
		v := clipRunes(e.IP, 64)
		ip = &v
	}
	_, err := q.Exec(ctx, `
		INSERT INTO password_reset_audit (user_id, cedula_hash, accion, detalle, ip)
		VALUES ($1::bigint, $2, $3, $4, $5)`, e.UserID, cedulaHash, e.Accion, detalle, ip)
	return err
}

// resetLog deja el evento en la auditoría sin interrumpir a nadie si falla.
func (a *app) resetLog(ctx context.Context, e resetEvent) {
	if err := a.resetAudit(ctx, a.pool, e); err != nil {
		slog.Error("no se pudo registrar la auditoría de autogestión de contraseña", "accion", e.Accion, "err", err)
	}
}

func clipRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// publicPost valida lo común a las tres rutas públicas: la cabecera que un
// formulario de otro sitio no puede poner y, si limit, el tope de intentos por
// dirección IP. Indica si se puede seguir.
func (a *app) publicPost(w http.ResponseWriter, r *http.Request, limit bool) (string, bool) {
	if r.Header.Get(clientHeader) == "" {
		httpx.Error(w, http.StatusBadRequest, "invalid_request", "Solicitud inválida.")
		return "", false
	}
	ip := httpx.ClientIP(r)
	if limit && !a.resets.attempts.Allow(ip) {
		w.Header().Set("Retry-After", "60")
		httpx.Error(w, http.StatusTooManyRequests, "too_many_requests", "Demasiados intentos. Espera un minuto e intenta de nuevo.")
		return "", false
	}
	return ip, true
}

// handlePasswordForgot recibe la cédula y responde siempre lo mismo.
func (a *app) handlePasswordForgot(w http.ResponseWriter, r *http.Request) {
	ip, ok := a.publicPost(w, r, false)
	if !ok {
		return
	}
	var in struct {
		Cedula         string `json:"cedula"`
		TurnstileToken string `json:"turnstile_token"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	ctx := r.Context()
	if a.turnstile.enabled() {
		passed, err := a.turnstile.verify(ctx, in.TurnstileToken, ip)
		if err != nil {
			slog.Error("no se pudo verificar turnstile", "err", err)
			httpx.Error(w, http.StatusServiceUnavailable, "bot_check_unavailable",
				"No se pudo completar la verificación de seguridad. Intenta de nuevo en un momento.")
			return
		}
		if !passed {
			httpx.Error(w, http.StatusForbidden, "bot_check_failed",
				"No pudimos verificar que eres una persona. Completa la verificación e intenta de nuevo.")
			return
		}
	}
	// El formato se valida sin mirar la base: no dice nada de quién existe.
	cedula := governance.NormalizeUsername(in.Cedula)
	if !governance.ValidCedula(cedula) {
		httpx.FieldErrors(w, map[string]string{"cedula": governance.CedulaRuleMessage})
		return
	}
	allowed, err := a.resetAllowed(ctx, cedula, ip)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if allowed {
		// Lo que depende de la cuenta ocurre después de responder, con su
		// propio plazo: el tiempo de respuesta no delata si la cédula existe.
		a.resets.async(func() {
			bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
			defer cancel()
			a.sendResetLink(bg, cedula, ip)
		})
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"message": fmt.Sprintf(resetRequestedMessage, int(a.resets.ttl.Minutes())),
	})
}

// resetAllowed registra la solicitud y dice si cabe en los topes por cédula y
// por dirección IP de la última hora. Cuenta y anota bajo un candado por
// cédula y otro por IP, para que dos solicitudes simultáneas no pasen las dos
// por encima del tope. Vale igual para una cédula que no existe.
func (a *app) resetAllowed(ctx context.Context, cedula, ip string) (bool, error) {
	hash := a.cipher.Index(pii.Document, cedula)
	allowed := false
	err := db.InTx(ctx, a.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			SELECT pg_advisory_xact_lock(hashtextextended('clave:cedula:' || $1::text, 0)),
			       pg_advisory_xact_lock(hashtextextended('clave:ip:' || $2::text, 0))`, hash, ip); err != nil {
			return err
		}
		var porCedula, porIP int
		if err := tx.QueryRow(ctx, `
			SELECT (SELECT count(*) FROM password_reset_audit
			         WHERE accion = 'SOLICITUD' AND cedula_hash = $1 AND created_at > now() - interval '1 hour'),
			       (SELECT count(*) FROM password_reset_audit
			         WHERE accion = 'SOLICITUD' AND ip = $2 AND created_at > now() - interval '1 hour')`,
			hash, ip).Scan(&porCedula, &porIP); err != nil {
			return err
		}
		e := resetEvent{Cedula: cedula, IP: ip, Accion: resetSolicitud}
		switch {
		case porCedula >= a.resets.perCedula:
			e.Accion, e.Detalle = resetLimite, "Tope de solicitudes por cédula en una hora"
		case porIP >= a.resets.perIP:
			e.Accion, e.Detalle = resetLimite, "Tope de solicitudes por dirección IP en una hora"
		default:
			allowed = true
		}
		return a.resetAudit(ctx, tx, e)
	})
	return allowed, err
}

// newResetToken crea el token del enlace y su huella.
func newResetToken() (token, hash string, err error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", "", err
	}
	token = base64.RawURLEncoding.EncodeToString(buf)
	return token, hashToken(token), nil
}

// sendResetLink busca la cuenta y, si tiene correo, crea el enlace y lo envía.
// Cada desenlace queda en la auditoría; ninguno llega a quien hizo la
// solicitud.
func (a *app) sendResetLink(ctx context.Context, cedula, ip string) {
	var userID int64
	var fullName string
	var active bool
	var email *string
	err := a.pool.QueryRow(ctx, `SELECT id, full_name, is_active, email FROM users WHERE username = $1`, cedula).
		Scan(&userID, &fullName, &active, &email)
	e := resetEvent{Cedula: cedula, IP: ip}
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		e.Accion = resetSinUsuario
	case err != nil:
		slog.Error("autogestión de contraseña: no se pudo leer la cuenta", "err", err)
		return
	case !active:
		e.UserID, e.Accion = &userID, resetInactivo
	case email == nil:
		e.UserID, e.Accion = &userID, resetSinCorreo
	case !a.mailer.enabled():
		e.UserID, e.Accion, e.Detalle = &userID, resetEnvioFallido, "El envío de correos no está configurado: falta RESEND_API_KEY"
	case a.mailCfg.appURL == "":
		e.UserID, e.Accion, e.Detalle = &userID, resetEnvioFallido, "No se puede armar el enlace: falta APP_PUBLIC_URL"
	}
	if e.Accion != "" {
		a.resetLog(ctx, e)
		return
	}
	e.UserID = &userID
	to, err := a.cipher.Decrypt(pii.Email, *email)
	if err != nil {
		slog.Error("autogestión de contraseña: no se pudo descifrar el correo", "usuario", userID, "err", err)
		return
	}
	token, hash, err := newResetToken()
	if err != nil {
		slog.Error("autogestión de contraseña: no se pudo crear el enlace", "err", err)
		return
	}
	// Pedir un enlace anula el anterior: queda uno solo vigente por usuario.
	var resetID int64
	// El candado por usuario pone en fila dos solicitudes simultáneas de la
	// misma cuenta: sin él, las dos intentarían dejar su enlace como el vigente.
	err = db.InTx(ctx, a.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx,
			`SELECT pg_advisory_xact_lock(hashtextextended('clave:usuario:' || $1::bigint::text, 0))`, userID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE password_resets SET revoked_at = now()
			 WHERE user_id = $1::bigint AND used_at IS NULL AND revoked_at IS NULL`, userID); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `
			INSERT INTO password_resets (user_id, token_hash, ip, expires_at)
			VALUES ($1::bigint, $2, $3, now() + make_interval(secs => $4::int)) RETURNING id`,
			userID, hash, clipRunes(ip, 64), int(a.resets.ttl.Seconds())).Scan(&resetID)
	})
	if err != nil {
		slog.Error("autogestión de contraseña: no se pudo guardar el enlace", "usuario", userID, "err", err)
		return
	}
	msg, err := renderResetMail(fullName, a.mailCfg.appURL+"/restablecer#token="+token, a.resets.ttl)
	if err == nil {
		msg.To, msg.IdempotencyKey = to, fmt.Sprintf("clave-enlace-%d", resetID)
		err = a.sendMail(ctx, msg)
	}
	if err != nil {
		// Un enlace que no llegó no debe quedar vivo.
		if _, rerr := a.pool.Exec(ctx, `
			UPDATE password_resets SET revoked_at = now() WHERE id = $1::bigint AND used_at IS NULL AND revoked_at IS NULL`,
			resetID); rerr != nil {
			slog.Error("autogestión de contraseña: no se pudo anular el enlace", "err", rerr)
		}
		slog.Error("autogestión de contraseña: no se pudo enviar el enlace", "usuario", userID, "err", err)
		e.Accion, e.Detalle = resetEnvioFallido, err.Error()
		a.resetLog(ctx, e)
		return
	}
	e.Accion = resetEnviado
	a.resetLog(ctx, e)
}

// sendMail envía un correo con unos pocos reintentos. Un rechazo definitivo
// del proveedor (dirección inválida) no se reintenta.
func (a *app) sendMail(ctx context.Context, m mailMessage) error {
	if !a.mailer.enabled() {
		return errors.New("el envío de correos no está configurado")
	}
	var err error
	for _, wait := range resetMailBackoff {
		if wait > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
		}
		if _, err = a.mailer.sender.Send(ctx, m); err == nil {
			return nil
		}
		var me *mailError
		if errors.As(err, &me) && me.permanent() {
			return err
		}
	}
	return err
}

func renderMail(d mailData) (mailMessage, error) {
	var html, text bytes.Buffer
	if err := mailHTML.Execute(&html, d); err != nil {
		return mailMessage{}, err
	}
	if err := mailText.Execute(&text, d); err != nil {
		return mailMessage{}, err
	}
	return mailMessage{Subject: d.Asunto, HTML: html.String(), Text: text.String()}, nil
}

// renderResetMail arma el correo con el enlace.
func renderResetMail(nombre, link string, ttl time.Duration) (mailMessage, error) {
	mins := int(ttl.Minutes())
	return renderMail(mailData{
		Asunto:  "Crea tu contraseña nueva",
		Resumen: fmt.Sprintf("Enlace para crear tu contraseña nueva. Vence en %d minutos.", mins),
		Titulo:  "Crea tu contraseña nueva",
		Acento:  colorCian,
		Nombre:  nombre,
		Intro: "Recibimos una solicitud para crear una contraseña nueva o desbloquear tu usuario en la " +
			"plataforma de Gestión de Cancelaciones.",
		Parrafos: []string{
			fmt.Sprintf("El enlace sirve una sola vez y vence en %d minutos. Si pides otro, este deja de funcionar.", mins),
			"Si tienes activa la verificación en dos pasos, ten a la mano el código de tu app.",
		},
		Boton:      link,
		BotonTexto: "Crear mi contraseña nueva",
		Pie: "Si no pediste este enlace, no hagas nada: tu contraseña sigue igual. Si te llegan varios sin " +
			"pedirlos, avisa a la mesa de ayuda.",
	})
}

// renderResetNotice arma el aviso de que la contraseña cambió.
func renderResetNotice(nombre string, when time.Time, cfg mailConfig) (mailMessage, error) {
	return renderMail(mailData{
		Asunto:  "Tu contraseña fue cambiada",
		Resumen: "Tu contraseña fue cambiada. Si no fuiste tú, contacta la mesa de ayuda.",
		Titulo:  "Tu contraseña fue cambiada",
		Acento:  colorVerde,
		Nombre:  nombre,
		Intro:   "Tu contraseña fue cambiada. Si no fuiste tú, contacta la mesa de ayuda.",
		Datos:   []mailDato{{"Fecha", mailDate(when, cfg.loc)}},
		Parrafos: []string{
			"Por seguridad cerramos todas las sesiones que tenías abiertas. Ingresa de nuevo con tu contraseña nueva.",
		},
		Boton: cfg.appURL,
		Pie:   "La mesa de ayuda está en el botón Mesa de ayuda de la pantalla de ingreso.",
	})
}

// resetLink es un enlace vigente con los datos de su cuenta.
type resetLink struct {
	ID          int64
	UserID      int64
	Username    string
	FullName    string
	Email       *string
	MFASecret   *string
	MFAEnrolled bool
	Locked      bool
	ExpiresAt   time.Time
}

// needsMFA dice si para usar el enlace hay que dar el código de la app.
func (l resetLink) needsMFA() bool { return l.MFAEnrolled && l.MFASecret != nil }

// loadResetLink busca un enlace vigente por su token: sin usar, sin anular,
// sin vencer y de una cuenta activa. Cualquier otro caso es pgx.ErrNoRows:
// quien lo intenta no sabe cuál de ellos fue.
func (a *app) loadResetLink(ctx context.Context, token string) (resetLink, error) {
	var l resetLink
	if n := len(token); n < 20 || n > 200 {
		return l, pgx.ErrNoRows
	}
	err := a.pool.QueryRow(ctx, `
		SELECT pr.id, u.id, u.username, u.full_name, u.email, u.mfa_secret, u.mfa_enrolled_at IS NOT NULL,
		       (u.locked_until IS NOT NULL AND u.locked_until > now()), pr.expires_at
		  FROM password_resets pr JOIN users u ON u.id = pr.user_id
		 WHERE pr.token_hash = $1 AND pr.used_at IS NULL AND pr.revoked_at IS NULL
		   AND pr.expires_at > now() AND u.is_active`, hashToken(token)).
		Scan(&l.ID, &l.UserID, &l.Username, &l.FullName, &l.Email, &l.MFASecret, &l.MFAEnrolled, &l.Locked, &l.ExpiresAt)
	return l, err
}

func (a *app) invalidResetLink(w http.ResponseWriter, r *http.Request, ip string) {
	a.resetLog(r.Context(), resetEvent{Accion: resetEnlaceInvalido, IP: ip})
	httpx.Error(w, http.StatusBadRequest, "invalid_reset_token", resetInvalidLink)
}

// handlePasswordResetValidate dice si un enlace sigue vigente y si pedirá el
// código de la verificación en dos pasos, para que la pantalla lo muestre. No
// consume el enlace.
func (a *app) handlePasswordResetValidate(w http.ResponseWriter, r *http.Request) {
	ip, ok := a.publicPost(w, r, true)
	if !ok {
		return
	}
	var in struct {
		Token string `json:"token"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	l, err := a.loadResetLink(r.Context(), in.Token)
	if errors.Is(err, pgx.ErrNoRows) {
		a.invalidResetLink(w, r, ip)
		return
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"valid": true, "mfa_required": l.needsMFA(), "expires_at": l.ExpiresAt.UTC().Format(time.RFC3339),
	})
}

// handlePasswordReset cambia la contraseña con un enlace vigente.
func (a *app) handlePasswordReset(w http.ResponseWriter, r *http.Request) {
	ip, ok := a.publicPost(w, r, true)
	if !ok {
		return
	}
	var in struct {
		Token       string `json:"token"`
		NewPassword string `json:"new_password"`
		Code        string `json:"code"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	ctx := r.Context()
	l, err := a.loadResetLink(ctx, in.Token)
	if errors.Is(err, pgx.ErrNoRows) {
		a.invalidResetLink(w, r, ip)
		return
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	// Las mismas reglas de siempre. Un error aquí no gasta el enlace.
	if msg := governance.ValidatePassword(in.NewPassword, l.Username); msg != "" {
		httpx.FieldErrors(w, map[string]string{"new_password": msg})
		return
	}
	var step *int64
	if l.needsMFA() {
		s, ok := a.resetMFA(w, r, l, in.Code, ip)
		if !ok {
			return
		}
		step = &s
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
	now := time.Now()
	err = db.InTx(ctx, a.pool, func(tx pgx.Tx) error {
		// El enlace se gasta aquí, en una sola sentencia condicionada: si
		// otro intento ya lo usó, o venció o se anuló mientras tanto, no
		// cambia nada.
		tag, err := tx.Exec(ctx, `
			UPDATE password_resets SET used_at = now()
			 WHERE id = $1::bigint AND used_at IS NULL AND revoked_at IS NULL AND expires_at > now()`, l.ID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return pgx.ErrNoRows
		}
		if step != nil {
			// Un código de la app sirve una sola vez, también aquí.
			tag, err := tx.Exec(ctx, `
				UPDATE users SET mfa_last_step = $2::bigint
				 WHERE id = $1::bigint AND (mfa_last_step IS NULL OR mfa_last_step < $2::bigint)`, l.UserID, *step)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return errResetCodeUsed
			}
		}
		if _, err := tx.Exec(ctx, `
			WITH upd AS (
				UPDATE users SET password_hash = $2, must_change_password = FALSE, password_changed_at = now(),
				                 failed_attempts = 0, mfa_failed_attempts = 0, locked_until = NULL
				 WHERE id = $1::bigint)
			UPDATE user_sessions SET revoked_at = now() WHERE user_id = $1::bigint AND revoked_at IS NULL`,
			l.UserID, string(hash)); err != nil {
			return err
		}
		e := resetEvent{UserID: &l.UserID, Cedula: l.Username, IP: ip, Accion: resetCambiada,
			Detalle: "Contraseña cambiada con el enlace del correo; se cerraron sus sesiones"}
		if err := a.resetAudit(ctx, tx, e); err != nil {
			return err
		}
		if l.Locked {
			e.Accion, e.Detalle = resetDesbloqueada, "Se levantó el bloqueo por intentos fallidos"
			return a.resetAudit(ctx, tx, e)
		}
		return nil
	})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		a.invalidResetLink(w, r, ip)
		return
	case errors.Is(err, errResetCodeUsed):
		httpx.Error(w, http.StatusUnauthorized, "mfa_code_used",
			"Ese código ya se usó. Espera a que la app muestre uno nuevo e intenta de nuevo.")
		return
	case err != nil:
		httpx.Internal(w, r, err)
		return
	}
	// Las sesiones revocadas dejan de valer de inmediato en esta copia.
	a.sessions.Forget()
	slog.Info("contraseña cambiada por autogestión", "usuario", l.UserID, "desbloqueada", l.Locked)
	if l.Email != nil {
		a.resets.async(func() {
			bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
			defer cancel()
			a.sendResetNotice(bg, l, now)
		})
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"message": "Tu contraseña fue cambiada. Ya puedes ingresar con ella.", "unlocked": l.Locked,
	})
}

var errResetCodeUsed = errors.New("código de verificación ya usado")

// resetMFA comprueba el código de la app de quien tiene la verificación en dos
// pasos. Devuelve el paso del código, para marcarlo como usado junto con el
// cambio. Cada código errado cuenta contra el enlace: al llegar al tope se
// anula y hay que pedir otro.
func (a *app) resetMFA(w http.ResponseWriter, r *http.Request, l resetLink, code, ip string) (int64, bool) {
	ctx := r.Context()
	if code == "" {
		httpx.Error(w, http.StatusBadRequest, "mfa_code_required",
			"Escribe el código de 6 dígitos de tu app de verificación.")
		return 0, false
	}
	valid := false
	var step int64
	if totp.LooksLikeCode(code) {
		plain, err := a.cipher.Decrypt(pii.TOTPSecret, *l.MFASecret)
		if err != nil {
			httpx.Internal(w, r, err)
			return 0, false
		}
		secret, err := totp.DecodeSecret(plain)
		if err != nil {
			httpx.Internal(w, r, err)
			return 0, false
		}
		step, valid = totp.Verify(secret, code, time.Now())
	}
	if valid {
		return step, true
	}
	var revoked bool
	err := a.pool.QueryRow(ctx, `
		UPDATE password_resets
		   SET intentos = intentos + 1,
		       revoked_at = CASE WHEN intentos + 1 >= $2::int THEN now() ELSE revoked_at END
		 WHERE id = $1::bigint
		RETURNING revoked_at IS NOT NULL`, l.ID, a.resets.mfaAttempts).Scan(&revoked)
	if err != nil {
		httpx.Internal(w, r, err)
		return 0, false
	}
	a.resetLog(ctx, resetEvent{UserID: &l.UserID, Cedula: l.Username, IP: ip, Accion: resetMFAFallida})
	if revoked {
		httpx.Error(w, http.StatusBadRequest, "invalid_reset_token",
			"Demasiados códigos errados: el enlace dejó de servir. Pide uno nuevo desde la pantalla de ingreso.")
		return 0, false
	}
	httpx.Error(w, http.StatusUnauthorized, "invalid_mfa_code",
		"El código no es correcto. Revisa la app e intenta de nuevo con el código que se ve ahora.")
	return 0, false
}

// sendResetNotice avisa al usuario que su contraseña cambió.
func (a *app) sendResetNotice(ctx context.Context, l resetLink, when time.Time) {
	if !a.mailer.enabled() {
		return
	}
	to, err := a.cipher.Decrypt(pii.Email, *l.Email)
	if err == nil {
		var msg mailMessage
		if msg, err = renderResetNotice(l.FullName, when, a.mailCfg); err == nil {
			msg.To, msg.IdempotencyKey = to, fmt.Sprintf("clave-aviso-%d", l.ID)
			err = a.sendMail(ctx, msg)
		}
	}
	if err != nil {
		slog.Error("autogestión de contraseña: no se pudo enviar el aviso de cambio", "usuario", l.UserID, "err", err)
	}
}

// cleanupPasswordResets borra los enlaces viejos. La auditoría se conserva.
func (a *app) cleanupPasswordResets(ctx context.Context) {
	if _, err := a.pool.Exec(ctx, `DELETE FROM password_resets WHERE created_at < now() - interval '7 days'`); err != nil {
		slog.Warn("no se pudieron borrar los enlaces de contraseña vencidos", "err", err)
	}
}
