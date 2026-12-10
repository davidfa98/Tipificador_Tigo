package main

import (
	"context"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/ratelimit"
)

// Las contraseñas se verifican por turnos: nunca corren más a la vez que los
// turnos configurados, y todas terminan verificándose.
func TestPasswordGateLimitsConcurrency(t *testing.T) {
	const slots, logins = 2, 40
	g := newPasswordGate(slots, 5*time.Second)
	var inside, peak, done atomic.Int64
	var wg sync.WaitGroup
	for range logins {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if !g.enter(context.Background()) {
				return
			}
			defer g.leave()
			n := inside.Add(1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			time.Sleep(time.Millisecond)
			inside.Add(-1)
			done.Add(1)
		}()
	}
	wg.Wait()
	if peak.Load() > slots {
		t.Errorf("corrieron %d verificaciones a la vez; el máximo es %d", peak.Load(), slots)
	}
	if done.Load() != logins {
		t.Errorf("solo %d de %d ingresos obtuvieron turno", done.Load(), logins)
	}
}

// Quien no alcanza turno a tiempo recibe una respuesta, y quien ya se fue no
// se queda ocupando la fila.
func TestPasswordGateGivesUp(t *testing.T) {
	g := newPasswordGate(1, 30*time.Millisecond)
	if !g.enter(context.Background()) {
		t.Fatal("el primer ingreso debía obtener turno")
	}

	start := time.Now()
	if g.enter(context.Background()) {
		t.Fatal("no había turno libre")
	}
	if waited := time.Since(start); waited < 30*time.Millisecond || waited > 2*time.Second {
		t.Errorf("esperó %v; debía rendirse al cumplir el tiempo máximo", waited)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	slow := newPasswordGate(1, time.Hour)
	slow.enter(context.Background())
	start = time.Now()
	if slow.enter(ctx) || time.Since(start) > 2*time.Second {
		t.Error("una petición cancelada no debe seguir esperando turno")
	}

	g.leave()
	if !g.enter(context.Background()) {
		t.Error("al liberarse el turno, el siguiente ingreso debía pasar")
	}
}

func TestPasswordGateMatchesAndHashes(t *testing.T) {
	g := newPasswordGate(1, time.Second)
	hash, err := bcrypt.GenerateFromPassword([]byte("Clave2026segura"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if ok, busy := g.matches(context.Background(), hash, "Clave2026segura"); !ok || busy {
		t.Errorf("la contraseña correcta debía coincidir: ok=%v busy=%v", ok, busy)
	}
	if ok, busy := g.matches(context.Background(), hash, "otra-clave"); ok || busy {
		t.Errorf("una contraseña distinta no debía coincidir: ok=%v busy=%v", ok, busy)
	}
	// Con el turno ocupado no se verifica nada.
	g.enter(context.Background())
	quick := &passwordGate{slots: g.slots, wait: 10 * time.Millisecond}
	if ok, busy := quick.matches(context.Background(), hash, "Clave2026segura"); ok || !busy {
		t.Errorf("sin turno debía avisar que está ocupado: ok=%v busy=%v", ok, busy)
	}
	if _, busy, _ := quick.hash(context.Background(), "Clave2026segura"); !busy {
		t.Error("sin turno no debía calcular el hash")
	}
	g.leave()
	newHash, busy, err := g.hash(context.Background(), "Nueva2026clave")
	if busy || err != nil || bcrypt.CompareHashAndPassword(newHash, []byte("Nueva2026clave")) != nil {
		t.Errorf("el hash de la contraseña nueva no es válido: busy=%v err=%v", busy, err)
	}
}

// Con todos los turnos ocupados, el ingreso responde que hay muchas personas
// ingresando. No es un intento fallido: ni la cuenta ni la dirección se
// acercan al bloqueo, y al liberarse el turno la persona entra normalmente.
func TestIngresoOcupadoNoCuentaComoFallo(t *testing.T) {
	f := newLoginFixture(t)
	f.a.passwords = newPasswordGate(1, 20*time.Millisecond)
	// Un solo fallo bastaría para bloquear la dirección.
	f.a.failures = ratelimit.New(1, 15*time.Minute)
	const ip = "198.51.100.44"

	f.a.passwords.enter(context.Background())
	for _, username := range []string{f.cedula, "777000000099", "no-es-cedula"} {
		code, errCode, h := f.login(ip, username, f.password, "")
		if code != http.StatusServiceUnavailable || errCode != "login_busy" {
			t.Fatalf("con los turnos ocupados (%s): %d %s", username, code, errCode)
		}
		if h.Get("Retry-After") == "" {
			t.Error("falta la cabecera Retry-After")
		}
	}
	var failed int
	if err := f.a.pool.QueryRow(context.Background(),
		`SELECT failed_attempts FROM users WHERE username = $1`, f.cedula).Scan(&failed); err != nil {
		t.Fatal(err)
	}
	if failed != 0 {
		t.Errorf("la espera contó como %d intentos fallidos de la cuenta", failed)
	}
	if blocked, _ := f.a.failures.Blocked(ip); blocked {
		t.Error("la espera no debe bloquear la dirección")
	}
	f.a.passwords.leave()

	if code, errCode, _ := f.login(ip, f.cedula, f.password, ""); code != http.StatusOK {
		t.Fatalf("con el turno libre debía ingresar: %d %s", code, errCode)
	}
}
