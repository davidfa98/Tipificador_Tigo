package sla

import "testing"

func TestFromEnvDefaults(t *testing.T) {
	got := FromEnv()
	want := Config{VerdeMin: 30, AmbarMin: 60, NivelServicioMin: 30, MetaPct: 80}
	if got != want {
		t.Fatalf("FromEnv() = %+v, want %+v", got, want)
	}
}

func TestFromEnvCustomAndInvalid(t *testing.T) {
	t.Setenv("SLA_VERDE_MIN", "20")
	t.Setenv("SLA_AMBAR_MIN", "45")
	t.Setenv("SLA_NIVEL_SERVICIO_MIN", "0")
	t.Setenv("SLA_META_PCT", "150")
	got := FromEnv()
	want := Config{VerdeMin: 20, AmbarMin: 45, NivelServicioMin: 30, MetaPct: 80}
	if got != want {
		t.Fatalf("FromEnv() = %+v, want %+v", got, want)
	}
	t.Setenv("SLA_AMBAR_MIN", "10") // menor que el verde
	if got := FromEnv(); got.AmbarMin != 60 {
		t.Fatalf("ámbar menor que verde = %d, want 60", got.AmbarMin)
	}
}
