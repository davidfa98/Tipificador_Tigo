package main

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/pii"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/totp"
)

// Pruebas de la verificación en dos pasos: el ingreso con el código de la app,
// el primer enrolamiento con QR, los códigos de respaldo, el bloqueo por
// códigos errados, los interruptores por rol, la lista de exclusión, el
// reinicio, el historial y quién puede administrarla.

type mfaFixture struct {
	t        *testing.T
	a        *app
	ctx      context.Context
	f        *userFixture
	h        http.Handler
	password string
	hash     string
}

func newMFAFixture(t *testing.T) *mfaFixture {
	t.Helper()
	a, ctx := testApp(t)
	f := newUserFixture(t, a, ctx)
	const password = "Clave2026segura"
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	m := &mfaFixture{t: t, a: a, ctx: ctx, f: f, h: serve(a), password: password, hash: string(hash)}
	m.resetSettings()
	// Se registra después del fixture para ejecutarse antes: el historial, la
	// lista y la configuración referencian a los usuarios que el fixture borra.
	t.Cleanup(func() {
		m.resetSettings()
		for _, sql := range []string{
			`DELETE FROM mfa_audit WHERE actor_user_id = ANY($1::bigint[]) OR target_user_id = ANY($1::bigint[])`,
			`DELETE FROM mfa_exclusions WHERE user_id = ANY($1::bigint[]) OR added_by_user_id = ANY($1::bigint[])`,
		} {
			if _, err := a.pool.Exec(ctx, sql, f.ids); err != nil {
				t.Error(err)
			}
		}
	})
	return m
}

// resetSettings deja los interruptores por rol en su estado inicial.
func (m *mfaFixture) resetSettings() {
	m.t.Helper()
	if _, err := m.a.pool.Exec(m.ctx, `
		UPDATE mfa_role_settings SET required = role IN ('ADMINISTRADOR', 'LIDER', 'BACK'), updated_by_user_id = NULL`); err != nil {
		m.t.Fatal(err)
	}
}

// user crea un usuario activo con contraseña conocida y devuelve su id, su
// cédula y un token de acceso.
func (m *mfaFixture) user(role string) (int64, string, string) {
	m.t.Helper()
	var store *int64
	if auth.RoleNeedsTienda(role) {
		store = anyStore(m.t, m.a, m.ctx)
	}
	id, cedula := m.f.add("Usuario "+m.f.tag+" "+role, role, store, true, m.hash)
	if auth.RoleUsesEntidad(role) {
		tigo, _ := operations(m.t, m.a, m.ctx)
		m.f.setEntidad(id, &tigo)
	}
	return id, cedula, m.f.token(id, role, store)
}

func (m *mfaFixture) login(cedula string) (int, map[string]any) {
	m.t.Helper()
	return request(m.t, m.h, "", http.MethodPost, "/api/auth/login",
		map[string]string{"username": cedula, "password": m.password})
}

// challenge ingresa con la contraseña y devuelve el reto del segundo paso.
func (m *mfaFixture) challenge(cedula, wantMode string) map[string]any {
	m.t.Helper()
	code, out := m.login(cedula)
	ch, _ := out["mfa"].(map[string]any)
	if code != http.StatusOK || out["mfa_required"] != true || ch == nil || ch["mode"] != wantMode {
		m.t.Fatalf("se esperaba el segundo paso en modo %s: %d %v", wantMode, code, out)
	}
	if _, ok := out["access_token"]; ok {
		m.t.Fatal("con la verificación pendiente no se debe entregar el token de acceso")
	}
	return ch
}

func (m *mfaFixture) step2(path string, ch map[string]any, code string) (int, map[string]any) {
	m.t.Helper()
	return request(m.t, m.h, "", http.MethodPost, path, map[string]any{"challenge": ch["challenge"], "code": code})
}

