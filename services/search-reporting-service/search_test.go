package main

import (
	"strings"
	"testing"
)

func TestBuildSearch(t *testing.T) {
	cases := []struct {
		q, by     string
		wantErr   bool
		wantInSQL string
		wantArg0  any
	}{
		{"1.032.456.789", "auto", false, "numero_documento = $1", "1032456789"},
		{"300 123 4567", "telefono", false, "numero_qr = $1", "3001234567"},
		{"30012345", "telefono", true, "", nil},
		{" josé  pérez ", "nombre", false, "nombre_cliente LIKE", "%JOSE PEREZ%"},
		{"jo", "nombre", true, "", nil},
		{"100%_x", "nombre", false, "LIKE", `%100\%\_X%`},
		{"42", "id", false, "s.id = $1", int64(42)},
		{"abc", "id", true, "", nil},
		{"e123456", "auto", false, "numero_documento = $2", "%E123456%"},
		{"x", "otro", true, "", nil},
	}
	for _, c := range cases {
		clause, args, msg := buildSearch(c.q, c.by)
		if (msg != "") != c.wantErr {
			t.Errorf("buildSearch(%q, %q) error = %q, wantErr %v", c.q, c.by, msg, c.wantErr)
			continue
		}
		if c.wantErr {
			continue
		}
		if !strings.Contains(clause, c.wantInSQL) {
			t.Errorf("buildSearch(%q, %q) cláusula = %q, falta %q", c.q, c.by, clause, c.wantInSQL)
		}
		if args[0] != c.wantArg0 {
			t.Errorf("buildSearch(%q, %q) arg0 = %v, want %v", c.q, c.by, args[0], c.wantArg0)
		}
	}
}
