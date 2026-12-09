package ratelimit

import (
	"testing"
	"time"
)

func TestAllowLimitsPerKeyAndWindow(t *testing.T) {
	now := time.Date(2026, 1, 1, 8, 0, 0, 0, time.UTC)
	l := New(3, time.Minute)
	l.now = func() time.Time { return now }

	for i := 1; i <= 3; i++ {
		if !l.Allow("a") {
			t.Fatalf("el evento %d debía pasar", i)
		}
	}
	if l.Allow("a") {
		t.Fatal("el cuarto evento en el mismo minuto debía rechazarse")
	}
	// Cada clave lleva su propia cuenta.
	if !l.Allow("b") {
		t.Fatal("otra clave no debía verse afectada")
	}
	// Al pasar la ventana vuelve a permitir.
	now = now.Add(time.Minute + time.Second)
	if !l.Allow("a") {
		t.Fatal("pasada la ventana debía permitir de nuevo")
	}
}

func TestHitAndBlockedCountOnlyFailures(t *testing.T) {
	now := time.Date(2026, 1, 1, 8, 0, 0, 0, time.UTC)
	l := New(3, 10*time.Minute)
	l.now = func() time.Time { return now }

	if blocked, _ := l.Blocked("ip"); blocked {
		t.Fatal("sin fallos no debía estar bloqueada")
	}
	l.Hit("ip")
	l.Hit("ip")
	if blocked, _ := l.Blocked("ip"); blocked {
		t.Fatal("con dos fallos de tres todavía no debía bloquear")
	}
	l.Hit("ip")
	blocked, wait := l.Blocked("ip")
	if !blocked || wait != 10*time.Minute {
		t.Fatalf("al tercer fallo debía bloquear por el resto de la ventana: %v %v", blocked, wait)
	}
	// Consultar no suma fallos ni alarga el bloqueo.
	now = now.Add(4 * time.Minute)
	if _, wait := l.Blocked("ip"); wait != 6*time.Minute {
		t.Fatalf("faltaban 6 minutos, dice %v", wait)
	}
	now = now.Add(7 * time.Minute)
	if blocked, _ := l.Blocked("ip"); blocked {
		t.Fatal("pasada la ventana debía liberarse")
	}
	l.Hit("ip")
	l.Reset("ip")
	l.Hit("ip")
	l.Hit("ip")
	if blocked, _ := l.Blocked("ip"); blocked {
		t.Fatal("Reset debía olvidar los fallos anteriores")
	}
}

func TestZeroMaxDisablesTheLimit(t *testing.T) {
	l := New(0, time.Minute)
	for i := 0; i < 100; i++ {
		l.Hit("a")
		if !l.Allow("a") {
			t.Fatal("con tope 0 no debía limitar")
		}
	}
	if blocked, _ := l.Blocked("a"); blocked {
		t.Fatal("con tope 0 no debía bloquear")
	}
}