// enroll completa el primer ingreso con la verificación y devuelve el secreto
// y los códigos de respaldo.
func (m *mfaFixture) enroll(cedula string) ([]byte, []string) {
	m.t.Helper()
	ch := m.challenge(cedula, mfaModeEnroll)
	secret, err := totp.DecodeSecret(ch["secret"].(string))
	if err != nil {
		m.t.Fatal(err)
	}
	code, out := m.step2("/api/auth/mfa/enroll", ch, totp.Code(secret, time.Now()))
	if code != http.StatusOK || out["access_token"] == nil {
		m.t.Fatalf("enrolar: %d %v", code, out)
	}
	var backup []string
	for _, c := range out["backup_codes"].([]any) {
		backup = append(backup, c.(string))
	}
	return secret, backup
}

func (m *mfaFixture) column(sql string, id int64, dst any) {
	m.t.Helper()
	if err := m.a.pool.QueryRow(m.ctx, sql, id).Scan(dst); err != nil {
		m.t.Fatalf("%v\n%s", err, sql)
	}
}

func (m *mfaFixture) audit(target int64, accion string) int {
	m.t.Helper()
	var n int
	if err := m.a.pool.QueryRow(m.ctx, `SELECT count(*) FROM mfa_audit WHERE target_user_id = $1::bigint AND accion = $2`,
		target, accion).Scan(&n); err != nil {
		m.t.Fatal(err)
	}
	return n
}

