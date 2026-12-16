package dbschema

import (
	"os"
	"strings"
	"testing"
)

// Una base nueva (database/schema.sql) y una actualizada por el servicio deben
// terminar con la misma tabla de la mesa de ayuda.
func TestSchemaFileHasTheHelpDeskBlock(t *testing.T) {
	raw, err := os.ReadFile("../../../database/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range []Step{HelpDesk, HelpDeskMail} {
		if !strings.Contains(string(raw), st.SQL+";") {
			t.Errorf("database/schema.sql no tiene el bloque de %q tal como está en helpdesk.go", st.Name)
		}
	}
}

// El paso crea la tabla en una base que no la tenía, se puede repetir sin
// perder casos y la base hace cumplir sus reglas aunque alguien escriba en
// ella sin pasar por el servicio.
func TestMesaDeAyudaEsquema(t *testing.T) {
	pool, ctx := testPool(t)
	mustExec(t, ctx, pool, `CREATE TABLE users (id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, username text NOT NULL)`)
	mustExec(t, ctx, pool, `INSERT INTO users (username) VALUES ('1000000001')`)
	if pending := Apply(ctx, pool, []Step{HelpDesk}, 0); len(pending) != 0 {
		t.Fatalf("no debía quedar nada pendiente: %s", names(pending))
	}
	const insert = `INSERT INTO mesa_ayuda_casos (motivo, cedula, nombre, telefono_contacto, detalle, estado) VALUES `
	mustExec(t, ctx, pool, insert+`('OLVIDE_CONTRASENA', '80123456', 'Ana Pérez', '3001234567', NULL, 'ABIERTO')`)
	if got := query[string](t, ctx, pool, `SELECT estado || ':' || reintentos FROM mesa_ayuda_casos`); got != "ABIERTO:0" {
		t.Errorf("un caso nace abierto y sin reintentos: %s", got)
	}
	for _, bad := range []string{
		// Un segundo caso abierto, o en proceso, de la misma persona y motivo.
		insert + `('OLVIDE_CONTRASENA', '80123456', 'Ana Pérez', '3001234567', NULL, 'ABIERTO')`,
		insert + `('OLVIDE_CONTRASENA', '80123456', 'Ana Pérez', '3001234567', NULL, 'EN_PROCESO')`,
		insert + `('olvide', '80123457', 'Ana Pérez', '3001234567', NULL, 'ABIERTO')`,
		insert + `('OTRO', 'admin', 'Ana Pérez', '3001234567', NULL, 'ABIERTO')`,
		insert + `('OTRO', '80123457', ' A ', '3001234567', NULL, 'ABIERTO')`,
		insert + `('OTRO', '80123457', 'Ana Pérez', '300123456', NULL, 'ABIERTO')`,
		insert + `('OTRO', '80123457', 'Ana Pérez', '3001234567', '', 'ABIERTO')`,
		insert + `('OTRO', '80123457', 'Ana Pérez', '3001234567', repeat('x', 501), 'ABIERTO')`,
		insert + `('OTRO', '80123457', 'Ana Pérez', '3001234567', NULL, 'BORRADO')`,
	} {
		if _, err := pool.Exec(ctx, bad); err == nil {
			t.Errorf("la base debía rechazar: %s", bad)
		}
	}
	// Cerrado el caso, la misma persona puede abrir otro por el mismo motivo.
	mustExec(t, ctx, pool, `UPDATE mesa_ayuda_casos SET estado = 'RESUELTO', atendido_por_user_id = 1, atendido_at = now()`)
	mustExec(t, ctx, pool, insert+`('OLVIDE_CONTRASENA', '80123456', 'Ana Pérez', '3001234567', 'Otra vez', 'ABIERTO')`)

	// Volver a aplicar el bloque no borra ni cambia nada.
	mustExec(t, ctx, pool, HelpDesk.SQL)
	if pending := Apply(ctx, pool, []Step{HelpDesk}, 0); len(pending) != 0 {
		t.Fatalf("aplicado dos veces no debía quedar pendiente: %s", names(pending))
	}
	if n := query[int](t, ctx, pool, `SELECT count(*) FROM mesa_ayuda_casos`); n != 2 {
		t.Errorf("volver a aplicar no debía tocar los casos: quedaron %d", n)
	}
	// Borrar a quien atendió un caso no borra el caso.
	mustExec(t, ctx, pool, `DELETE FROM users`)
	if n := query[int](t, ctx, pool, `SELECT count(*) FROM mesa_ayuda_casos WHERE atendido_por_user_id IS NULL`); n != 2 {
		t.Errorf("al borrar al usuario que atendió, el caso debía conservarse: %d", n)
	}
	if !query[bool](t, ctx, pool, `SELECT relrowsecurity FROM pg_class WHERE oid = 'mesa_ayuda_casos'::regclass`) {
		t.Error("la tabla debía quedar con seguridad por filas")
	}
}

