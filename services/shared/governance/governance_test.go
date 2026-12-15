package governance

import "testing"

func TestNormalizeName(t *testing.T) {
	cases := map[string]string{
		"  josé   maría  peña ": "JOSE MARIA PEÑA",
		"Ana\tLucía\nGómez":     "ANA LUCIA GOMEZ",
		"o'connor  pérez-núñez": "O'CONNOR PEREZ-NUÑEZ",
	}
	for in, want := range cases {
		if got := NormalizeName(in); got != want {
			t.Errorf("NormalizeName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestValidName(t *testing.T) {
	valid := []string{"JOSE PEÑA", "O'CONNOR PEREZ-NUÑEZ", "ANA"}
	invalid := []string{"", "AB", "JUAN 123", "<SCRIPT>", " JUAN", "juan perez"}
	for _, s := range valid {
		if !ValidName(s) {
			t.Errorf("ValidName(%q) debería ser válido", s)
		}
	}
	for _, s := range invalid {
		if ValidName(s) {
			t.Errorf("ValidName(%q) debería ser inválido", s)
		}
	}
}

func TestPhone(t *testing.T) {
	if got := NormalizePhone(" 300-123 45.67 "); got != "3001234567" {
		t.Errorf("NormalizePhone = %q", got)
	}
	valid := []string{"3001234567", "6012345678"}
	invalid := []string{"", "300123456", "30012345678", "30012345a7", "+573001234567"}
	for _, s := range valid {
		if !ValidPhone(s) {
			t.Errorf("ValidPhone(%q) debería ser válido", s)
		}
	}
	for _, s := range invalid {
		if ValidPhone(NormalizePhone(s)) {
			t.Errorf("ValidPhone(%q) debería ser inválido", s)
		}
	}
}

func TestDocument(t *testing.T) {
	if got := NormalizeDocument(" 1.032.456-789 "); got != "1032456789" {
		t.Errorf("NormalizeDocument = %q", got)
	}
	cc := `^[0-9]{6,10}$`
	ce := `^[A-Z0-9]{5,10}$`
	if !ValidDocument("1032456789", cc) || ValidDocument("12345", cc) || ValidDocument("12345678901", cc) || ValidDocument("AB12345", cc) {
		t.Error("regla de cédula incorrecta")
	}
	if !ValidDocument("E123456", ce) || ValidDocument("E12", ce) {
		t.Error("regla de extranjería incorrecta")
	}
	if !ValidDocument("PASS12345", "") || ValidDocument("12", "") {
		t.Error("regla por defecto incorrecta")
	}
	if ValidDocument("123456", "([") {
		t.Error("una regla inválida no debe aceptar documentos")
	}
}

func TestLabelAndCode(t *testing.T) {
	if got := NormalizeLabel("  santa   MARTA centro "); got != "Santa Marta Centro" {
		t.Errorf("NormalizeLabel = %q", got)
	}
	cases := map[string]string{
		"Santa Marta":         "SANTA_MARTA",
		"  Cédula ciudadanía": "CEDULA_CIUDADANIA",
		"Año/Nuevo -- 2":      "ANO_NUEVO_2",
	}
	for in, want := range cases {
		if got := CodeFromLabel(in); got != want {
			t.Errorf("CodeFromLabel(%q) = %q, want %q", in, got, want)
		}
		if !ValidCode(CodeFromLabel(in)) {
			t.Errorf("código inválido para %q", in)
		}
	}
}

func TestEmail(t *testing.T) {
	valid := []string{"a@b.co", "nombre.apellido+x@sub.dominio.com.co"}
	invalid := []string{"", "a@b", "a b@c.com", "@c.com", "a@.com", "a@c..com"}
	for _, s := range valid {
		if !ValidEmail(s) {
			t.Errorf("ValidEmail(%q) debería ser válido", s)
		}
	}
	for _, s := range invalid {
		if ValidEmail(s) {
			t.Errorf("ValidEmail(%q) debería ser inválido", s)
		}
	}
}

func TestPassword(t *testing.T) {
	if ValidatePassword("Clave2026", "1023456789") != "" {
		t.Error("contraseña válida rechazada")
	}
	// Corta, sin números, sin letras e igual a la cédula con la que se ingresa.
	for _, p := range []string{"corta1", "sololetras", "12345678", "1023456789"} {
		if ValidatePassword(p, "1023456789") == "" {
			t.Errorf("contraseña %q debería rechazarse", p)
		}
	}
}

func TestCedulaAsUsername(t *testing.T) {
	for in, want := range map[string]string{
		" 1023456789 ":  "1023456789",
		"1.023.456.789": "1023456789",
		"79 456 123":    "79456123",
		"1,023,456":     "1023456",
		"Admin":         "admin",
		"sup.call":      "sup.call",
		"qa.call1":      "qa.call1",
	} {
		if got := NormalizeUsername(in); got != want {
			t.Errorf("NormalizeUsername(%q) = %q, se esperaba %q", in, got, want)
		}
	}
	for _, ok := range []string{"12345", "79456123", "1023456789", "123456789012"} {
		if !ValidCedula(ok) {
			t.Errorf("ValidCedula(%q) debería ser válida", ok)
		}
	}
	for _, bad := range []string{"", "1234", "1234567890123", "admin", "qa.call1", "10234567a9", "1.023.456", " 1023456789"} {
		if ValidCedula(bad) {
			t.Errorf("ValidCedula(%q) debería ser inválida", bad)
		}
	}
	// Ya no hay ingreso con usuarios de letras: lo que no sea una cédula no
	// pasa la validación ni siquiera después de normalizarlo.
	for _, in := range []string{"Admin", "sup.call", "juan perez", "1023456789x"} {
		if ValidCedula(NormalizeUsername(in)) {
			t.Errorf("%q no debería aceptarse como usuario de ingreso", in)
		}
	}
}

func TestObservation(t *testing.T) {
	if got := NormalizeObservation("  cliente   acepta \r\n  oferta  \n"); got != "cliente acepta\noferta" {
		t.Errorf("NormalizeObservation = %q", got)
	}
}

// Un byte nulo o un carácter de control nunca llega a la base: PostgreSQL
// rechaza el nulo dentro de un texto y la petición terminaba en un error 500.
func TestCleanQuitaLoQueNoEsTexto(t *testing.T) {
	cases := map[string]string{
		"Texto normal con ñ y tildes áéí":  "Texto normal con ñ y tildes áéí",
		"con nulo \x00 en medio":           "con nulo  en medio",
		"\x00\x00\x00":                     "",
		"control \x01\x02\x08 raro":        "control  raro",
		"inválido \xff\xfe utf8":           "inválido  utf8",
		"conserva\tla tabulación\ny salto": "conserva\tla tabulación\ny salto",
	}
	for in, want := range cases {
		if got := Clean(in); got != want {
			t.Errorf("Clean(%q) = %q, se esperaba %q", in, got, want)
		}
	}
	if got := NormalizeObservation("Línea uno\x00\r\n  línea   dos\x00  "); got != "Línea uno\nlínea dos" {
		t.Errorf("NormalizeObservation dejó pasar el nulo: %q", got)
	}
	if got := NormalizeName("José\x00  Pérez"); got != "JOSE PEREZ" {
		t.Errorf("NormalizeName = %q", got)
	}
	if got := NormalizeDocument("12\x00345"); got != "12345" {
		t.Errorf("NormalizeDocument = %q", got)
	}
	if got := NormalizePhone("300\x00 123 4567"); got != "3001234567" {
		t.Errorf("NormalizePhone = %q", got)
	}
	if got := NormalizeLabel("  nueva\x00 tienda "); got != "Nueva Tienda" {
		t.Errorf("NormalizeLabel = %q", got)
	}
}
