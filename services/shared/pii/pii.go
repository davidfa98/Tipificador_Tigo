// Package pii protege los datos personales del cliente: cifra el documento y
// los teléfonos antes de guardarlos, calcula la huella con la que se buscan sin
// descifrar y oculta los datos para quien solo debe ver una parte.
//
// Cifrado: AES-256-GCM con un nonce aleatorio por valor. El mismo dato cifrado
// dos veces da resultados distintos, así que quien robe la base no puede leer
// los datos ni saber cuáles se repiten mirando la columna cifrada.
//
// Huella (índice ciego): HMAC-SHA256 del dato normalizado, con otra llave. El
// mismo dato siempre da la misma huella, y por eso sirve para buscar por
// documento o teléfono completo y para detectar duplicados. Sin la llave no se
// puede calcular ni revertir, aunque los datos sean números cortos.
//
// Las dos llaves se derivan de DATA_ENCRYPTION_KEY, que solo conocen los
// servicios. La base de datos nunca la recibe.
package pii

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/config"
)

// Prefix marca un valor cifrado y su versión de formato.
const Prefix = "enc:v1:"

// KeyEnv es la variable de entorno con la llave maestra.
const KeyEnv = "DATA_ENCRYPTION_KEY"

// Field identifica la clase de dato. Queda atado al cifrado: un teléfono
// cifrado no se puede hacer pasar por un documento moviéndolo de columna.
type Field string

// Clases de dato protegidas.
const (
	Document Field = "doc"
	Phone    Field = "tel"
	// TOTPSecret es el secreto de la verificación en dos pasos de un usuario.
	TOTPSecret Field = "totp"
	// BackupCode es un código de respaldo de la verificación en dos pasos. Solo
	// se guarda su huella.
	BackupCode Field = "mfa_backup"
	// Email es un correo electrónico: el que registra cada usuario y que la
	// mesa de ayuda copia a sus casos para avisarle.
	Email Field = "correo"
)

// Cipher cifra, descifra y calcula huellas.
type Cipher struct {
	aead     cipher.AEAD
	indexKey []byte
}

// New crea el cifrador a partir de la llave maestra: 32 bytes en base64
// (por ejemplo, la salida de `openssl rand -base64 32`).
func New(key string) (*Cipher, error) {
	key = strings.TrimSpace(key)
	var master []byte
	var err error
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if master, err = enc.DecodeString(key); err == nil {
			break
		}
	}
	if err != nil || len(master) != 32 {
		return nil, fmt.Errorf("%s inválida: deben ser 32 bytes en base64 (genera una con: openssl rand -base64 32)", KeyEnv)
	}
	encKey, err := hkdf.Key(sha256.New, master, nil, "tipificador/cifrado/v1", 32)
	if err != nil {
		return nil, err
	}
	indexKey, err := hkdf.Key(sha256.New, master, nil, "tipificador/huella/v1", 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(encKey)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Cipher{aead: aead, indexKey: indexKey}, nil
}

// FromEnv crea el cifrador con la llave de DATA_ENCRYPTION_KEY. Sin llave el
// servicio no debe arrancar: guardaría datos personales en claro.
func FromEnv() (*Cipher, error) {
	key, err := config.Must(KeyEnv)
	if err != nil {
		return nil, err
	}
	return New(key)
}

// IsEncrypted indica si el valor guardado ya está cifrado.
func IsEncrypted(stored string) bool {
	return strings.HasPrefix(stored, Prefix)
}

// Encrypt cifra un valor para guardarlo.
func (c *Cipher) Encrypt(field Field, plain string) (string, error) {
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := c.aead.Seal(nonce, nonce, []byte(plain), []byte(field))
	return Prefix + base64.RawURLEncoding.EncodeToString(sealed), nil
}

// EncryptPtr cifra un valor opcional.
func (c *Cipher) EncryptPtr(field Field, plain *string) (*string, error) {
	if plain == nil {
		return nil, nil
	}
	out, err := c.Encrypt(field, *plain)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// ErrDecrypt indica que el valor no se pudo descifrar: la llave no es la que
// lo cifró o el dato fue alterado.
var ErrDecrypt = errors.New("no se pudo descifrar el dato: revisa que " + KeyEnv + " sea la llave con la que se guardó")

// Decrypt devuelve el valor en claro. Un valor que todavía no está cifrado
// (una fila anterior al cifrado o insertada a mano) se devuelve tal cual.
func (c *Cipher) Decrypt(field Field, stored string) (string, error) {
	if !IsEncrypted(stored) {
		return stored, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(stored, Prefix))
	if err != nil || len(raw) < c.aead.NonceSize()+c.aead.Overhead() {
		return "", ErrDecrypt
	}
	nonce, sealed := raw[:c.aead.NonceSize()], raw[c.aead.NonceSize():]
	plain, err := c.aead.Open(nil, nonce, sealed, []byte(field))
	if err != nil {
		return "", ErrDecrypt
	}
	return string(plain), nil
}

// DecryptPtr descifra un valor opcional.
func (c *Cipher) DecryptPtr(field Field, stored *string) (*string, error) {
	if stored == nil {
		return nil, nil
	}
	out, err := c.Decrypt(field, *stored)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// Index calcula la huella del valor ya normalizado. Es estable: el mismo valor
// siempre da la misma huella.
func (c *Cipher) Index(field Field, plain string) string {
	mac := hmac.New(sha256.New, c.indexKey)
	mac.Write([]byte(field))
	mac.Write([]byte{':'})
	mac.Write([]byte(plain))
	// 128 bits bastan para que dos valores distintos no coincidan y dejan el
	// índice de la base a la mitad de tamaño.
	return hex.EncodeToString(mac.Sum(nil)[:16])
}

// IndexPtr calcula la huella de un valor opcional.
func (c *Cipher) IndexPtr(field Field, plain *string) *string {
	if plain == nil {
		return nil
	}
	out := c.Index(field, *plain)
	return &out
}

// Ocultamiento ---------------------------------------------------------------

const (
	tailVisible = 3
	tailMask    = "******"
	nameVisible = 2
	nameMask    = "***"
)

// MaskTail oculta un documento o teléfono y deja ver solo sus últimos 3
// caracteres: ******789. La cantidad de asteriscos es fija, para no revelar el
// largo del dato.
func MaskTail(s string) string {
	r := []rune(s)
	if len(r) <= tailVisible {
		return tailMask
	}
	return tailMask + string(r[len(r)-tailVisible:])
}

// MaskTailPtr oculta un valor opcional.
func MaskTailPtr(s *string) *string {
	if s == nil {
		return nil
	}
	out := MaskTail(*s)
	return &out
}

// MaskName deja el nombre parcial: las dos primeras letras de cada palabra.
// "MARIA PEREZ GOMEZ" queda "MA*** PE*** GO***".
func MaskName(s string) string {
	words := strings.Fields(s)
	for i, w := range words {
		r := []rune(w)
		if len(r) > nameVisible {
			words[i] = string(r[:nameVisible]) + nameMask
		}
	}
	return strings.Join(words, " ")
}