// El primer ingreso de un Líder muestra el QR y pide un código para
// confirmar. El secreto queda cifrado, los 10 códigos de respaldo solo como
// huella, y el enrolamiento en el historial.
func TestVerificacionPrimerIngresoConQR(t *testing.T) {
	m := newMFAFixture(t)
	id, cedula, _ := m.user(auth.RoleLider)

	ch := m.challenge(cedula, mfaModeEnroll)
	if qrImg, _ := ch["qr"].(string); !strings.HasPrefix(qrImg, "data:image/png;base64,") || len(qrImg) < 500 {
		t.Fatalf("el reto de enrolamiento debía traer el QR: %.60s", qrImg)
	}
	link, _ := ch["otpauth_url"].(string)
	if !strings.HasPrefix(link, "otpauth://totp/Tipificador%20Tigo:"+cedula+"?") || !strings.Contains(link, "issuer=Tipificador+Tigo") {
		t.Fatalf("enlace del QR inesperado: %s", link)
	}
	secret, err := totp.DecodeSecret(ch["secret"].(string))
	if err != nil {
		t.Fatal(err)
	}
	// El reto no sirve como token de acceso.
	if _, err := auth.Parse(m.a.guard.Secret(), ch["challenge"].(string)); err == nil {
		t.Fatal("el reto no debía servir como token de acceso")
	}
	// Ni el reto de enrolar sirve para verificar.
	if code, out := m.step2("/api/auth/mfa/verify", ch, totp.Code(secret, time.Now())); code != http.StatusUnauthorized ||
		errorCode(out) != "mfa_challenge_expired" {
		t.Fatalf("el reto de enrolar no debía servir para verificar: %d %v", code, out)
	}

	// Un código equivocado no enrola y cuenta como intento fallido.
	wrong := totp.Code(secret, time.Now().Add(10*time.Minute))
	if code, out := m.step2("/api/auth/mfa/enroll", ch, wrong); code != http.StatusUnauthorized || errorCode(out) != "invalid_mfa_code" {
		t.Fatalf("código equivocado al enrolar: %d %v", code, out)
	}
	var failed int
	m.column(`SELECT mfa_failed_attempts FROM users WHERE id = $1::bigint`, id, &failed)
	if failed != 1 {
		t.Fatalf("el código equivocado debía contar: %d", failed)
	}
	var enrolled bool
	m.column(`SELECT mfa_enrolled_at IS NOT NULL FROM users WHERE id = $1::bigint`, id, &enrolled)
	if enrolled {
		t.Fatal("un código equivocado no debía enrolar")
	}

	code, out := m.step2("/api/auth/mfa/enroll", ch, totp.Code(secret, time.Now()))
	user, _ := out["user"].(map[string]any)
	if code != http.StatusOK || out["access_token"] == nil || user["role"] != auth.RoleLider {
		t.Fatalf("enrolar con el código correcto: %d %v", code, out)
	}
	backup, _ := out["backup_codes"].([]any)
	if len(backup) != totp.BackupCodes {
		t.Fatalf("se esperaban %d códigos de respaldo: %v", totp.BackupCodes, backup)
	}

	// El secreto queda cifrado con DATA_ENCRYPTION_KEY y es el del QR.
	var stored string
	m.column(`SELECT mfa_secret FROM users WHERE id = $1::bigint`, id, &stored)
	if !pii.IsEncrypted(stored) {
		t.Fatalf("el secreto debía guardarse cifrado: %.12s", stored)
	}
	plain, err := m.a.cipher.Decrypt(pii.TOTPSecret, stored)
	if err != nil || plain != totp.EncodeSecret(secret) {
		t.Fatalf("el secreto guardado no es el del QR: %v", err)
	}
	// Los códigos de respaldo solo quedan como huella.
	rows, err := m.a.pool.Query(m.ctx, `SELECT code_hash FROM mfa_backup_codes WHERE user_id = $1::bigint AND used_at IS NULL`, id)
	if err != nil {
		t.Fatal(err)
	}
	var hashes []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			t.Fatal(err)
		}
		hashes = append(hashes, h)
	}
	rows.Close()
	if len(hashes) != totp.BackupCodes {
		t.Fatalf("se esperaban %d huellas: %d", totp.BackupCodes, len(hashes))
	}
	for _, h := range hashes {
		for _, c := range backup {
			if strings.Contains(h, totp.NormalizeBackupCode(c.(string))) {
				t.Fatal("un código de respaldo quedó en claro")
			}
		}
	}
	m.column(`SELECT mfa_failed_attempts FROM users WHERE id = $1::bigint`, id, &failed)
	if failed != 0 || m.audit(id, mfaEnrolamiento) != 1 {
		t.Fatalf("al enrolar se reinician los intentos (%d) y queda en el historial (%d)", failed, m.audit(id, mfaEnrolamiento))
	}
	// El mismo reto no vuelve a enrolar.
	if code, out := m.step2("/api/auth/mfa/enroll", ch, totp.Code(secret, time.Now())); code != http.StatusConflict {
		t.Fatalf("no se debía poder enrolar dos veces: %d %v", code, out)
	}
	// El siguiente ingreso ya no muestra el QR.
	if ch := m.challenge(cedula, mfaModeVerify); ch["qr"] != nil || ch["secret"] != nil {
		t.Fatal("el ingreso de quien ya enroló no debe mostrar el QR ni el secreto")
	}
}

