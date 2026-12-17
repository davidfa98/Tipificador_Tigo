package dbschema

import (
	"os"
	"strings"
	"testing"
)

// Una base nueva (database/schema.sql) y una actualizada por el servicio deben
// terminar iguales: el archivo lleva los tres bloques letra por letra.
func TestSchemaFileHasTheEntityBlocks(t *testing.T) {
	raw, err := os.ReadFile("../../../database/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range []Step{EscalationReason, CallEntities, PasswordReset} {
		if !strings.Contains(string(raw), st.SQL+";") {
			t.Errorf("database/schema.sql no tiene el bloque de %q tal como está en entidades.go", st.Name)
		}
	}
}

// previousVersion crea las tablas como las dejó la versión anterior, con datos
// de una operación en marcha: usuarios de Call Center sin entidad de Call
// Center y solicitudes en cada estado.
var previousVersion = []string{
	`CREATE TABLE catalog_items (
		id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
		catalog_type text NOT NULL, code text NOT NULL, label text NOT NULL,
		is_active boolean NOT NULL DEFAULT TRUE, sort_order integer NOT NULL DEFAULT 0,
		CONSTRAINT catalog_items_type_chk CHECK (catalog_type IN (
			'REGIONAL', 'TIENDA', 'OPERACION', 'PRODUCTO', 'TIPO_DOCUMENTO',
			'RESULTADO_GESTION', 'MOTIVO_CANCELACION')),
		CONSTRAINT catalog_items_type_code_key UNIQUE (catalog_type, code))`,
	`CREATE TABLE users (
		id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
		username text NOT NULL, role text NOT NULL)`,
	`CREATE TABLE role_permissions (
		role text NOT NULL, module text NOT NULL, allowed boolean NOT NULL,
		updated_by_user_id bigint, updated_at timestamptz NOT NULL DEFAULT now(),
		CONSTRAINT role_permissions_pkey PRIMARY KEY (role, module))`,
	`CREATE TABLE solicitudes_cancelacion (
		id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
		estado_gestion text NOT NULL DEFAULT 'PENDIENTE',
		assigned_agent_id bigint REFERENCES users (id),
		created_at timestamptz NOT NULL DEFAULT now())`,
	`INSERT INTO catalog_items (catalog_type, code, label) VALUES ('OPERACION', 'TIGO', 'Tigo')`,
	// 1 Administrador, 2 Supervisor Call, 3 y 4 Asesores Call, 5 Asesor Tienda.
	`INSERT INTO users (username, role) VALUES ('1000000001', 'ADMINISTRADOR'), ('1000000002', 'SUPERVISOR_CALL'),
		('1000000003', 'ASESOR_CALL'), ('1000000004', 'ASESOR_CALL'), ('1000000005', 'ASESOR_TIENDA')`,
	`INSERT INTO role_permissions (role, module, allowed) VALUES ('SUPERVISOR_CALL', 'USUARIOS', FALSE)`,
	// 1 en cola, 2 en gestión del asesor 3, 3 cerrada por el asesor 4, 4 en gestión del Administrador.
	`INSERT INTO solicitudes_cancelacion (estado_gestion, assigned_agent_id) VALUES
		('PENDIENTE', NULL), ('EN_GESTION', 3), ('GESTIONADO', 4), ('EN_GESTION', 1)`,
}