// Los avisos por correo se agregan a una tabla que ya tenía casos con el
// celular en claro: se conservan, los nuevos llegan cifrados y la cola acepta
// un aviso de cada tipo por caso.
func TestAvisosPorCorreoEsquema(t *testing.T) {
	pool, ctx := testPool(t)
	mustExec(t, ctx, pool, `CREATE TABLE users (id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, username text NOT NULL)`)
	if pending := Apply(ctx, pool, []Step{HelpDesk}, 0); len(pending) != 0 {
		t.Fatalf("no debía quedar nada pendiente: %s", names(pending))
	}
	mustExec(t, ctx, pool, `INSERT INTO mesa_ayuda_casos (motivo, cedula, nombre, telefono_contacto)
		VALUES ('OLVIDE_CONTRASENA', '80123456', 'Ana Pérez', '3001234567')`)
	if done := query[bool](t, ctx, pool, HelpDeskMail.Done); done {
		t.Fatal("sin aplicar, el paso debía estar pendiente")
	}
	if pending := Apply(ctx, pool, []Step{HelpDeskMail}, 0); len(pending) != 0 {
		t.Fatalf("no debía quedar nada pendiente: %s", names(pending))
	}
	cifrado := "enc:v1:" + strings.Repeat("A", 40)
	huella := strings.Repeat("a", 32)
	insert := `INSERT INTO mesa_ayuda_casos (motivo, cedula, nombre, telefono_contacto, correo, correo_hash) VALUES `
	mustExec(t, ctx, pool, insert+`('OTRO', '80123457', 'Ana Pérez', '`+cifrado+`', '`+cifrado+`', '`+huella+`')`)
	for _, bad := range []string{
		insert + `('OTRO', '80123458', 'Ana Pérez', '3001234567', 'ana@correo.com', '` + huella + `')`,
		insert + `('OTRO', '80123458', 'Ana Pérez', '3001234567', '` + cifrado + `', NULL)`,
		insert + `('OTRO', '80123458', 'Ana Pérez', 'enc:v1:corto', NULL, NULL)`,
		`INSERT INTO mesa_ayuda_correos (caso_id, tipo) SELECT id, 'OTRO' FROM mesa_ayuda_casos LIMIT 1`,
		`INSERT INTO mesa_ayuda_correos (caso_id, tipo, estado) SELECT id, 'RECIBIDO', 'ENVIADO' FROM mesa_ayuda_casos LIMIT 1`,
	} {
		if _, err := pool.Exec(ctx, bad); err == nil {
			t.Errorf("la base debía rechazar: %s", bad)
		}
	}
	mustExec(t, ctx, pool, `INSERT INTO mesa_ayuda_correos (caso_id, tipo) SELECT id, 'RECIBIDO' FROM mesa_ayuda_casos`)
	if _, err := pool.Exec(ctx, `INSERT INTO mesa_ayuda_correos (caso_id, tipo) SELECT id, 'RECIBIDO' FROM mesa_ayuda_casos`); err == nil {
		t.Error("un caso no debía tener dos avisos de recibido")
	}
	// Repetir el paso no toca los casos ni la cola.
	mustExec(t, ctx, pool, HelpDeskMail.SQL)
	if n := query[int](t, ctx, pool, `SELECT count(*) FROM mesa_ayuda_casos`); n != 2 {
		t.Errorf("volver a aplicar no debía tocar los casos: %d", n)
	}
	if n := query[int](t, ctx, pool, `SELECT count(*) FROM mesa_ayuda_correos WHERE estado = 'PENDIENTE'`); n != 2 {
		t.Errorf("volver a aplicar no debía tocar la cola: %d", n)
	}
	// Borrar un caso borra sus avisos.
	mustExec(t, ctx, pool, `DELETE FROM mesa_ayuda_casos`)
	if n := query[int](t, ctx, pool, `SELECT count(*) FROM mesa_ayuda_correos`); n != 0 {
		t.Errorf("los avisos debían borrarse con el caso: %d", n)
	}
	if !query[bool](t, ctx, pool, `SELECT relrowsecurity FROM pg_class WHERE oid = 'mesa_ayuda_correos'::regclass`) {
		t.Error("la cola debía quedar con seguridad por filas")
	}
}
