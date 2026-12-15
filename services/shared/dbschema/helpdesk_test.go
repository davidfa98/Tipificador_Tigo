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
	if !strings.Contains(string(raw), HelpDesk.SQL+";") {
		t.Errorf("database/schema.sql no tiene el bloque de %q tal como está en helpdesk.go", HelpDesk.Name)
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
