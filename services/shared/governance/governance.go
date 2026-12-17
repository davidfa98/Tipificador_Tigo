// Package governance concentra las reglas de calidad y gobernanza de datos:
// normalización de texto y validación de teléfonos, documentos, correos,
// usuarios y contraseñas. Es la única fuente de verdad para todos los servicios.
package governance

import (
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"
	"unicode/utf8"
)

// Reglas básicas.
const (
	PhoneDigits        = 10
	NameMinLen         = 3
	NameMaxLen         = 120
	ObservationMaxLen  = 2000
	ObservationMinLen  = 5
	PasswordMinLen     = 8
	PasswordMaxLen     = 72 // límite de bcrypt
	DefaultDocPattern  = `^[A-Z0-9]{5,15}$`
	CatalogLabelMaxLen = 80
	// EscalationOtherMaxLen es el máximo del texto de «¿Cuál otro motivo?».
	EscalationOtherMaxLen = 200
	// EscalationOtherCode es el código del motivo de escalamiento que exige
	// escribir cuál («Otro motivo»).
	EscalationOtherCode = "OTRO_MOTIVO"
)

var (
	phoneRe     = regexp.MustCompile(`^[0-9]{10}$`)
	nameRe      = regexp.MustCompile(`^[A-ZÑ][A-ZÑ '.\-]*$`)
	cedulaRe    = regexp.MustCompile(`^[0-9]{5,12}$`)
	cedulaSepRe = regexp.MustCompile(`^[0-9][0-9 .,'-]*$`)
	emailRe     = regexp.MustCompile(`^[A-Za-z0-9._%+\-]+@[A-Za-z0-9](?:[A-Za-z0-9\-]*[A-Za-z0-9])?(?:\.[A-Za-z0-9](?:[A-Za-z0-9\-]*[A-Za-z0-9])?)*\.[A-Za-z]{2,}$`)
	codeRe      = regexp.MustCompile(`^[A-Z0-9_]{1,40}$`)
)

var accentMap = map[rune]rune{
	'Á': 'A', 'À': 'A', 'Ä': 'A', 'Â': 'A', 'É': 'E', 'È': 'E', 'Ë': 'E', 'Ê': 'E',
	'Í': 'I', 'Ì': 'I', 'Ï': 'I', 'Î': 'I', 'Ó': 'O', 'Ò': 'O', 'Ö': 'O', 'Ô': 'O',
	'Ú': 'U', 'Ù': 'U', 'Ü': 'U', 'Û': 'U',
}

// CollapseSpaces recorta los extremos y reduce cualquier secuencia de espacios
// en blanco a un solo espacio. También quita lo que no es texto (ver Clean).
func CollapseSpaces(s string) string {
	return strings.Join(strings.Fields(Clean(s)), " ")
}

// Clean quita de un texto lo que nunca es un dato válido y la base de datos
// rechaza o guarda mal: bytes que no son UTF-8 y caracteres de control (entre
// ellos el byte nulo, que PostgreSQL no admite en un texto). Conserva los
// espacios en blanco, incluidos el salto de línea y la tabulación.
func Clean(s string) string {
	clean := true
	for _, r := range s {
		if r == utf8.RuneError || (unicode.IsControl(r) && !unicode.IsSpace(r)) {
			clean = false
			break
		}
	}
	if clean {
		return s
	}
	return strings.Map(func(r rune) rune {
		if r == utf8.RuneError || (unicode.IsControl(r) && !unicode.IsSpace(r)) {
			return -1
		}
		return r
	}, s)
}

// stripAccents quita tildes y diéresis de un texto en mayúsculas; conserva la Ñ.
func stripAccents(upper string) string {
	return strings.Map(func(r rune) rune {
		if m, ok := accentMap[r]; ok {
			return m
		}
		return r
	}, upper)
}

// NormalizeName deja el nombre en mayúsculas, sin tildes y sin espacios dobles.
// Guardar y buscar con la misma forma evita duplicados por diferencias de digitación.
func NormalizeName(s string) string {
	return stripAccents(strings.ToUpper(CollapseSpaces(s)))
}

// ValidName valida un nombre ya normalizado.
func ValidName(s string) bool {
	n := utf8.RuneCountInString(s)
	return n >= NameMinLen && n <= NameMaxLen && nameRe.MatchString(s)
}

// NormalizeLabel deja una etiqueta de catálogo con capitalización consistente:
// primera letra de cada palabra en mayúscula y el resto en minúscula.
func NormalizeLabel(s string) string {
	words := strings.Fields(Clean(s))
	for i, w := range words {
		r := []rune(strings.ToLower(w))
		r[0] = unicode.ToUpper(r[0])
		words[i] = string(r)
	}
	return strings.Join(words, " ")
}

// NormalizeSentence deja un texto corto con forma de frase: sin espacios
// dobles ni en los extremos y con la primera letra en mayúscula. El resto se
// respeta como se escribió. Es la forma de los motivos de escalamiento y del
// texto de «otro motivo».
func NormalizeSentence(s string) string {
	s = CollapseSpaces(s)
	if s == "" {
		return s
	}
	r, size := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[size:]
}

