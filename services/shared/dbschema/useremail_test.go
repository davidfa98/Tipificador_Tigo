package dbschema

import (
	"os"
	"strings"
	"testing"
)

// Una base nueva (database/schema.sql) y una actualizada por el servicio deben
// terminar con el mismo correo en los usuarios.
func TestSchemaFileHasTheUserEmailBlock(t *testing.T) {
	raw, err := os.ReadFile("../../../database/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), UserEmail.SQL+";") {
		t.Errorf("database/schema.sql no tiene el bloque de %q tal como está en useremail.go", UserEmail.Name)
	}
}

// El paso conserva los usuarios que ya existían, acepta solo correos cifrados
// con su huella, no deja dos usuarios con el mismo correo y se puede repetir.
func TestCorreoDeLosUsuariosEsquema(t *testing.T) {
	pool, ctx := testPool(t)
	mustExec(t, ctx, pool, `CREATE TABLE users (id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, username text NOT NULL)`)
	mustExec(t, ctx, pool, `INSERT INTO users (username) VALUES ('1000000001')`)
	if done := query[bool](t, ctx, pool, UserEmail.Done); done {
		t.Fatal("sin aplicar, el paso debía estar pendiente")
	}
	if pending := Apply(ctx, pool, []Step{UserEmail}, 0); len(pending) != 0 {
		t.Fatalf("no debía quedar nada pendiente: %s", names(pending))
	}
	if n := query[int](t, ctx, pool, `SELECT count(*) FROM users WHERE email IS NULL`); n != 1 {
		t.Fatalf("el usuario que ya existía debía quedar sin correo: %d", n)
	}
	cifrado := "enc:v1:" + strings.Repeat("A", 40)
	huella := strings.Repeat("a", 32)
	insert := `INSERT INTO users (username, email, email_hash) VALUES `
	mustExec(t, ctx, pool, insert+`('1000000002', '`+cifrado+`', '`+huella+`')`)
	for _, bad := range []string{
		insert + `('1000000003', 'ana@correo.com', '` + strings.Repeat("b", 32) + `')`,
		insert + `('1000000003', '` + cifrado + `', NULL)`,
		insert + `('1000000003', NULL, '` + strings.Repeat("b", 32) + `')`,
		insert + `('1000000003', '` + cifrado + `', 'no-es-huella')`,
		// El mismo correo en otro usuario.
		insert + `('1000000003', '` + cifrado + `', '` + huella + `')`,
	} {
		if _, err := pool.Exec(ctx, bad); err == nil {
			t.Errorf("la base debía rechazar: %s", bad)
		}
	}
	mustExec(t, ctx, pool, UserEmail.SQL)
	if n := query[int](t, ctx, pool, `SELECT count(*) FROM users`); n != 2 {
		t.Errorf("volver a aplicar no debía tocar los usuarios: %d", n)
	}
	if !query[bool](t, ctx, pool, UserEmail.Done) {
		t.Error("aplicado, el paso debía quedar hecho")
	}
}
