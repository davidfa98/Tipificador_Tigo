package main

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
)

// Pruebas de integración del cambio de rol de un usuario que ya existe.
// Requieren TEST_DATABASE_URL, como las demás del servicio.

// userRow es lo que la prueba lee de un usuario directamente en la base.
type userRow struct {
	role                         string
	tienda, entidad, entidadCall *int64
}

func readUser(t *testing.T, a *app, ctx context.Context, id int64) userRow {
	t.Helper()
	var u userRow
	if err := a.pool.QueryRow(ctx, `
		SELECT role, tienda_id, entidad_id, entidad_call_id FROM users WHERE id = $1::bigint`, id).
		Scan(&u.role, &u.tienda, &u.entidad, &u.entidadCall); err != nil {
		t.Fatal(err)
	}
	return u
}

// El Administrador le cambia el rol a un usuario que ya existe. Con el rol
// nuevo se validan la tienda, la entidad y la operación, igual que al crearlo.
func TestAdministradorCambiaElRolDeUnUsuario(t *testing.T) {
	a, ctx, f := permissionsFixture(t)
	api := newUsersAPI(t, a, f)
	tigo, coltel := operations(t, a, ctx)
	abai, emtelco, general := callEntities(t, a, ctx)
	regional, tiendas := f.regional("Cambio de rol", 2)
	_, otrasTiendas := f.regional("Otra regional", 1)
	adminID, _ := f.add("Administrador "+f.tag, auth.RoleAdministrador, nil, true, "x")
	adminTok := f.token(adminID, auth.RoleAdministrador, nil)

	call := func(nombre, role string, operacion, entidad int64) int64 {
		id, _ := f.addCall(nombre+" "+f.tag, role, &operacion)
		f.setEntidadCall(id, &entidad)
		return id
	}

	// Entre roles de Call Center: conserva la entidad y la operación.
	asesor := call("Asesor que asciende", auth.RoleAsesorCall, coltel, emtelco)
	code, out := api.patch(adminTok, asesor, map[string]any{"role": auth.RoleSupervisorCall})
	if u := readUser(t, a, ctx, asesor); code != http.StatusOK || out["role"] != auth.RoleSupervisorCall ||
		u.role != auth.RoleSupervisorCall || !isID(u.entidad, coltel) || !isID(u.entidadCall, emtelco) || u.tienda != nil {
		t.Errorf("de Asesor Call a Supervisor Call debía conservar entidad y operación: %d %v %+v", code, out, u)
	}
	// Y puede cambiarlas en la misma edición.
	code, out = api.patch(adminTok, asesor, map[string]any{
		"role": auth.RoleAsesorCall, "entidad_id": tigo, "entidad_call_id": abai})
	if u := readUser(t, a, ctx, asesor); code != http.StatusOK || u.role != auth.RoleAsesorCall ||
		!isID(u.entidad, tigo) || !isID(u.entidadCall, abai) {
		t.Errorf("el rol, la entidad y la operación debían cambiar juntos: %d %v %+v", code, out, u)
	}

	// De Call Center a tienda: exige la tienda y le quita entidad y operación.
	code, out = api.patch(adminTok, asesor, map[string]any{"role": auth.RoleAsesorTienda})
	if u := readUser(t, a, ctx, asesor); code != http.StatusUnprocessableEntity || fieldError(out, "tienda_id") == "" ||
		u.role != auth.RoleAsesorCall {
		t.Errorf("pasar a un rol de tienda sin tienda debía rechazarse sin cambiar nada: %d %v %+v", code, out, u)
	}
	code, out = api.patch(adminTok, asesor, map[string]any{
		"role": auth.RoleAsesorTienda, "tienda_id": otrasTiendas[0], "regional_id": regional})
	if code != http.StatusUnprocessableEntity || fieldError(out, "tienda_id") == "" {
		t.Errorf("una tienda de otra regional debía rechazarse: %d %v", code, out)
	}
	code, out = api.patch(adminTok, asesor, map[string]any{
		"role": auth.RoleAsesorTienda, "tienda_id": tiendas[0], "regional_id": regional})
	if u := readUser(t, a, ctx, asesor); code != http.StatusOK || u.role != auth.RoleAsesorTienda ||
		!isID(u.tienda, tiendas[0]) || u.entidad != nil || u.entidadCall != nil {
		t.Errorf("de Call Center a tienda debía quedar con tienda y sin entidad ni operación: %d %v %+v", code, out, u)
	}
	// Entre roles de tienda: conserva la tienda.
	code, out = api.patch(adminTok, asesor, map[string]any{"role": auth.RoleSupervisorTienda})
	if u := readUser(t, a, ctx, asesor); code != http.StatusOK || u.role != auth.RoleSupervisorTienda || !isID(u.tienda, tiendas[0]) {
		t.Errorf("de Asesor Tienda a Supervisor Tienda debía conservar la tienda: %d %v %+v", code, out, u)
	}

	// De tienda a Call Center: exige entidad y operación y le quita la tienda.
	code, out = api.patch(adminTok, asesor, map[string]any{"role": auth.RoleAsesorCall})
	if u := readUser(t, a, ctx, asesor); code != http.StatusUnprocessableEntity || fieldError(out, "entidad_call_id") == "" ||
		fieldError(out, "entidad_id") == "" || u.role != auth.RoleSupervisorTienda || !isID(u.tienda, tiendas[0]) {
		t.Errorf("pasar a Call Center sin entidad ni operación debía rechazarse sin cambiar nada: %d %v %+v", code, out, u)
	}
	code, out = api.patch(adminTok, asesor, map[string]any{
		"role": auth.RoleAsesorCall, "entidad_id": coltel, "entidad_call_id": abai})
	if u := readUser(t, a, ctx, asesor); code != http.StatusOK || u.role != auth.RoleAsesorCall ||
		u.tienda != nil || !isID(u.entidad, coltel) || !isID(u.entidadCall, abai) {
		t.Errorf("de tienda a Call Center debía quedar con entidad y operación y sin tienda: %d %v %+v", code, out, u)
	}

	// A un rol sin alcance (Líder, Back de Accesos, Administrador): sin tienda,
	// entidad ni operación. Y no acepta que se las envíen.
	code, out = api.patch(adminTok, asesor, map[string]any{"role": auth.RoleLider, "entidad_call_id": abai})
	if code != http.StatusUnprocessableEntity || fieldError(out, "entidad_call_id") == "" {
		t.Errorf("un Líder no lleva entidad de Call Center: %d %v", code, out)
	}
	for _, role := range []string{auth.RoleLider, auth.RoleBack, auth.RoleAdministrador} {
		code, out = api.patch(adminTok, asesor, map[string]any{"role": role})
		if u := readUser(t, a, ctx, asesor); code != http.StatusOK || u.role != role ||
			u.tienda != nil || u.entidad != nil || u.entidadCall != nil {
			t.Errorf("pasar a %s debía dejarlo sin tienda, entidad ni operación: %d %v %+v", role, code, out, u)
		}
	}

	// Un Supervisor Call de la entidad general no baja a Asesor Call sin
	// pasarlo a un aliado.
	supervisorGeneral := call("Supervisor General", auth.RoleSupervisorCall, tigo, general)
	code, out = api.patch(adminTok, supervisorGeneral, map[string]any{"role": auth.RoleAsesorCall})
	if u := readUser(t, a, ctx, supervisorGeneral); code != http.StatusUnprocessableEntity ||
		fieldError(out, "entidad_call_id") == "" || u.role != auth.RoleSupervisorCall {
		t.Errorf("un Asesor Call no puede quedar en la entidad general: %d %v %+v", code, out, u)
	}
	code, out = api.patch(adminTok, supervisorGeneral, map[string]any{"role": auth.RoleAsesorCall, "entidad_call_id": emtelco})
	if u := readUser(t, a, ctx, supervisorGeneral); code != http.StatusOK || u.role != auth.RoleAsesorCall || !isID(u.entidadCall, emtelco) {
		t.Errorf("debía bajar a Asesor Call al pasarlo a un aliado: %d %v %+v", code, out, u)
	}

	// Un rol que no existe se rechaza.
	code, out = api.patch(adminTok, supervisorGeneral, map[string]any{"role": "DUENO"})
	if code != http.StatusUnprocessableEntity || fieldError(out, "role") == "" {
		t.Errorf("un rol que no existe debía rechazarse: %d %v", code, out)
	}
}