// Los dos pasos llevan una base de la versión anterior a la actual sin cortar
// la operación, se pueden repetir y dejan a la base haciendo cumplir las
// reglas aunque alguien escriba en ella sin pasar por el servicio.
func TestMotivoDeEscalamientoYEntidadesEsquema(t *testing.T) {
	pool, ctx := testPool(t)
	for _, sql := range previousVersion {
		mustExec(t, ctx, pool, sql)
	}
	if pending := Apply(ctx, pool, Entities(), 0); len(pending) != 0 {
		t.Fatalf("no debía quedar nada pendiente: %s", names(pending))
	}

	// Catálogos: los siete motivos, en el orden pedido, y las tres entidades,
	// con Tigo como la general.
	if got := query[string](t, ctx, pool, `
		SELECT string_agg(label, ' | ' ORDER BY sort_order) FROM catalog_items WHERE catalog_type = 'MOTIVO_ESCALAMIENTO'`); got !=
		"La llamada se corta antes de elegir una opción | El sistema no reconoce la opción marcada | "+
			"La llamada se corta al pasar con el asesor | La llamada se corta después de hablar con el asesor | "+
			"El asesor no escucha al cliente | La llamada se corta durante la conversación con el asesor | Otro motivo" {
		t.Errorf("motivos de escalamiento sembrados: %s", got)
	}
	if got := query[string](t, ctx, pool, `
		SELECT string_agg(label || ':' || alcance_general, ' | ' ORDER BY sort_order)
		  FROM catalog_items WHERE catalog_type = 'ENTIDAD'`); got != "ABAI:false | Emtelco:false | Tigo:true" {
		t.Errorf("entidades sembradas: %s", got)
	}
	if got := query[string](t, ctx, pool, `SELECT code FROM catalog_items WHERE label = 'Otro motivo'`); got != "OTRO_MOTIVO" {
		t.Errorf("el código de «Otro motivo» es el que exige decir cuál: %s", got)
	}

	// Lo que ya existía: los usuarios de Call Center pasan a ABAI y los demás
	// quedan sin entidad; cada gestión toma la entidad de su asesor y la cola
	// queda sin entidad.
	if got := query[string](t, ctx, pool, `
		SELECT string_agg(u.id || ':' || COALESCE(e.code, '-'), ' ' ORDER BY u.id)
		  FROM users u LEFT JOIN catalog_items e ON e.id = u.entidad_call_id`); got != "1:- 2:ABAI 3:ABAI 4:ABAI 5:-" {
		t.Errorf("entidad de los usuarios que ya existían: %s", got)
	}
	const porSolicitud = `
		SELECT string_agg(s.id || ':' || COALESCE(e.code, '-'), ' ' ORDER BY s.id)
		  FROM solicitudes_cancelacion s LEFT JOIN catalog_items e ON e.id = s.entidad_call_id`
	if got := query[string](t, ctx, pool, porSolicitud); got != "1:- 2:ABAI 3:ABAI 4:-" {
		t.Errorf("entidad de las gestiones que ya existían: %s", got)
	}
	if !query[bool](t, ctx, pool, `SELECT allowed FROM role_permissions WHERE role = 'SUPERVISOR_CALL' AND module = 'USUARIOS'`) {
		t.Error("el Supervisor Call debía recibir el módulo Usuarios")
	}

	// El disparador mantiene la entidad de la solicitud: la del asesor que la
	// toma, ninguna al volver a la cola.
	mustExec(t, ctx, pool, `UPDATE users SET entidad_call_id = (SELECT id FROM catalog_items WHERE code = 'EMTELCO') WHERE id = 4`)
	mustExec(t, ctx, pool, `UPDATE solicitudes_cancelacion SET estado_gestion = 'EN_GESTION', assigned_agent_id = 4 WHERE id = 1`)
	mustExec(t, ctx, pool, `UPDATE solicitudes_cancelacion SET estado_gestion = 'PENDIENTE', assigned_agent_id = NULL WHERE id = 2`)
	mustExec(t, ctx, pool, `INSERT INTO solicitudes_cancelacion (estado_gestion, assigned_agent_id) VALUES ('RETOMAR', 3)`)
	// La 3 la cerró el asesor 4 cuando era de ABAI: sigue siendo de ABAI.
	if got := query[string](t, ctx, pool, porSolicitud); got != "1:EMTELCO 2:- 3:ABAI 4:- 5:ABAI" {
		t.Errorf("entidad de las gestiones después de tomar y devolver: %s", got)
	}

	// Repetir los pasos no cambia nada: ni devuelve a ABAI a quien ya movieron
	// ni le vuelve a dar Usuarios al supervisor si el Administrador se lo quitó.
	mustExec(t, ctx, pool, `UPDATE role_permissions SET allowed = FALSE WHERE role = 'SUPERVISOR_CALL' AND module = 'USUARIOS'`)
	mustExec(t, ctx, pool, `UPDATE users SET entidad_call_id = NULL WHERE id = 2`)
	mustExec(t, ctx, pool, EscalationReason.SQL)
	mustExec(t, ctx, pool, CallEntities.SQL)
	if pending := Apply(ctx, pool, Entities(), 0); len(pending) != 0 {
		t.Fatalf("repetir no debía dejar nada pendiente: %s", names(pending))
	}
	if query[bool](t, ctx, pool, `SELECT allowed FROM role_permissions WHERE role = 'SUPERVISOR_CALL' AND module = 'USUARIOS'`) ||
		query[int](t, ctx, pool, `SELECT count(*) FROM users WHERE entidad_call_id IS NULL AND role = 'SUPERVISOR_CALL'`) != 1 ||
		query[int](t, ctx, pool, `SELECT count(*) FROM catalog_items WHERE catalog_type IN ('ENTIDAD', 'MOTIVO_ESCALAMIENTO')`) != 10 {
		t.Error("repetir los pasos no debía cambiar los datos")
	}

	// Reglas que hace cumplir la base.
	const otro = `UPDATE solicitudes_cancelacion SET motivo_escalamiento_id = (SELECT id FROM catalog_items WHERE code = 'OTRO_MOTIVO'), motivo_escalamiento_otro = `
	mustExec(t, ctx, pool, otro+`'El cliente no oye al asesor' WHERE id = 1`)
	for _, bad := range []string{
		otro + `'' WHERE id = 1`,
		otro + `' con espacios ' WHERE id = 1`,
		otro + `repeat('x', 201) WHERE id = 1`,
		// El texto solo acompaña a un motivo.
		`UPDATE solicitudes_cancelacion SET motivo_escalamiento_id = NULL, motivo_escalamiento_otro = 'Suelto' WHERE id = 1`,
		`UPDATE solicitudes_cancelacion SET motivo_escalamiento_id = 999999 WHERE id = 1`,
		`UPDATE solicitudes_cancelacion SET entidad_call_id = 999999 WHERE id = 3`,
		`UPDATE users SET entidad_call_id = 999999 WHERE id = 3`,
		// Solo una entidad puede tener alcance general.
		`UPDATE catalog_items SET alcance_general = TRUE WHERE catalog_type = 'OPERACION'`,
		`INSERT INTO catalog_items (catalog_type, code, label) VALUES ('ALIADO', 'X', 'X')`,
	} {
		if _, err := pool.Exec(ctx, bad); err == nil {
			t.Errorf("la base debía rechazar: %s", bad)
		}
	}
	mustExec(t, ctx, pool, otro+`repeat('x', 200) WHERE id = 1`)

	// Los índices de las consultas nuevas.
	for _, idx := range []string{"solicitudes_motivo_escalamiento_idx", "solicitudes_entidad_call_idx", "users_entidad_call_idx"} {
		if !query[bool](t, ctx, pool, `SELECT to_regclass('`+idx+`') IS NOT NULL`) {
			t.Errorf("falta el índice %s", idx)
		}
	}
}