// Con el celular enrolado se ingresa con el código de la app (con tolerancia
// de ±30 segundos) o con un código de respaldo. Ningún código sirve dos veces.
func TestVerificacionIngresoConCodigoYRespaldo(t *testing.T) {
	m := newMFAFixture(t)
	id, cedula, _ := m.user(auth.RoleLider)
	secret, backup := m.enroll(cedula)
	var last int64
	m.column(`SELECT mfa_last_step FROM users WHERE id = $1::bigint`, id, &last)

	ch := m.challenge(cedula, mfaModeVerify)
	// El código con el que se enroló ya se usó.
	if code, out := m.step2("/api/auth/mfa/verify", ch, totp.CodeAt(secret, last)); code != http.StatusUnauthorized ||
		errorCode(out) != "mfa_code_used" {
		t.Fatalf("un código ya usado debía rechazarse: %d %v", code, out)
	}
	// El del paso siguiente (la hora del celular adelantada hasta 30 s) sirve.
	if code, out := m.step2("/api/auth/mfa/verify", ch, totp.CodeAt(secret, last+1)); code != http.StatusOK || out["access_token"] == nil {
		t.Fatalf("el código vigente debía abrir la sesión: %d %v", code, out)
	}
	if code, out := m.step2("/api/auth/mfa/verify", ch, totp.CodeAt(secret, last+1)); code != http.StatusUnauthorized ||
		errorCode(out) != "mfa_code_used" {
		t.Fatalf("el mismo código no debía servir dos veces: %d %v", code, out)
	}
	// Un código de hace un minuto ya no sirve.
	if code, _ := m.step2("/api/auth/mfa/verify", ch, totp.Code(secret, time.Now().Add(-90*time.Second))); code != http.StatusUnauthorized {
		t.Fatalf("un código fuera de la tolerancia debía rechazarse: %d", code)
	}

	// Código de respaldo: sirve una vez, en minúsculas o sin guion.
	use := strings.ToLower(strings.ReplaceAll(backup[3], "-", ""))
	code, out := m.step2("/api/auth/mfa/verify", ch, use)
	if code != http.StatusOK || out["backup_codes_remaining"] != float64(totp.BackupCodes-1) {
		t.Fatalf("el código de respaldo debía abrir la sesión: %d %v", code, out)
	}
	if m.audit(id, mfaCodigoRespaldo) != 1 {
		t.Fatal("el uso del código de respaldo debía quedar en el historial")
	}
	if code, out := m.step2("/api/auth/mfa/verify", ch, backup[3]); code != http.StatusUnauthorized || errorCode(out) != "invalid_mfa_code" {
		t.Fatalf("un código de respaldo usado no debía servir otra vez: %d %v", code, out)
	}
	// Uno inventado tampoco.
	if code, _ := m.step2("/api/auth/mfa/verify", ch, "ABCDE-FGHJK"); code != http.StatusUnauthorized {
		t.Fatalf("un código de respaldo inventado debía rechazarse: %d", code)
	}

	// Un reto alterado o de otra persona no sirve.
	ch["challenge"] = ch["challenge"].(string) + "x"
	if code, out := m.step2("/api/auth/mfa/verify", ch, totp.Code(secret, time.Now())); code != http.StatusUnauthorized ||
		errorCode(out) != "mfa_challenge_expired" {
		t.Fatalf("un reto alterado debía rechazarse: %d %v", code, out)
	}
	// Si le restablecen la contraseña, el reto que tenía deja de servir.
	ch = m.challenge(cedula, mfaModeVerify)
	if _, err := m.a.pool.Exec(m.ctx, `UPDATE users SET password_hash = 'otra' WHERE id = $1::bigint`, id); err != nil {
		t.Fatal(err)
	}
	if code, out := m.step2("/api/auth/mfa/verify", ch, totp.Code(secret, time.Now().Add(30*time.Second))); code != http.StatusUnauthorized ||
		errorCode(out) != "mfa_challenge_expired" {
		t.Fatalf("el reto debía vencer al cambiar la contraseña: %d %v", code, out)
	}
}

// Los códigos errados bloquean la cuenta como la contraseña: al quinto queda
// bloqueada 15 minutos, y ni el código correcto ni la contraseña entran.
// Volver a escribir la contraseña no reinicia la cuenta de códigos errados.
func TestVerificacionBloqueoPorCodigosErrados(t *testing.T) {
	m := newMFAFixture(t)
	_, cedula, _ := m.user(auth.RoleLider)
	secret, _ := m.enroll(cedula)
	wrong := totp.Code(secret, time.Now().Add(time.Hour))

	for i := 1; i <= m.a.cfg.maxAttempts; i++ {
		// La contraseña se vuelve a escribir en cada intento.
		ch := m.challenge(cedula, mfaModeVerify)
		code, out := m.step2("/api/auth/mfa/verify", ch, wrong)
		want, wantCode := http.StatusUnauthorized, "invalid_mfa_code"
		if i == m.a.cfg.maxAttempts {
			want, wantCode = http.StatusLocked, "account_locked"
		}
		if code != want || errorCode(out) != wantCode {
			t.Fatalf("intento %d: %d %v", i, code, out)
		}
	}
	if code, out := m.login(cedula); code != http.StatusLocked {
		t.Fatalf("la cuenta bloqueada no debía aceptar la contraseña: %d %v", code, out)
	}
}