// Solo el Administrador cambia el rol: el Líder y el Back de Accesos editan a
// supervisores y asesores, pero no les cambian el rol, y nadie se lo cambia a
// sí mismo.
func TestSoloElAdministradorCambiaElRol(t *testing.T) {
	a, ctx, f := permissionsFixture(t)
	api := newUsersAPI(t, a, f)
	_, tiendas := f.regional("Solo administrador", 1)
	toks, ids := f.tokens(&tiendas[0])
	tigo, _ := operations(t, a, ctx)
	asesor, _ := f.addCall("Asesor "+f.tag, auth.RoleAsesorCall, &tigo)

	for _, role := range []string{auth.RoleLider, auth.RoleBack} {
		for _, pedido := range []string{auth.RoleSupervisorCall, auth.RoleAdministrador, auth.RoleLider} {
			code, out := api.patch(toks[role], asesor, map[string]any{"role": pedido})
			if u := readUser(t, a, ctx, asesor); code != http.StatusForbidden || errorCode(out) != "forbidden_role" ||
				u.role != auth.RoleAsesorCall {
				t.Errorf("%s no debía poder pasar a un asesor a %s: %d %v %+v", role, pedido, code, out, u)
			}
		}
		// Enviar el rol que ya tiene no es un cambio: el resto de la edición sigue.
		code, out := api.patch(toks[role], asesor, map[string]any{"role": auth.RoleAsesorCall, "full_name": "Asesor Editado " + f.tag})
		if name, _ := out["full_name"].(string); code != http.StatusOK || !strings.EqualFold(name, "Asesor Editado "+f.tag) {
			t.Errorf("%s debía poder editar al asesor enviando su mismo rol: %d %v", role, code, out)
		}
	}
	// Quien no administra usuarios recibe el 403 de siempre.
	for _, role := range []string{auth.RoleSupervisorCall, auth.RoleSupervisorTienda, auth.RoleAsesorCall, auth.RoleAsesorTienda} {
		code, out := api.patch(toks[role], asesor, map[string]any{"role": auth.RoleSupervisorCall})
		if code != http.StatusForbidden {
			t.Errorf("%s no debía poder cambiar un rol: %d %v", role, code, out)
		}
	}
	// Nadie se administra a sí mismo: el Administrador no se baja el rol.
	code, out := api.patch(toks[auth.RoleAdministrador], ids[auth.RoleAdministrador], map[string]any{"role": auth.RoleLider})
	if u := readUser(t, a, ctx, ids[auth.RoleAdministrador]); code != http.StatusForbidden || u.role != auth.RoleAdministrador {
		t.Errorf("el Administrador no debía poder cambiarse el rol: %d %v %+v", code, out, u)
	}
	if u := readUser(t, a, ctx, asesor); u.role != auth.RoleAsesorCall {
		t.Errorf("el asesor debía seguir con su rol: %+v", u)
	}
}

