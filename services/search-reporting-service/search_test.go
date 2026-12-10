package main

import (
	"strings"
	"testing"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/pii"
)

// testKey es una llave de 32 bytes en base64 solo para las pruebas.
const testKey = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="

func testCipher(t *testing.T) *pii.Cipher {
	t.Helper()
	c, err := pii.New(testKey)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestBuildSearch(t *testing.T) {
	c := testCipher(t)
	docHash := func(s string) string { return c.Index(pii.Document, s) }
	telHash := func(s string) string { return c.Index(pii.Phone, s) }
	cases := []struct {
		q, by     string
		wantErr   bool
		wantInSQL string
		wantArgs  []any
	}{
		// Documento y teléfono se buscan por la huella del número completo;
		// el dato en claro solo se compara con las filas aún sin cifrar.
		{"1.032.456.789", "auto", false, "s.numero_documento_hash = $1",
			[]any{docHash("1032456789"), telHash("1032456789"), int64(1032456789), "1032456789"}},
		{"1.032.456.789", "documento", false, "s.numero_documento_hash = $1",
			[]any{docHash("1032456789"), "1032456789"}},
		{"123", "documento", true, "", nil},
		{"300 123 4567", "telefono", false, "s.numero_qr_hash = $1", []any{telHash("3001234567"), "3001234567"}},
		{"30012345", "telefono", true, "", nil},
		{" josé  pérez ", "nombre", false, "nombre_cliente LIKE", []any{"%JOSE PEREZ%"}},
		{"jo", "nombre", true, "", nil},
		{"100%_x", "nombre", false, "LIKE", []any{`%100\%\_X%`}},
		{"42", "id", false, "s.id = $1", []any{int64(42)}},
		{"abc", "id", true, "", nil},
		{"e123456", "auto", false, "s.numero_documento_hash = $2", []any{"%E123456%", docHash("E123456"), "E123456"}},
		{"x", "otro", true, "", nil},
	}
	for _, tc := range cases {
		clause, args, msg := buildSearch(c, tc.q, tc.by)
		if (msg != "") != tc.wantErr {
			t.Errorf("buildSearch(%q, %q) error = %q, wantErr %v", tc.q, tc.by, msg, tc.wantErr)
			continue
		}
		if tc.wantErr {
			continue
		}
		if !strings.Contains(clause, tc.wantInSQL) {
			t.Errorf("buildSearch(%q, %q) cláusula = %q, falta %q", tc.q, tc.by, clause, tc.wantInSQL)
		}
		if len(args) != len(tc.wantArgs) {
			t.Errorf("buildSearch(%q, %q) args = %v, want %v", tc.q, tc.by, args, tc.wantArgs)
			continue
		}
		for i := range args {
			if args[i] != tc.wantArgs[i] {
				t.Errorf("buildSearch(%q, %q) arg%d = %v, want %v", tc.q, tc.by, i, args[i], tc.wantArgs[i])
			}
		}
	}
}

// El número que escribe el usuario no viaja a la base para compararse con las
// filas cifradas: se compara su huella. Y la huella de un documento no sirve
// para encontrar un teléfono con los mismos dígitos.
func TestBuildSearchUsesSeparateIndexesForDocumentAndPhone(t *testing.T) {
	c := testCipher(t)
	_, args, msg := buildSearch(c, "3001234567", "auto")
	if msg != "" {
		t.Fatal(msg)
	}
	if args[0] == args[1] {
		t.Fatal("la huella de documento y la de teléfono no deben coincidir para el mismo número")
	}
	for _, i := range []int{0, 1} {
		h, _ := args[i].(string)
		if len(h) != 32 || strings.Contains(h, "3001234567") {
			t.Fatalf("arg%d = %q: se esperaba una huella de 32 caracteres", i, h)
		}
	}
}

// A la condición de búsqueda se le añade el alcance del usuario con AND. Para
// que ese AND cubra toda la búsqueda, ninguna condición puede dejar un OR
// suelto: todos van dentro de paréntesis. Si quedara uno fuera, la otra rama
// del OR saltaría el filtro por entidad o por regional.
func TestBuildSearchNoDejaUnORFueraDeParentesis(t *testing.T) {
	c := testCipher(t)
	for _, tc := range []struct{ q, by string }{
		{"1032456789", "auto"}, {"1032456789", ""}, {"e123456", "auto"}, {"jose perez", "auto"},
		{"1032456789", "documento"}, {"3001234567", "telefono"}, {"jose perez", "nombre"}, {"42", "id"},
	} {
		cond, _, msg := buildSearch(c, tc.q, tc.by)
		if msg != "" {
			t.Fatalf("buildSearch(%q, %q): %s", tc.q, tc.by, msg)
		}
		depth := 0
		for i, r := range cond {
			switch r {
			case '(':
				depth++
			case ')':
				depth--
			}
			if depth < 0 {
				t.Fatalf("buildSearch(%q, %q): paréntesis sin abrir en %q", tc.q, tc.by, cond)
			}
			if depth == 0 && strings.HasPrefix(cond[i:], "OR ") {
				t.Errorf("buildSearch(%q, %q) deja un OR fuera de paréntesis: %q", tc.q, tc.by, cond)
			}
		}
		if depth != 0 {
			t.Errorf("buildSearch(%q, %q): paréntesis sin cerrar en %q", tc.q, tc.by, cond)
		}
	}
}