// Los interruptores por rol y la lista de exclusión deciden a quién se le pide.
// Al Administrador siempre: no se puede apagar ni excluir, tampoco forzando la
// base.
func TestVerificacionPorRolYListaDeExclusion(t *testing.T) {
	m := newMFAFixture(t)
	adminID, adminCedula, admin := m.user(auth.RoleAdministrador)
	asesorID, asesorCedula, _ := m.user(auth.RoleAsesorCall)

	// Apagada al inicio para los asesores: entra solo con la contraseña.
	if code, out := m.login(asesorCedula); code != http.StatusOK || out["access_token"] == nil {
		t.Fatalf("el asesor debía entrar sin verificación: %d %v", code, out)
	}
	// El Administrador la enciende para Asesor Call Center.
	code, out := request(t, m.h, admin, http.MethodPut, "/api/mfa/roles", map[string]any{"roles": map[string]bool{auth.RoleAsesorCall: true}})
	if code != http.StatusOK || out["changes"] != float64(1) {
		t.Fatalf("encender por rol: %d %v", code, out)
	}
	m.challenge(asesorCedula, mfaModeEnroll)
	// Guardar lo mismo no registra nada nuevo.
	if _, out := request(t, m.h, admin, http.MethodPut, "/api/mfa/roles", map[string]any{"roles": map[string]bool{auth.RoleAsesorCall: true}}); out["changes"] != float64(0) {
		t.Fatalf("sin cambios no debía registrar nada: %v", out)
	}
	var n int
	if err := m.a.pool.QueryRow(m.ctx, `SELECT count(*) FROM mfa_audit WHERE actor_user_id = $1::bigint AND accion = 'ROL_ACTIVADO' AND role = 'ASESOR_CALL'`,
		adminID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("el cambio por rol debía quedar una vez en el historial: %d %v", n, err)
	}

	// En la lista de exclusión no se le pide, aunque su rol la exija.
	if code, out := request(t, m.h, admin, http.MethodPost, "/api/mfa/exclusions", map[string]any{"user_id": asesorID}); code != http.StatusOK {
		t.Fatalf("excluir: %d %v", code, out)
	}
	if code, out := m.login(asesorCedula); code != http.StatusOK || out["access_token"] == nil {
		t.Fatalf("el excluido debía entrar sin verificación: %d %v", code, out)
	}
	if code, out := request(t, m.h, admin, http.MethodDelete, "/api/mfa/exclusions/"+itoa(asesorID), nil); code != http.StatusOK {
		t.Fatalf("quitar de la lista: %d %v", code, out)
	}
	m.challenge(asesorCedula, mfaModeEnroll)
	if m.audit(asesorID, mfaExclusionAgregada) != 1 || m.audit(asesorID, mfaExclusionQuitada) != 1 {
		t.Fatal("las altas y bajas de la lista debían quedar en el historial")
	}

	// El Administrador: no se apaga ni se excluye.
	if code, out := request(t, m.h, admin, http.MethodPut, "/api/mfa/roles", map[string]any{"roles": map[string]bool{auth.RoleAdministrador: false}}); code != http.StatusUnprocessableEntity {
		t.Fatalf("no se debía poder apagar la del Administrador: %d %v", code, out)
	}
	if code, out := request(t, m.h, admin, http.MethodPost, "/api/mfa/exclusions", map[string]any{"user_id": adminID}); code != http.StatusUnprocessableEntity {
		t.Fatalf("el Administrador no debía poder quedar excluido: %d %v", code, out)
	}
	if _, err := m.a.pool.Exec(m.ctx, `UPDATE mfa_role_settings SET required = FALSE WHERE role = 'ADMINISTRADOR'`); err == nil {
		t.Fatal("la base debía rechazar apagar la del Administrador")
	}
	// Aunque alguien lo meta en la lista por SQL, se le sigue pidiendo.
	if _, err := m.a.pool.Exec(m.ctx, `INSERT INTO mfa_exclusions (user_id, added_by_user_id) VALUES ($1::bigint, $1::bigint)`, adminID); err != nil {
		t.Fatal(err)
	}
	m.challenge(adminCedula, mfaModeEnroll)

	// Apagar por rol vuelve a dejar entrar solo con la contraseña.
	if code, out := request(t, m.h, admin, http.MethodPut, "/api/mfa/roles", map[string]any{"roles": map[string]bool{auth.RoleAsesorCall: false}}); code != http.StatusOK || out["changes"] != float64(1) {
		t.Fatalf("apagar por rol: %d %v", code, out)
	}
	if code, out := m.login(asesorCedula); code != http.StatusOK || out["access_token"] == nil {
		t.Fatalf("con el rol apagado debía entrar sin verificación: %d %v", code, out)
	}
	// La lista de exclusión se consulta aparte.
	_, out = request(t, m.h, admin, http.MethodGet, "/api/mfa/users?excluidos=true&q="+m.f.tag, nil)
	if users, _ := out["users"].([]any); len(users) != 1 || users[0].(map[string]any)["id"] != float64(adminID) {
		t.Fatalf("la lista de exclusión debía mostrar solo al Administrador metido por SQL: %v", out)
	}
}

