package totp

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

// Vectores de prueba del RFC 6238 (apéndice B) para HMAC-SHA1. El RFC usa 8
// dígitos; con 6 son los últimos 6.
func TestRFC6238(t *testing.T) {
	secret := []byte("12345678901234567890")
	for _, tc := range []struct {
		unix int64
		want string
	}{
		{59, "287082"},
		{1111111109, "081804"},
		{1111111111, "050471"},
		{1234567890, "005924"},
		{2000000000, "279037"},
		{20000000000, "353130"},
	} {
		if got := Code(secret, time.Unix(tc.unix, 0)); got != tc.want {
			t.Errorf("t=%d: %s, se esperaba %s", tc.unix, got, tc.want)
		}
	}
}

// Se acepta el código del paso actual y el de un paso antes o después (±30
// segundos de diferencia de hora), pero no más.
func TestVerifyToleranceAndStep(t *testing.T) {
	secret, err := NewSecret()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_015, 0)
	cur := Step(now)
	for _, d := range []int64{-1, 0, 1} {
		step, ok := Verify(secret, CodeAt(secret, cur+d), now)
		if !ok || step != cur+d {
			t.Errorf("desfase de %d pasos debía aceptarse: ok=%v paso=%d", d, ok, step)
		}
	}
	for _, d := range []int64{-3, -2, 2, 3} {
		if _, ok := Verify(secret, CodeAt(secret, cur+d), now); ok {
			t.Errorf("desfase de %d pasos debía rechazarse", d)
		}
	}
	code := Code(secret, now)
	if _, ok := Verify(secret, code[:3]+" "+code[3:], now); !ok {
		t.Error("debía aceptar el código con un espacio en medio")
	}
	for _, bad := range []string{"", "12345", "1234567", "abcdef", "12a456"} {
		if _, ok := Verify(secret, bad, now); ok {
			t.Errorf("debía rechazar %q", bad)
		}
	}
}

// El enlace del QR lleva lo que esperan Google y Microsoft Authenticator.
func TestURL(t *testing.T) {
	secret := []byte("12345678901234567890")
	raw := URL("Tipificador Tigo", "1000000001", secret)
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if u.Scheme != "otpauth" || u.Host != "totp" || u.Path != "/Tipificador Tigo:1000000001" {
		t.Fatalf("enlace inesperado: %s", raw)
	}
	q := u.Query()
	if q.Get("secret") != "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ" || q.Get("issuer") != "Tipificador Tigo" ||
		q.Get("digits") != "6" || q.Get("period") != "30" || q.Get("algorithm") != "SHA1" {
		t.Fatalf("parámetros inesperados: %v", q)
	}
	back, err := DecodeSecret(strings.ToLower(GroupSecret(q.Get("secret"))))
	if err != nil || string(back) != string(secret) {
		t.Fatalf("el secreto agrupado debía leerse igual: %v %q", err, back)
	}
}

func TestBackupCodes(t *testing.T) {
	codes, err := NewBackupCodes(BackupCodes)
	if err != nil {
		t.Fatal(err)
	}
	if len(codes) != BackupCodes {
		t.Fatalf("se esperaban %d códigos: %d", BackupCodes, len(codes))
	}
	seen := map[string]bool{}
	for _, c := range codes {
		if len(c) != 11 || c[5] != '-' {
			t.Errorf("forma inesperada: %q", c)
		}
		n := NormalizeBackupCode(strings.ToLower(c))
		if len(n) != 10 || strings.Contains(n, "-") {
			t.Errorf("normalización inesperada de %q: %q", c, n)
		}
		if seen[n] {
			t.Errorf("código repetido: %s", c)
		}
		seen[n] = true
		if LooksLikeCode(c) {
			t.Errorf("un código de respaldo no debe confundirse con uno de la app: %s", c)
		}
	}
	for _, bad := range []string{"", "ABCDE", "ABCDE-FGHI0", "ABCDE-FGHIJK", "ÁBCDE-FGHJK"} {
		if NormalizeBackupCode(bad) != "" {
			t.Errorf("debía rechazar %q", bad)
		}
	}
}
