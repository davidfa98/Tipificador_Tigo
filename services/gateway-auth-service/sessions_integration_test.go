package main

import (
	"net/http"
	"testing"
	"time"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/ratelimit"
)

// La sesión de un token se comprueba contra la base: revocada, vencida, con el
// usuario desactivado o con otro rol, el token deja de servir.
func TestLaSesionDelTokenSeCompruebaEnLaBase(t *testing.T) {
	a, ctx := testApp(t)
	f := newUserFixture(t, a, ctx)
	id, _ := f.add("Asesora De Sesiones", auth.RoleAsesorCall, nil, true, "x")
	var sid string
	newSession := func() {
		t.Helper()
		if err := a.pool.QueryRow(ctx, `
			INSERT INTO user_sessions (user_id, refresh_token_hash, expires_at)
			VALUES ($1::bigint, gen_random_uuid()::text, now() + interval '1 hour') RETURNING id::text`, id).Scan(&sid); err != nil {
			t.Fatal(err)
		}
	}
	newSession()
	// ttl 0: cada consulta va a la base.
	sessions := auth.NewDBSessions(a.pool, 0)
	alive := func(c auth.Claims) bool {
		t.Helper()
		ok, err := sessions.Alive(ctx, &c)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	claims := auth.Claims{UserID: id, Role: auth.RoleAsesorCall, SessionID: sid}
	if !alive(claims) {
		t.Fatal("la sesión recién creada debía estar viva")
	}
	// La sesión es de ese usuario y de ese rol: no sirve para otro.
	if alive(auth.Claims{UserID: id + 1, Role: auth.RoleAsesorCall, SessionID: sid}) {
		t.Error("la sesión sirvió para otro usuario")
	}
	if alive(auth.Claims{UserID: id, Role: auth.RoleAdministrador, SessionID: sid}) {
		t.Error("la sesión sirvió con un rol que el usuario no tiene")
	}
	for _, bad := range []string{"", "no-es-uuid", "00000000-0000-0000-0000-000000000000"} {
		if alive(auth.Claims{UserID: id, Role: auth.RoleAsesorCall, SessionID: bad}) {
			t.Errorf("la sesión %q no existe y se dio por viva", bad)
		}
	}

	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := a.pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE users SET is_active = FALSE WHERE id = $1::bigint`, id)
	if alive(claims) {
		t.Error("con el usuario desactivado la sesión siguió viva")
	}
	exec(`UPDATE users SET is_active = TRUE WHERE id = $1::bigint`, id)
	exec(`UPDATE user_sessions SET expires_at = now() - interval '1 second' WHERE id = $1::uuid`, sid)
	if alive(claims) {
		t.Error("la sesión vencida siguió viva")
	}
	newSession()
	claims.SessionID = sid
	exec(`UPDATE user_sessions SET revoked_at = now() WHERE id = $1::uuid`, sid)
	if alive(claims) {
		t.Error("la sesión revocada siguió viva")
	}

	// Con memoria de unos segundos, el servicio que revoca la olvida de inmediato.
	newSession()
	claims.SessionID = sid
	cached := auth.NewDBSessions(a.pool, time.Minute)
	if ok, _ := cached.Alive(ctx, &claims); !ok {
		t.Fatal("la sesión nueva debía estar viva")
	}
	exec(`UPDATE user_sessions SET revoked_at = now() WHERE id = $1::uuid`, sid)
	if ok, _ := cached.Alive(ctx, &claims); !ok {
		t.Error("dentro del tiempo de memoria se esperaba la respuesta recordada")
	}
	cached.Forget()
	if ok, _ := cached.Alive(ctx, &claims); ok {
		t.Error("después de Forget debía verse la revocación")
	}
}

// El bloqueo por intentos fallidos no revela qué cédulas existen: una que no
// existe recibe exactamente las mismas respuestas que una cuenta real.
func TestElBloqueoNoRevelaQueCedulasExisten(t *testing.T) {
	f := newLoginFixture(t)
	f.a.cfg.maxAttempts = 3
	f.a.cfg.lockDuration = 15 * time.Minute
	f.a.unknown = ratelimit.New(3, 15*time.Minute)
	const fantasma = "779900000001"

	type answer struct {
		code    int
		errCode string
	}
	attempts := func(username string) []answer {
		var out []answer
		for range 5 {
			code, errCode, _ := f.login("198.51.100.77", username, "clave-equivocada-2026", "")
			out = append(out, answer{code, errCode})
		}
		return out
	}
	real, ghost := attempts(f.cedula), attempts(fantasma)
	want := []answer{
		{http.StatusUnauthorized, "invalid_credentials"},
		{http.StatusUnauthorized, "invalid_credentials"},
		{http.StatusLocked, "account_locked"},
		{http.StatusLocked, "account_locked"},
		{http.StatusLocked, "account_locked"},
	}
	for i := range want {
		if real[i] != want[i] {
			t.Errorf("cuenta real, intento %d: %+v; se esperaba %+v", i+1, real[i], want[i])
		}
		if ghost[i] != real[i] {
			t.Errorf("intento %d: la cédula que no existe respondió %+v y la real %+v", i+1, ghost[i], real[i])
		}
	}
	// Otra cédula que no existe no queda bloqueada por la primera.
	if code, errCode, _ := f.login("198.51.100.78", "779900000002", "clave-equivocada-2026", ""); code != http.StatusUnauthorized {
		t.Errorf("otra cédula: %d %s", code, errCode)
	}
}