// Quien entrega los accesos de los demás entra con el segundo paso: la
// verificación nace exigida para el Back de Accesos. Como la de cualquier rol
// distinto del Administrador, se puede apagar y queda en el historial.
func TestBackDeAccesosEntraConVerificacion(t *testing.T) {
	m := newMFAFixture(t)
	_, _, admin := m.user(auth.RoleAdministrador)
	_, cedula, _ := m.user(auth.RoleBack)

	m.challenge(cedula, mfaModeEnroll)
	m.enroll(cedula)
	ch := m.challenge(cedula, mfaModeVerify)
	if ch["qr"] != nil || ch["secret"] != nil {
		t.Fatalf("ya enrolado no se debía volver a mostrar el QR: %v", ch)
	}

	code, out := request(t, m.h, admin, http.MethodPut, "/api/mfa/roles", map[string]any{"roles": map[string]bool{auth.RoleBack: false}})
	if code != http.StatusOK || out["changes"] != float64(1) {
		t.Fatalf("apagar la del Back de Accesos: %d %v", code, out)
	}
	code, out = m.login(cedula)
	user, _ := out["user"].(map[string]any)
	if code != http.StatusOK || out["access_token"] == nil || user["role"] != auth.RoleBack {
		t.Fatalf("con el rol apagado debía entrar solo con la contraseña: %d %v", code, out)
	}
	// Entra directo a lo único que tiene: el módulo Usuarios.
	if mods := user["modules"].([]any); len(mods) != 1 || mods[0] != auth.ModuleUsuarios {
		t.Fatalf("el Back de Accesos solo debía tener el módulo Usuarios: %v", mods)
	}
}

