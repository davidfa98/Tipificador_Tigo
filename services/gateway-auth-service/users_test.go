package main

import (
	"slices"
	"strings"
	"testing"
)

func TestSearchTerms(t *testing.T) {
	cases := []struct {
		q    string
		want []string
	}{
		{"", nil},
		{"   ", nil},
		{"María", []string{"%maria%"}},
		{"  NÚÑEZ   peña ", []string{"%nunez%", "%pena%"}},
		// Una cédula se busca solo con sus dígitos, como quiera que se escriba.
		{"1.023.456.789", []string{"%1023456789%"}},
		{" 1023 456 ", []string{"%1023456%"}},
		// Nombre y parte de la cédula a la vez.
		{"ana 9900", []string{"%ana%", "%9900%"}},
		// Los comodines de LIKE se buscan como texto.
		{`100%_\`, []string{`%100\%\_\\%`}},
		// Los caracteres de control se ignoran: la base no acepta un nulo en un texto.
		{"ana\x00\tluz\n", []string{"%ana%", "%luz%"}},
		{"\x00", nil},
		// Como máximo cinco palabras.
		{"a b c d e f g", []string{"%a%", "%b%", "%c%", "%d%", "%e%"}},
	}
	for _, c := range cases {
		if got := searchTerms(c.q); !slices.Equal(got, c.want) {
			t.Errorf("searchTerms(%q) = %q, se esperaba %q", c.q, got, c.want)
		}
	}
	if long := searchTerms(strings.Repeat("ñ", 500)); len(long) != 1 || len(long[0]) != usersSearchMaxLen+2 {
		t.Errorf("el texto buscado debía recortarse a %d caracteres: %q", usersSearchMaxLen, long)
	}
}