// La tabla de enlaces de contraseña: solo huellas, un enlace vigente por
// usuario y una auditoría con acciones conocidas.
func TestAutogestionDeContrasenaEsquema(t *testing.T) {
	pool, ctx := testPool(t)
	mustExec(t, ctx, pool, `CREATE TABLE users (id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, username text NOT NULL)`)
	mustExec(t, ctx, pool, `INSERT INTO users (username) VALUES ('1000000001'), ('1000000002')`)
	if pending := Apply(ctx, pool, []Step{PasswordReset}, 0); len(pending) != 0 {
		t.Fatalf("no debía quedar nada pendiente: %s", names(pending))
	}
	const insert = `INSERT INTO password_resets (user_id, token_hash, expires_at) VALUES `
	hash := func(c string) string { return "'" + strings.Repeat(c, 64) + "'" }
	mustExec(t, ctx, pool, insert+`(1, `+hash("a")+`, now() + interval '15 minutes')`)
	for _, bad := range []string{
		// Un segundo enlace vigente del mismo usuario.
		insert + `(1, ` + hash("b") + `, now() + interval '15 minutes')`,
		// La misma huella dos veces, un token en claro y un enlace que nace vencido.
		insert + `(2, ` + hash("a") + `, now() + interval '15 minutes')`,
		insert + `(2, 'token-en-claro', now() + interval '15 minutes')`,
		insert + `(2, ` + hash("c") + `, now() - interval '1 minute')`,
		insert + `(999, ` + hash("d") + `, now() + interval '15 minutes')`,
		`INSERT INTO password_reset_audit (accion) VALUES ('BORRADO')`,
		`INSERT INTO password_reset_audit (accion, cedula_hash) VALUES ('SOLICITUD', '1000000001')`,
		`INSERT INTO password_reset_audit (accion, detalle) VALUES ('SOLICITUD', repeat('x', 301))`,
	} {
		if _, err := pool.Exec(ctx, bad); err == nil {
			t.Errorf("la base debía rechazar: %s", bad)
		}
	}
	// Anulado o usado el anterior, el usuario puede tener otro enlace.
	mustExec(t, ctx, pool, `UPDATE password_resets SET revoked_at = now() WHERE user_id = 1`)
	mustExec(t, ctx, pool, insert+`(1, `+hash("b")+`, now() + interval '15 minutes')`)
	mustExec(t, ctx, pool, `UPDATE password_resets SET used_at = now() WHERE user_id = 1 AND revoked_at IS NULL`)
	mustExec(t, ctx, pool, insert+`(1, `+hash("e")+`, now() + interval '15 minutes')`)
	mustExec(t, ctx, pool, `INSERT INTO password_reset_audit (user_id, cedula_hash, accion, ip)
		VALUES (1, repeat('0', 32), 'SOLICITUD', '10.0.0.1'), (NULL, repeat('1', 32), 'SIN_USUARIO', NULL)`)

	// Repetir el bloque no borra nada, y al borrar al usuario se van sus
	// enlaces pero la auditoría se conserva.
	mustExec(t, ctx, pool, PasswordReset.SQL)
	mustExec(t, ctx, pool, `DELETE FROM users WHERE id = 1`)
	if got := query[string](t, ctx, pool, `
		SELECT (SELECT count(*) FROM password_resets) || ':' || (SELECT count(*) FROM password_reset_audit)
		       || ':' || (SELECT count(*) FROM password_reset_audit WHERE user_id IS NOT NULL)`); got != "0:2:0" {
		t.Errorf("enlaces:auditoría:auditoría con usuario = %s, se esperaba 0:2:0", got)
	}
}