// El Líder reinicia la verificación de quien perdió el celular: se borran su
// secreto y sus códigos, se cierran sus sesiones y en el siguiente ingreso se
// enrola de nuevo. La de un Administrador solo la reinicia otro Administrador.
func TestReiniciarVerificacion(t *testing.T) {
	m := newMFAFixture(t)
	_, _, admin := m.user(auth.RoleAdministrador)
	otroAdminID, _, _ := m.user(auth.RoleAdministrador)
	_, _, lider := m.user(auth.RoleLider)
	targetID, targetCedula, _ := m.user(auth.RoleLider)
	m.enroll(targetCedula)
	var sessions int
	m.column(`SELECT count(*) FROM user_sessions WHERE user_id = $1::bigint AND revoked_at IS NULL`, targetID, &sessions)
	if sessions == 0 {
		t.Fatal("el enrolamiento debía abrir una sesión")
	}

	code, out := request(t, m.h, lider, http.MethodPost, "/api/mfa/users/"+itoa(targetID)+"/reset", nil)
	if user, _ := out["user"].(map[string]any); code != http.StatusOK || user["enrolled_at"] != nil || user["backup_codes_left"] != float64(0) {
		t.Fatalf("reiniciar: %d %v", code, out)
	}
	var secretNull bool
	m.column(`SELECT mfa_secret IS NULL AND mfa_last_step IS NULL FROM users WHERE id = $1::bigint`, targetID, &secretNull)
	m.column(`SELECT count(*) FROM user_sessions WHERE user_id = $1::bigint AND revoked_at IS NULL`, targetID, &sessions)
	if !secretNull || sessions != 0 || m.audit(targetID, mfaReinicio) != 1 {
		t.Fatalf("el reinicio debía borrar el secreto (%v), cerrar sesiones (%d) y quedar en el historial", secretNull, sessions)
	}
	m.challenge(targetCedula, mfaModeEnroll)

	if code, out := request(t, m.h, lider, http.MethodPost, "/api/mfa/users/"+itoa(otroAdminID)+"/reset", nil); code != http.StatusForbidden {
		t.Fatalf("un Líder no debía reiniciar la de un Administrador: %d %v", code, out)
	}
	if code, out := request(t, m.h, admin, http.MethodPost, "/api/mfa/users/"+itoa(otroAdminID)+"/reset", nil); code != http.StatusOK {
		t.Fatalf("un Administrador sí reinicia la de otro: %d %v", code, out)
	}
	if code, _ := request(t, m.h, admin, http.MethodPost, "/api/mfa/users/999999999/reset", nil); code != http.StatusNotFound {
		t.Fatalf("usuario inexistente: %d", code)
	}
}

// Solo el Administrador y el Líder ven y cambian la configuración, la lista,
// el reinicio y el historial. Cualquier otro rol recibe 403 del backend.
func TestVerificacionSoloAdministradorYLider(t *testing.T) {
	m := newMFAFixture(t)
	toks, ids := m.f.tokens(anyStore(t, m.a, m.ctx))
	target := ids[auth.RoleAsesorCall]
	calls := []struct{ method, path string }{
		{http.MethodGet, "/api/mfa/settings"},
		{http.MethodPut, "/api/mfa/roles"},
		{http.MethodGet, "/api/mfa/users"},
		{http.MethodPost, "/api/mfa/exclusions"},
		{http.MethodDelete, "/api/mfa/exclusions/" + itoa(target)},
		{http.MethodPost, "/api/mfa/users/" + itoa(target) + "/reset"},
		{http.MethodGet, "/api/mfa/audit"},
	}
	bodies := map[string]any{
		"/api/mfa/roles":      map[string]any{"roles": map[string]bool{auth.RoleSupervisorCall: false}},
		"/api/mfa/exclusions": map[string]any{"user_id": target},
	}
	for _, role := range auth.AllRoles {
		for _, call := range calls {
			code, out := request(t, m.h, toks[role], call.method, call.path, bodies[call.path])
			if role == auth.RoleAdministrador || role == auth.RoleLider {
				if code != http.StatusOK {
					t.Errorf("%s %s %s: %d %v", role, call.method, call.path, code, out)
				}
			} else if code != http.StatusForbidden {
				t.Errorf("%s no debía poder %s %s: %d", role, call.method, call.path, code)
			}
		}
	}
	if code, _ := request(t, m.h, "", http.MethodGet, "/api/mfa/settings", nil); code != http.StatusUnauthorized {
		t.Errorf("sin sesión debía responder 401: %d", code)
	}
	// La vista de la configuración: el Administrador fijo, y el Líder y el Back
	// de Accesos encendidos.
	_, out := request(t, m.h, toks[auth.RoleLider], http.MethodGet, "/api/mfa/settings", nil)
	if len(out["roles"].([]any)) != len(auth.AllRoles) {
		t.Errorf("la configuración debía traer todos los roles: %v", out["roles"])
	}
	for _, raw := range out["roles"].([]any) {
		r := raw.(map[string]any)
		want := r["role"] == auth.RoleAdministrador || r["role"] == auth.RoleLider || r["role"] == auth.RoleBack
		if r["required"] != want || (r["locked"] == true) != (r["role"] == auth.RoleAdministrador) {
			t.Errorf("estado inicial inesperado: %v", r)
		}
	}
	// El historial muestra quién hizo cada cosa.
	_, out = request(t, m.h, toks[auth.RoleAdministrador], http.MethodGet, "/api/mfa/audit?page_size=100", nil)
	found := false
	for _, raw := range out["items"].([]any) {
		e := raw.(map[string]any)
		if e["accion"] == mfaExclusionAgregada && e["target_id"] == float64(target) && e["actor"] != "" && e["created_at"] != "" {
			found = true
		}
	}
	if !found {
		t.Errorf("el historial debía mostrar la exclusión con quién y cuándo: %v", out)
	}
}

