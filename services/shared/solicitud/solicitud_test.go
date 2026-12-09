package solicitud

import (
	"encoding/json"
	"strings"
	"testing"
)

// Ocultar no deja pasar ningún dato completo del cliente, y sí deja completos
// el estado, el resultado y las observaciones de la gestión.
func TestMaskedHidesClientDataOnly(t *testing.T) {
	c2 := "3109876543"
	obs := "Cliente pide que lo llamen mañana"
	resultado := "No contesta"
	s := Solicitud{
		ID: 42, NombreCliente: "MARIA PEREZ GOMEZ", NumeroDocumento: "1032456789",
		NumeroContacto1: "3001234567", NumeroContacto2: &c2, NumeroQR: "3205550000",
		EstadoGestion: EstadoRetomar, Resultado: &resultado, ObservacionesGestion: &obs,
		Operacion: "Coltel", Tienda: "Bogota",
	}
	m := s.Masked()

	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	for _, secreto := range []string{"1032456789", "3001234567", "3109876543", "3205550000", "MARIA", "PEREZ", "GOMEZ"} {
		if strings.Contains(string(raw), secreto) {
			t.Errorf("la respuesta oculta todavía contiene %q: %s", secreto, raw)
		}
	}
	if m.NumeroDocumento != "******789" || m.NumeroContacto1 != "******567" || *m.NumeroContacto2 != "******543" || m.NumeroQR != "******000" {
		t.Errorf("solo debían verse los últimos 3 dígitos: %+v", m)
	}
	if m.NombreCliente != "MA*** PE*** GO***" {
		t.Errorf("el nombre debía quedar parcial: %q", m.NombreCliente)
	}
	if !m.DatosOcultos {
		t.Error("la respuesta debía avisar que los datos van ocultos")
	}
	if m.EstadoGestion != EstadoRetomar || *m.Resultado != resultado || *m.ObservacionesGestion != obs ||
		m.Operacion != "Coltel" || m.Tienda != "Bogota" || m.ID != 42 {
		t.Errorf("la gestión debía verse completa: %+v", m)
	}
	// La original no cambia: quien tiene la solicitud tomada la ve completa.
	if s.NumeroDocumento != "1032456789" || *s.NumeroContacto2 != "3109876543" || s.DatosOcultos {
		t.Errorf("Masked no debía modificar la solicitud original: %+v", s)
	}
}

func TestMaskAll(t *testing.T) {
	items := []Solicitud{{NumeroDocumento: "1032456789"}, {NumeroDocumento: "52000111"}}
	masked := MaskAll(items)
	if len(masked) != 2 || masked[0].NumeroDocumento != "******789" || masked[1].NumeroDocumento != "******111" {
		t.Fatalf("MaskAll = %+v", masked)
	}
	if items[0].NumeroDocumento != "1032456789" {
		t.Fatal("MaskAll no debía modificar la lista original")
	}
	if got := MaskAll(nil); got == nil || len(got) != 0 {
		t.Fatal("una lista vacía debe seguir siendo una lista, no null")
	}
}
