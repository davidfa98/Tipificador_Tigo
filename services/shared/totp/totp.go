// Package totp implementa la verificación en dos pasos con códigos de un solo
// uso basados en el tiempo (TOTP, RFC 6238), la que usan Google Authenticator
// y Microsoft Authenticator: HMAC-SHA1, 6 dígitos y un código nuevo cada 30
// segundos. No depende de ningún servicio externo: el celular y el servidor
// calculan el mismo código a partir de un secreto compartido y de la hora.
//
// También genera los códigos de respaldo, de un solo uso, para entrar si el
// celular no está a mano.
package totp

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1" // TOTP estándar (RFC 6238): las apps autenticadoras usan HMAC-SHA1.
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

const (
	// Digits es la cantidad de dígitos del código.
	Digits = 6
	// Period es cada cuánto cambia el código.
	Period = 30 * time.Second
	// Skew es cuántos pasos de 30 segundos se aceptan antes o después del
	// actual: 1 tolera ±30 segundos de diferencia entre la hora del celular y
	// la del servidor.
	Skew = 1
	// SecretSize es el tamaño del secreto en bytes (160 bits, lo que
	// recomienda el RFC 4226 para HMAC-SHA1).
	SecretSize = 20
)

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewSecret genera un secreto aleatorio.
func NewSecret() ([]byte, error) {
	s := make([]byte, SecretSize)
	if _, err := rand.Read(s); err != nil {
		return nil, err
	}
	return s, nil
}

// EncodeSecret devuelve el secreto en base32, como lo piden las apps.
func EncodeSecret(secret []byte) string {
	return b32.EncodeToString(secret)
}

// DecodeSecret lee un secreto en base32. Acepta minúsculas y espacios.
func DecodeSecret(s string) ([]byte, error) {
	s = strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(s), " ", ""))
	s = strings.TrimRight(s, "=")
	out, err := b32.DecodeString(s)
	if err != nil || len(out) < 10 {
		return nil, errors.New("secreto TOTP inválido")
	}
	return out, nil
}

// GroupSecret separa el secreto en grupos de 4 para escribirlo a mano en la
// app cuando no se puede escanear el QR.
func GroupSecret(encoded string) string {
	var b strings.Builder
	for i, r := range encoded {
		if i > 0 && i%4 == 0 {
			b.WriteByte(' ')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// URL arma el enlace otpauth:// que va dentro del QR. issuer es el nombre que
// la app muestra (por ejemplo "Tipificador Tigo") y account, el del usuario.
func URL(issuer, account string, secret []byte) string {
	label := url.PathEscape(issuer) + ":" + url.PathEscape(account)
	q := url.Values{}
	q.Set("secret", EncodeSecret(secret))
	q.Set("issuer", issuer)
	q.Set("algorithm", "SHA1")
	q.Set("digits", fmt.Sprint(Digits))
	q.Set("period", fmt.Sprint(int(Period.Seconds())))
	return "otpauth://totp/" + label + "?" + q.Encode()
}

// Step es el número de paso de 30 segundos de un instante.
func Step(t time.Time) int64 {
	return t.Unix() / int64(Period.Seconds())
}

// CodeAt calcula el código de un paso (RFC 4226, sección 5.3).
func CodeAt(secret []byte, step int64) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step))
	mac := hmac.New(sha1.New, secret)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	bin := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	return fmt.Sprintf("%0*d", Digits, bin%1_000_000)
}

// Code calcula el código vigente en el instante t.
func Code(secret []byte, t time.Time) string {
	return CodeAt(secret, Step(t))
}

// NormalizeCode deja solo los dígitos de lo que escribió el usuario
// ("123 456" o "123-456" valen como "123456").
func NormalizeCode(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		} else if r != ' ' && r != '-' {
			return ""
		}
	}
	return b.String()
}

// LooksLikeCode indica si el texto tiene forma de código de la app (6 dígitos).
func LooksLikeCode(s string) bool {
	return len(NormalizeCode(s)) == Digits
}

// Verify comprueba el código contra el secreto en el instante now, con la
// tolerancia de Skew pasos. Devuelve el paso en el que coincidió, para que
// quien llama pueda rechazar un código ya usado (un paso menor o igual al
// último aceptado). La comparación es de tiempo constante.
func Verify(secret []byte, code string, now time.Time) (step int64, ok bool) {
	code = NormalizeCode(code)
	if len(code) != Digits {
		return 0, false
	}
	cur := Step(now)
	matched := int64(0)
	for d := int64(-Skew); d <= Skew; d++ {
		if subtle.ConstantTimeCompare([]byte(CodeAt(secret, cur+d)), []byte(code)) == 1 {
			// Si coincide en dos pasos (casi imposible), se toma el más reciente.
			matched, ok = cur+d, true
		}
	}
	return matched, ok
}

// Códigos de respaldo ----------------------------------------------------------

// BackupCodes es cuántos códigos de respaldo se entregan al enrolarse.
const BackupCodes = 10

// backupAlphabet no tiene caracteres que se confundan al leerlos (0/O, 1/I/L).
const backupAlphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"

// backupLen es el largo de un código de respaldo: 10 caracteres de un alfabeto
// de 31 son unos 49 bits, imposibles de adivinar con el límite de intentos.
const backupLen = 10

// NewBackupCodes genera n códigos de respaldo, con la forma XXXXX-XXXXX.
func NewBackupCodes(n int) ([]string, error) {
	out := make([]string, 0, n)
	seen := map[string]bool{}
	for len(out) < n {
		raw := make([]byte, backupLen)
		if _, err := rand.Read(raw); err != nil {
			return nil, err
		}
		var b strings.Builder
		for i, x := range raw {
			if i == backupLen/2 {
				b.WriteByte('-')
			}
			// 31 no divide a 256: se descartan los valores que sesgarían la
			// distribución.
			for int(x) >= 256-256%len(backupAlphabet) {
				var one [1]byte
				if _, err := rand.Read(one[:]); err != nil {
					return nil, err
				}
				x = one[0]
			}
			b.WriteByte(backupAlphabet[int(x)%len(backupAlphabet)])
		}
		code := b.String()
		if !seen[code] {
			seen[code] = true
			out = append(out, code)
		}
	}
	return out, nil
}

// NormalizeBackupCode deja el código de respaldo sin guiones ni espacios y en
// mayúsculas, que es como se guarda su huella. Devuelve "" si no tiene la
// forma de un código de respaldo.
func NormalizeBackupCode(s string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		switch {
		case r == '-' || r == ' ':
		case strings.ContainsRune(backupAlphabet, r):
			b.WriteRune(r)
		default:
			return ""
		}
	}
	if b.Len() != backupLen {
		return ""
	}
	return b.String()
}