// El rol Líder entra con su nombre nuevo, conserva lo que podía hacer el
// Coordinador y un token de la versión anterior (con COORDINADOR) sigue
// sirviendo mientras vence.
func TestLiderConservaSusPermisos(t *testing.T) {
	m := newMFAFixture(t)
	id, cedula, _ := m.user(auth.RoleLider)
	m.enroll(cedula)
	ch := m.challenge(cedula, mfaModeVerify)
	var last int64
	m.column(`SELECT mfa_last_step FROM users WHERE id = $1::bigint`, id, &last)
	var secret []byte
	var stored string
	m.column(`SELECT mfa_secret FROM users WHERE id = $1::bigint`, id, &stored)
	plain, _ := m.a.cipher.Decrypt(pii.TOTPSecret, stored)
	secret, _ = totp.DecodeSecret(plain)
	code, out := m.step2("/api/auth/mfa/verify", ch, totp.CodeAt(secret, last+1))
	user, _ := out["user"].(map[string]any)
	if code != http.StatusOK || user["role"] != auth.RoleLider {
		t.Fatalf("ingreso del Líder: %d %v", code, out)
	}
	modules := map[string]bool{}
	for _, mod := range user["modules"].([]any) {
		modules[mod.(string)] = true
	}
	creatable := map[string]bool{}
	for _, r := range user["creatable_roles"].([]any) {
		creatable[r.(string)] = true
	}
	if !modules[auth.ModuleBusqueda] || !modules[auth.ModuleInformes] || !modules[auth.ModuleUsuarios] || !modules[auth.ModuleCatalogos] ||
		modules[auth.ModuleGestion] || !creatable[auth.RoleSupervisorCall] || !creatable[auth.RoleAsesorTienda] || creatable[auth.RoleLider] {
		t.Fatalf("el Líder debía conservar los módulos y los roles que administraba el Coordinador: %v %v", modules, creatable)
	}
	old, _, err := auth.Sign(m.a.guard.Secret(), auth.Claims{UserID: id, Username: cedula, Role: auth.LegacyRoleCoordinador}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if code, out := request(t, m.h, old, http.MethodGet, "/api/users", nil); code != http.StatusOK {
		t.Fatalf("un token con el nombre anterior debía seguir sirviendo: %d %v", code, out)
	}
	if code, out := request(t, m.h, old, http.MethodGet, "/api/mfa/settings", nil); code != http.StatusOK {
		t.Fatalf("un token con el nombre anterior debía tratarse como Líder: %d %v", code, out)
	}
}

func itoa(n int64) string {
	return strconv.FormatInt(n, 10)
}