// Al cambiar el rol se cierran las sesiones del usuario (el token lleva el
// rol), sus gestiones abiertas vuelven a la cola y, si pasa a Administrador,
// sale de la lista de exclusión de la verificación en dos pasos.
func TestCambioDeRolCierraSesionesYLiberaGestiones(t *testing.T) {
	a, ctx, f := permissionsFixture(t)
	api := newUsersAPI(t, a, f)
	tigo, _ := operations(t, a, ctx)
	adminID, _ := f.add("Administrador "+f.tag, auth.RoleAdministrador, nil, true, "x")
	adminTok := f.token(adminID, auth.RoleAdministrador, nil)
	asesor, _ := f.addCall("Asesor con gestiones "+f.tag, auth.RoleAsesorCall, &tigo)
	otro, _ := f.addCall("Asesor que retomaba "+f.tag, auth.RoleAsesorCall, &tigo)
	quieto, _ := f.addCall("Asesor que no cambia "+f.tag, auth.RoleAsesorCall, &tigo)

	var leads []int64
	t.Cleanup(func() {
		_, _ = a.pool.Exec(ctx, `DELETE FROM solicitudes_cancelacion WHERE id = ANY($1::bigint[])`, leads)
		_, _ = a.pool.Exec(ctx, `DELETE FROM mfa_exclusions WHERE user_id = ANY($1::bigint[])`, f.ids)
		_, _ = a.pool.Exec(ctx,
			`DELETE FROM mfa_audit WHERE actor_user_id = ANY($1::bigint[]) OR target_user_id = ANY($1::bigint[])`, f.ids)
	})
	// lead crea una solicitud en ese estado a nombre del agente. previo es el
	// estado del que venía una que está en gestión ('' si se tomó de la cola).
	lead := func(agent int64, estado, previo string) int64 {
		t.Helper()
		var prev *string
		if previo != "" {
			prev = &previo
		}
		var id int64
		if err := a.pool.QueryRow(ctx, `
			INSERT INTO solicitudes_cancelacion (
				regional_id, tienda_id, operacion_id, producto_id, nombre_cliente, tipo_documento_id,
				numero_documento, numero_contacto_1, numero_qr, created_by_user_id,
				estado_gestion, prev_estado, assigned_agent_id, assigned_at)
			SELECT t.parent_id, t.id, $1::bigint,
			       (SELECT id FROM catalog_items WHERE catalog_type = 'PRODUCTO' ORDER BY id LIMIT 1),
			       'CLIENTE CAMBIO DE ROL',
			       (SELECT id FROM catalog_items WHERE catalog_type = 'TIPO_DOCUMENTO' ORDER BY id LIMIT 1),
			       $2, '3000000000', '3000000000', $3::bigint, $4, $5, $3::bigint, now()
			  FROM catalog_items t WHERE t.catalog_type = 'TIENDA' AND t.parent_id IS NOT NULL ORDER BY t.id LIMIT 1
			RETURNING id`,
			tigo, fmt.Sprintf("CR%d%02d", time.Now().UnixNano()%1_000_000_000, len(leads)), agent, estado, prev).Scan(&id); err != nil {
			t.Fatal(err)
		}
		leads = append(leads, id)
		return id
	}
	enGestion := lead(asesor, "EN_GESTION", "")
	porRetomar := lead(asesor, "RETOMAR", "")
	retomada := lead(otro, "EN_GESTION", "RETOMAR")
	ajena := lead(quieto, "RETOMAR", "")

	type leadRow struct {
		estado       string
		prev         *string
		agent        *int64
		entidadCall  *int64
		liberaciones int
	}
	readLead := func(id int64) leadRow {
		t.Helper()
		var l leadRow
		if err := a.pool.QueryRow(ctx, `
			SELECT s.estado_gestion, s.prev_estado, s.assigned_agent_id, s.entidad_call_id,
			       (SELECT count(*) FROM gestion_historial h
			         WHERE h.solicitud_id = s.id AND h.accion = 'LIBERACION_AUTOMATICA' AND h.observacion = $2)
			  FROM solicitudes_cancelacion s WHERE s.id = $1::bigint`, id, roleChangeRelease).
			Scan(&l.estado, &l.prev, &l.agent, &l.entidadCall, &l.liberaciones); err != nil {
			t.Fatal(err)
		}
		return l
	}
	session := func(user int64) string {
		t.Helper()
		var sid string
		if err := a.pool.QueryRow(ctx, `
			INSERT INTO user_sessions (user_id, refresh_token_hash, expires_at)
			VALUES ($1::bigint, gen_random_uuid()::text, now() + interval '1 hour') RETURNING id::text`, user).Scan(&sid); err != nil {
			t.Fatal(err)
		}
		return sid
	}
	sessions := auth.NewDBSessions(a.pool, 0)
	alive := func(user int64, sid, role string) bool {
		t.Helper()
		ok, err := sessions.Alive(ctx, &auth.Claims{UserID: user, SessionID: sid, Role: role})
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	sidAsesor, sidQuieto := session(asesor), session(quieto)

	// Editar sin cambiar el rol no cierra la sesión ni toca las gestiones.
	if code, out := api.patch(adminTok, quieto, map[string]any{"full_name": "Asesor Que Sigue " + f.tag}); code != http.StatusOK {
		t.Fatalf("editar el nombre: %d %v", code, out)
	}
	if l := readLead(ajena); !alive(quieto, sidQuieto, auth.RoleAsesorCall) || l.estado != "RETOMAR" || !isID(l.agent, quieto) || l.liberaciones != 0 {
		t.Errorf("editar sin cambiar el rol no debía cerrar la sesión ni liberar gestiones: %+v", l)
	}

	// Un cambio de rol rechazado tampoco.
	if code, out := api.patch(adminTok, asesor, map[string]any{"role": auth.RoleAsesorTienda}); code != http.StatusUnprocessableEntity {
		t.Fatalf("pasar a tienda sin tienda debía rechazarse: %d %v", code, out)
	}
	if l := readLead(enGestion); !alive(asesor, sidAsesor, auth.RoleAsesorCall) || l.estado != "EN_GESTION" || !isID(l.agent, asesor) {
		t.Errorf("un cambio de rol rechazado no debía cerrar la sesión ni liberar gestiones: %+v", l)
	}

	if code, out := api.patch(adminTok, asesor, map[string]any{"role": auth.RoleSupervisorCall}); code != http.StatusOK {
		t.Fatalf("cambiar el rol: %d %v", code, out)
	}
	if code, out := api.patch(adminTok, otro, map[string]any{"role": auth.RoleLider}); code != http.StatusOK {
		t.Fatalf("cambiar el rol: %d %v", code, out)
	}
	// La sesión anterior deja de servir, con el rol viejo y con el nuevo.
	if alive(asesor, sidAsesor, auth.RoleAsesorCall) || alive(asesor, sidAsesor, auth.RoleSupervisorCall) {
		t.Error("la sesión abierta debía cerrarse al cambiar el rol")
	}
	// La que tomó de la cola vuelve a la cola; las que eran por retomar siguen
	// por retomar, sin asesor. Ninguna queda a nombre de una entidad.
	for _, c := range []struct {
		nombre string
		id     int64
		estado string
	}{
		{"la tomada de la cola", enGestion, "PENDIENTE"},
		{"la que estaba por retomar", porRetomar, "RETOMAR"},
		{"la retomada en curso", retomada, "RETOMAR"},
	} {
		if l := readLead(c.id); l.estado != c.estado || l.prev != nil || l.agent != nil || l.entidadCall != nil || l.liberaciones != 1 {
			t.Errorf("%s debía quedar en %s, sin asesor y con un registro en el historial: %+v", c.nombre, c.estado, l)
		}
	}
	// Las de otro asesor no se tocan.
	if l := readLead(ajena); l.estado != "RETOMAR" || !isID(l.agent, quieto) || l.liberaciones != 0 {
		t.Errorf("las gestiones de otro asesor no debían cambiar: %+v", l)
	}

	// Quien pasa a Administrador sale de la lista de exclusión de la
	// verificación en dos pasos, y queda en su historial.
	if _, err := a.pool.Exec(ctx, `
		INSERT INTO mfa_exclusions (user_id, added_by_user_id) VALUES ($1::bigint, $2::bigint)`, quieto, adminID); err != nil {
		t.Fatal(err)
	}
	if code, out := api.patch(adminTok, quieto, map[string]any{"role": auth.RoleAdministrador}); code != http.StatusOK {
		t.Fatalf("pasar a Administrador: %d %v", code, out)
	}
	var excluido bool
	var quitadas int
	if err := a.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM mfa_exclusions WHERE user_id = $1::bigint),
		       (SELECT count(*) FROM mfa_audit WHERE target_user_id = $1::bigint AND accion = $2)`,
		quieto, mfaExclusionQuitada).Scan(&excluido, &quitadas); err != nil {
		t.Fatal(err)
	}
	if excluido || quitadas != 1 {
		t.Errorf("el Administrador nuevo no debía seguir en la lista de exclusión: excluido=%v registros=%d", excluido, quitadas)
	}
}