// CodeFromLabel genera el código de catálogo: mayúsculas, sin tildes y con
// guion bajo en lugar de cualquier otro carácter.
func CodeFromLabel(s string) string {
	up := stripAccents(strings.ToUpper(CollapseSpaces(s)))
	up = strings.ReplaceAll(up, "Ñ", "N")
	var b strings.Builder
	lastUnderscore := true
	for _, r := range up {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastUnderscore = false
		} else if !lastUnderscore {
			b.WriteByte('_')
			lastUnderscore = true
		}
	}
	code := strings.TrimRight(b.String(), "_")
	if len(code) > 40 {
		code = strings.TrimRight(code[:40], "_")
	}
	return code
}

// ValidCode valida un código de catálogo.
func ValidCode(s string) bool { return codeRe.MatchString(s) }

// NormalizePhone quita separadores habituales (espacios, guiones, puntos y
// paréntesis). No recorta dígitos: un número con más o menos de 10 se rechaza.
func NormalizePhone(s string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case ' ', '-', '.', '(', ')', '\t':
			return -1
		}
		return r
	}, strings.TrimSpace(Clean(s)))
}

// ValidPhone exige exactamente 10 dígitos.
func ValidPhone(s string) bool { return phoneRe.MatchString(s) }

// NormalizeDocument quita separadores y deja el documento en mayúsculas.
func NormalizeDocument(s string) string {
	return strings.ToUpper(strings.Map(func(r rune) rune {
		switch r {
		case ' ', '-', '.', ',', '\t':
			return -1
		}
		return r
	}, strings.TrimSpace(Clean(s))))
}

// ValidDocument valida el documento normalizado contra la regla de su tipo.
// Si el tipo no define regla se aplica la regla básica por defecto.
func ValidDocument(doc, pattern string) bool {
	if strings.TrimSpace(pattern) == "" {
		pattern = DefaultDocPattern
	}
	re := compiled(pattern)
	return re != nil && re.MatchString(doc)
}

// patterns guarda las reglas de documento ya compiladas: son las pocas del
// catálogo de tipos de documento y se usan en cada registro del formulario.
var patterns sync.Map

// maxPatterns acota esa memoria. Las reglas salen del catálogo, así que el
// tope solo se alcanzaría editando el catálogo cientos de veces.
const maxPatterns = 256

var patternCount atomic.Int32

// compiled devuelve la expresión compilada, o nil si no es válida.
func compiled(pattern string) *regexp.Regexp {
	if v, ok := patterns.Load(pattern); ok {
		re, _ := v.(*regexp.Regexp)
		return re
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		re = nil
	}
	if patternCount.Add(1) <= maxPatterns {
		patterns.Store(pattern, re)
	}
	return re
}

// ValidPattern indica si la expresión regular es utilizable como regla.
func ValidPattern(pattern string) bool {
	if len(pattern) > 200 {
		return false
	}
	_, err := regexp.Compile(pattern)
	return err == nil
}

// NormalizeEmail recorta y pasa a minúsculas.
func NormalizeEmail(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// ValidEmail valida el formato de un correo electrónico. Lo usa el correo de
// cada usuario, al que la mesa de ayuda le envía los avisos de sus casos.
func ValidEmail(s string) bool { return len(s) <= 254 && emailRe.MatchString(s) }

// CedulaRuleMessage describe la regla de la cédula con la que se ingresa.
const CedulaRuleMessage = "Escribe la cédula solo con números, entre 5 y 12 dígitos."

// NormalizeUsername prepara el usuario de ingreso, que es la cédula: recorta
// y, si el texto es un número con separadores (1.023.456.789), deja solo los
// dígitos. Cualquier otro texto se devuelve en minúsculas y no pasa ValidCedula.
func NormalizeUsername(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if cedulaSepRe.MatchString(s) {
		return strings.Map(func(r rune) rune {
			if r < '0' || r > '9' {
				return -1
			}
			return r
		}, s)
	}
	return s
}

// ValidCedula valida la cédula normalizada con la que ingresa un usuario:
// solo dígitos, de 5 a 12. Es el único formato de usuario de ingreso: se exige
// al crear o corregir un usuario y también al iniciar sesión.
func ValidCedula(s string) bool { return cedulaRe.MatchString(s) }

// NormalizeObservation recorta la observación y unifica saltos de línea.
func NormalizeObservation(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = CollapseSpaces(l)
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// ValidatePassword devuelve un mensaje de error o cadena vacía si cumple la
// política: 8 a 72 caracteres, al menos una letra y un número, y distinta del
// nombre de usuario.
func ValidatePassword(password, username string) string {
	n := utf8.RuneCountInString(password)
	if n < PasswordMinLen {
		return "La contraseña debe tener al menos 8 caracteres."
	}
	if len(password) > PasswordMaxLen {
		return "La contraseña no puede superar 72 caracteres."
	}
	var hasLetter, hasDigit bool
	for _, r := range password {
		if unicode.IsLetter(r) {
			hasLetter = true
		}
		if unicode.IsDigit(r) {
			hasDigit = true
		}
	}
	if !hasLetter || !hasDigit {
		return "La contraseña debe incluir letras y números."
	}
	if username != "" && strings.EqualFold(password, username) {
		return "La contraseña no puede ser igual a tu cédula."
	}
	return ""
}
