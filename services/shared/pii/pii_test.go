package pii

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

func testKey(t *testing.T) string {
	t.Helper()
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(b)
}

func TestKeyMustBe32Bytes(t *testing.T) {
	for _, bad := range []string{"", "corta", "REEMPLAZAR_EN_DIGITALOCEAN", base64.StdEncoding.EncodeToString(make([]byte, 16))} {
		if _, err := New(bad); err == nil {
			t.Errorf("New(%q) debía rechazar la llave", bad)
		}
	}
	// Se acepta base64 estándar o de URL, con o sin relleno.
	raw := make([]byte, 32)
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if _, err := New(enc.EncodeToString(raw)); err != nil {
			t.Errorf("debía aceptar la llave: %v", err)
		}
	}
}

func TestEncryptRoundTrip(t *testing.T) {
	c, err := New(testKey(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, plain := range []string{"1032456789", "E123456", "3001234567", ""} {
		enc, err := c.Encrypt(Document, plain)
		if err != nil {
			t.Fatal(err)
		}
		if !IsEncrypted(enc) || (plain != "" && strings.Contains(enc, plain)) {
			t.Fatalf("el valor guardado no quedó cifrado: %q", enc)
		}
		got, err := c.Decrypt(Document, enc)
		if err != nil || got != plain {
			t.Fatalf("Decrypt = %q, %v; se esperaba %q", got, err, plain)
		}
	}
}

// El mismo dato cifrado dos veces da valores distintos: la columna cifrada no
// revela qué clientes se repiten.
func TestEncryptIsRandomized(t *testing.T) {
	c, _ := New(testKey(t))
	a, _ := c.Encrypt(Phone, "3001234567")
	b, _ := c.Encrypt(Phone, "3001234567")
	if a == b {
		t.Fatal("dos cifrados del mismo dato no deben coincidir")
	}
}

func TestDecryptRejectsWrongKeyTamperingAndWrongField(t *testing.T) {
	c, _ := New(testKey(t))
	other, _ := New(testKey(t))
	enc, _ := c.Encrypt(Document, "1032456789")

	if _, err := other.Decrypt(Document, enc); !errors.Is(err, ErrDecrypt) {
		t.Errorf("con otra llave debía fallar: %v", err)
	}
	// Un teléfono cifrado no se puede leer como documento.
	if _, err := c.Decrypt(Phone, enc); !errors.Is(err, ErrDecrypt) {
		t.Errorf("con otra clase de dato debía fallar: %v", err)
	}
	tampered := enc[:len(enc)-2] + "AA"
	if tampered == enc {
		tampered = enc[:len(enc)-2] + "BB"
	}
	if _, err := c.Decrypt(Document, tampered); !errors.Is(err, ErrDecrypt) {
		t.Errorf("un dato alterado debía fallar: %v", err)
	}
	if _, err := c.Decrypt(Document, Prefix+"###"); !errors.Is(err, ErrDecrypt) {
		t.Errorf("un dato mal formado debía fallar: %v", err)
	}
}

// Las filas anteriores al cifrado se leen tal cual hasta que se cifran.
func TestDecryptPassesPlaintextThrough(t *testing.T) {
	c, _ := New(testKey(t))
	if got, err := c.Decrypt(Document, "1032456789"); err != nil || got != "1032456789" {
		t.Fatalf("Decrypt de un valor en claro = %q, %v", got, err)
	}
}

func TestIndexIsStableAndKeyed(t *testing.T) {
	key := testKey(t)
	c1, _ := New(key)
	c2, _ := New(key)
	other, _ := New(testKey(t))

	if c1.Index(Document, "1032456789") != c2.Index(Document, "1032456789") {
		t.Error("la huella del mismo dato con la misma llave debe coincidir")
	}
	if c1.Index(Document, "1032456789") == c1.Index(Document, "1032456780") {
		t.Error("datos distintos deben dar huellas distintas")
	}
	// El mismo número como documento y como teléfono no coincide.
	if c1.Index(Document, "3001234567") == c1.Index(Phone, "3001234567") {
		t.Error("la huella depende de la clase de dato")
	}
	if c1.Index(Document, "1032456789") == other.Index(Document, "1032456789") {
		t.Error("la huella depende de la llave")
	}
	if got := c1.Index(Document, "1032456789"); len(got) != 32 || strings.Contains(got, "1032456789") {
		t.Errorf("huella inesperada: %q", got)
	}
}

func TestOptionalValues(t *testing.T) {
	c, _ := New(testKey(t))
	if enc, err := c.EncryptPtr(Phone, nil); enc != nil || err != nil {
		t.Error("un teléfono opcional vacío sigue vacío")
	}
	if c.IndexPtr(Phone, nil) != nil || MaskTailPtr(nil) != nil {
		t.Error("un valor opcional vacío sigue vacío")
	}
	p := "3001234567"
	enc, err := c.EncryptPtr(Phone, &p)
	if err != nil || enc == nil || !IsEncrypted(*enc) {
		t.Fatalf("EncryptPtr = %v, %v", enc, err)
	}
	dec, err := c.DecryptPtr(Phone, enc)
	if err != nil || dec == nil || *dec != p {
		t.Fatalf("DecryptPtr = %v, %v", dec, err)
	}
}

func TestMaskTail(t *testing.T) {
	cases := map[string]string{
		"1032456789": "******789",
		"3001234567": "******567",
		"E123456":    "******456",
		"1234":       "******234",
		// Un dato de 3 caracteres o menos no muestra nada.
		"123": "******",
		"":    "******",
	}
	for in, want := range cases {
		if got := MaskTail(in); got != want {
			t.Errorf("MaskTail(%q) = %q, se esperaba %q", in, got, want)
		}
	}
}

func TestMaskName(t *testing.T) {
	cases := map[string]string{
		"MARIA PEREZ GOMEZ":     "MA*** PE*** GO***",
		"ANA DE LA CRUZ":        "AN*** DE LA CR***",
		"  JOSE   NUÑEZ ":       "JO*** NU***",
		"ÑUSTES":                "ÑU***",
		"":                      "",
		"MARIA FERNANDA O'NEIL": "MA*** FE*** O'***",
	}
	for in, want := range cases {
		if got := MaskName(in); got != want {
			t.Errorf("MaskName(%q) = %q, se esperaba %q", in, got, want)
		}
	}
}
