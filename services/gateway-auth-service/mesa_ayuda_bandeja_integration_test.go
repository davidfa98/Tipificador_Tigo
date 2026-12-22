package main

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
)

// Pruebas de integración de la bandeja de la mesa de ayuda. Requieren
// TEST_DATABASE_URL. Crean sus usuarios y casos y los borran al terminar.

type trayFixture struct {
	*accountFixture
	cedulas []string
}

func newTrayFixture(t *testing.T) *trayFixture {
	t.Helper()
	tf := &trayFixture{accountFixture: newAccountFixture(t)}
	// Se registra después que el de los usuarios, así que corre antes.
	t.Cleanup(func() {
		if _, err := tf.a.pool.Exec(tf.ctx, `DELETE FROM mesa_ayuda_casos WHERE cedula = ANY($1::text[])`, tf.cedulas); err != nil {
			t.Error(err)
		}
	})
	return tf
}

// newCase envía un caso por el formulario del ingreso y devuelve su id.
func (tf *trayFixture) newCase(cedula, motivo string) int64 {
	tf.t.Helper()
	tf.cedulas = append(tf.cedulas, cedula)
	body := helpDeskCase(cedula)
	body["motivo"] = motivo
	if code, out, _ := helpDeskPost(tf.t, tf.a, "198.51.100.7", body); code != http.StatusCreated {
		tf.t.Fatalf("el caso debía recibirse: %d %v", code, out)
	}
	var id int64
	if err := tf.a.pool.QueryRow(tf.ctx, `
		SELECT id FROM mesa_ayuda_casos WHERE cedula = $1 AND motivo = $2 AND estado IN ('ABIERTO', 'EN_PROCESO')`,
		cedula, motivo).Scan(&id); err != nil {
		tf.t.Fatal(err)
	}
	return id
}

// tray busca el caso id en la bandeja, recorriendo sus páginas.
func (tf *trayFixture) tray(tok, estado string, id int64) map[string]any {
	tf.t.Helper()
	for page := 1; ; page++ {
		code, out := request(tf.t, tf.h, tok, http.MethodGet,
			fmt.Sprintf("/api/mesa-ayuda/bandeja?estado=%s&page=%d&page_size=50", estado, page), nil)
		if code != http.StatusOK {
			tf.t.Fatalf("bandeja: %d %v", code, out)
		}
		casos, _ := out["casos"].([]any)
		for _, c := range casos {
			if caso := c.(map[string]any); caso["id"] == float64(id) {
				return caso
			}
		}
		if len(casos) == 0 {
			return nil
		}
	}
}

func (tf *trayFixture) action(tok string, id int64, what string, body any) (int, map[string]any) {
	tf.t.Helper()
	return request(tf.t, tf.h, tok, http.MethodPost, fmt.Sprintf("/api/mesa-ayuda/bandeja/%d/%s", id, what), body)
}

func cuentaDe(caso map[string]any) map[string]any {
	c, _ := caso["cuenta"].(map[string]any)
	return c
}

func casoDe(out map[string]any) map[string]any {
	c, _ := out["caso"].(map[string]any)
	return c
}

func TestBandejaSoloParaQuienAdministraUsuarios(t *testing.T) {
	tf := newTrayFixture(t)
	if code, _ := request(t, tf.h, "", http.MethodGet, "/api/mesa-ayuda/bandeja", nil); code != http.StatusUnauthorized {
		t.Fatalf("sin sesión debía responder 401: %d", code)
	}
	for _, role := range []string{auth.RoleSupervisorCall, auth.RoleSupervisorTienda, auth.RoleAsesorCall, auth.RoleAsesorTienda} {
		_, _, tok := tf.user(role)
		if code, _ := request(t, tf.h, tok, http.MethodGet, "/api/mesa-ayuda/bandeja", nil); code != http.StatusForbidden {
			t.Errorf("%s no debía ver la bandeja: %d", role, code)
		}
		if code, _ := tf.action(tok, 1, "cerrar", map[string]string{"resultado": "RESUELTO", "nota": "Hecho por otro"}); code != http.StatusForbidden {
			t.Errorf("%s no debía cerrar casos: %d", role, code)
		}
	}
	for _, role := range []string{auth.RoleAdministrador, auth.RoleLider, auth.RoleBack} {
		_, _, tok := tf.user(role)
		code, out := request(t, tf.h, tok, http.MethodGet, "/api/mesa-ayuda/bandeja", nil)
		if code != http.StatusOK || out["estado"] != "abiertos" {
			t.Errorf("%s debía ver la bandeja: %d %v", role, code, out)
		}
	}
	_, _, tok := tf.user(auth.RoleBack)
	if code, _ := request(t, tf.h, tok, http.MethodGet, "/api/mesa-ayuda/bandeja?estado=todos", nil); code != http.StatusBadRequest {
		t.Errorf("un estado desconocido debía responder 400: %d", code)
	}
}

func TestBandejaAtiendeRestableceYCierra(t *testing.T) {
	tf := newTrayFixture(t)
	asesorID, asesor, _ := tf.user(auth.RoleAsesorCall)
	_, _, back := tf.user(auth.RoleBack)
	_, _, lider := tf.user(auth.RoleLider)
	// La cuenta quedó bloqueada por intentos fallidos.
	if _, err := tf.a.pool.Exec(tf.ctx, `UPDATE users SET failed_attempts = 5, locked_until = now() + interval '15 minutes'
		WHERE id = $1::bigint`, asesorID); err != nil {
		t.Fatal(err)
	}
	id := tf.newCase(asesor, "USUARIO_BLOQUEADO")

	caso := tf.tray(back, "abiertos", id)
	if caso == nil {
		t.Fatal("el caso debía estar en la bandeja de abiertos")
	}
	cuenta := cuentaDe(caso)
	if caso["estado"] != "ABIERTO" || caso["motivo_label"] != "Mi usuario está bloqueado" || caso["telefono"] != "3001234567" ||
		cuenta == nil || cuenta["administrable"] != true || cuenta["id"] != float64(asesorID) || cuenta["locked"] != true ||
		cuenta["is_active"] != true || cuenta["role"] != auth.RoleAsesorCall {
		t.Fatalf("el caso debía traer sus datos y la cuenta de la cédula: %v", caso)
	}

	// El Back lo toma: los demás ven quién lo tiene y no se lo quitan.
	code, out := tf.action(back, id, "atender", nil)
	if code != http.StatusOK || casoDe(out)["estado"] != "EN_PROCESO" || casoDe(out)["atendido_por"] == nil {
		t.Fatalf("atender: %d %v", code, out)
	}
	if code, out := tf.action(back, id, "atender", nil); code != http.StatusOK {
		t.Fatalf("volver a atender su propio caso no debía fallar: %d %v", code, out)
	}
	code, out = tf.action(lider, id, "atender", nil)
	if code != http.StatusConflict || errorCode(out) != "case_taken" {
		t.Fatalf("el caso ya tenía quién lo atendiera: %d %v", code, out)
	}

	// Restablecer sí lo puede hacer otra persona, para que el caso no se atasque.
	code, out = tf.action(lider, id, "restablecer-contrasena", nil)
	temporal, _ := out["temporary_password"].(string)
	if code != http.StatusOK || temporal == "" || out["username"] != asesor || cuentaDe(casoDe(out))["locked"] != false {
		t.Fatalf("restablecer: %d %v", code, out)
	}
	code, login := request(t, tf.h, "", http.MethodPost, "/api/auth/login", map[string]string{"username": asesor, "password": temporal})
	if user, _ := login["user"].(map[string]any); code != http.StatusOK || user["must_change_password"] != true {
		t.Fatalf("debía ingresar con la temporal y cambiarla: %d %v", code, login)
	}

	// Cerrar pide resultado y nota.
	code, out = tf.action(back, id, "cerrar", map[string]string{"resultado": "LISTO", "nota": " "})
	if code != http.StatusUnprocessableEntity || fieldError(out, "resultado") == "" || fieldError(out, "nota") == "" {
		t.Fatalf("cerrar sin resultado ni nota: %d %v", code, out)
	}
	// La nota le llega a la persona por correo: no puede llevar la contraseña.
	code, out = tf.action(back, id, "cerrar", map[string]string{"resultado": "RESUELTO", "nota": "Su clave es " + temporal})
	if code != http.StatusUnprocessableEntity || !strings.Contains(fieldError(out, "nota"), "contraseña") {
		t.Fatalf("la nota con la contraseña debía rechazarse: %d %v", code, out)
	}
	code, out = tf.action(back, id, "cerrar", map[string]string{"resultado": "RESUELTO", "nota": "  Contraseña   entregada por llamada. "})
	if c := casoDe(out); code != http.StatusOK || c["estado"] != "RESUELTO" || c["nota"] != "Contraseña entregada por llamada." ||
		c["atendido_at"] == nil {
		t.Fatalf("cerrar: %d %v", code, out)
	}
	if tf.tray(back, "abiertos", id) != nil || tf.tray(back, "cerrados", id) == nil {
		t.Fatal("el caso cerrado debía pasar a la bandeja de cerrados")
	}
	// Cerrado no se toca más.
	for _, what := range []string{"atender", "restablecer-contrasena"} {
		if code, out := tf.action(back, id, what, nil); code != http.StatusConflict || errorCode(out) != "case_closed" {
			t.Errorf("%s con el caso cerrado: %d %v", what, code, out)
		}
	}
	if code, out := tf.action(back, id, "cerrar", map[string]string{"resultado": "DESCARTADO", "nota": "Otra vez"}); code != http.StatusConflict {
		t.Errorf("cerrar dos veces: %d %v", code, out)
	}
	if code, _ := tf.action(back, 9_000_000_000_000, "cerrar", map[string]string{"resultado": "RESUELTO", "nota": "No existe"}); code != http.StatusNotFound {
		t.Errorf("un caso que no existe debía responder 404: %d", code)
	}
	// Si la persona vuelve a escribir, llega un caso nuevo.
	if nuevo := tf.newCase(asesor, "USUARIO_BLOQUEADO"); nuevo == id {
		t.Fatal("debía crearse un caso nuevo")
	}
}

// La verificación en dos pasos se retiró: la bandeja ya no la reinicia ni la
// muestra, y un caso que quedó guardado con ese motivo se sigue viendo y
// atendiendo como cualquier otro.
func TestBandejaSinVerificacionEnDosPasos(t *testing.T) {
	tf := newTrayFixture(t)
	_, sup, _ := tf.user(auth.RoleSupervisorCall)
	_, _, back := tf.user(auth.RoleBack)
	// El formulario ya no recibe ese motivo.
	body := helpDeskCase(sup)
	body["motivo"] = "CODIGO_DOS_PASOS"
	if code, out, _ := helpDeskPost(t, tf.a, "198.51.100.7", body); code != http.StatusUnprocessableEntity {
		t.Fatalf("el motivo retirado no debía recibirse: %d %v", code, out)
	}
	// Un caso de antes del retiro.
	tf.cedulas = append(tf.cedulas, sup)
	var id int64
	if err := tf.a.pool.QueryRow(tf.ctx, `
		INSERT INTO mesa_ayuda_casos (motivo, cedula, nombre, telefono_contacto, detalle)
		VALUES ('CODIGO_DOS_PASOS', $1, 'Persona De Antes', '3001234567', 'No me llega el código de la app.')
		RETURNING id`, sup).Scan(&id); err != nil {
		t.Fatal(err)
	}
	caso := tf.tray(back, "abiertos", id)
	if caso == nil || !strings.Contains(fmt.Sprint(caso["motivo_label"]), "dos pasos") {
		t.Fatalf("el caso anterior debía verse con el texto de su motivo: %v", caso)
	}
	c := cuentaDe(caso)
	if c["administrable"] != true {
		t.Fatalf("el Back de Accesos administra al supervisor: %v", c)
	}
	for _, campo := range []string{"mfa_required", "mfa_enrolled"} {
		if _, ok := c[campo]; ok {
			t.Errorf("la cuenta ya no debe traer %s: %v", campo, c)
		}
	}
	// La ruta del reinicio ya no existe.
	noRoute(t, tf.h, back, fmt.Sprintf("/api/mesa-ayuda/bandeja/%d/reiniciar-verificacion", id))
	// El caso se atiende y se cierra como cualquier otro.
	if code, out := tf.action(back, id, "restablecer-contrasena", nil); code != http.StatusOK || out["temporary_password"] == nil {
		t.Fatalf("restablecer desde un caso anterior: %d %v", code, out)
	}
	if code, out := tf.action(back, id, "cerrar", map[string]string{"resultado": "RESUELTO", "nota": "Ya ingresa sin el segundo paso."}); code != http.StatusOK {
		t.Fatalf("cerrar un caso anterior: %d %v", code, out)
	}
}

func TestBandejaSoloCambiaCuentasQueAdministra(t *testing.T) {
	tf := newTrayFixture(t)
	_, lider, _ := tf.user(auth.RoleLider)
	_, backCedula, back := tf.user(auth.RoleBack)
	_, _, admin := tf.user(auth.RoleAdministrador)
	inactivoID, inactivo, _ := tf.user(auth.RoleAsesorTienda)
	if _, err := tf.a.pool.Exec(tf.ctx, `UPDATE users SET is_active = FALSE WHERE id = $1::bigint`, inactivoID); err != nil {
		t.Fatal(err)
	}
	sinCuenta := fmt.Sprintf("%d99", tf.f.base)

	// Un Líder: el Back de Accesos solo ve el rol y no puede cambiarle nada.
	casoLider := tf.newCase(lider, "OLVIDE_CONTRASENA")
	c := cuentaDe(tf.tray(back, "abiertos", casoLider))
	if c["administrable"] != false || c["role"] != auth.RoleLider || c["full_name"] != nil || c["id"] != nil {
		t.Fatalf("de una cuenta que no administra solo debía ver el rol: %v", c)
	}
	if code, out := tf.action(back, casoLider, "restablecer-contrasena", nil); code != http.StatusForbidden {
		t.Errorf("restablecer-contrasena de un Líder por el Back: %d %v", code, out)
	}
	// Lo atiende el Administrador.
	if code, out := tf.action(admin, casoLider, "restablecer-contrasena", nil); code != http.StatusOK {
		t.Fatalf("el Administrador sí administra al Líder: %d %v", code, out)
	}
	// Su propia cuenta tampoco.
	casoPropio := tf.newCase(backCedula, "OLVIDE_CONTRASENA")
	if code, _ := tf.action(back, casoPropio, "restablecer-contrasena", nil); code != http.StatusForbidden {
		t.Errorf("nadie se restablece a sí mismo desde la bandeja: %d", code)
	}
	// Una cuenta desactivada no se restablece: su jefe pide la reactivación.
	casoInactivo := tf.newCase(inactivo, "OLVIDE_CONTRASENA")
	if code, out := tf.action(back, casoInactivo, "restablecer-contrasena", nil); code != http.StatusConflict || errorCode(out) != "account_inactive" {
		t.Errorf("cuenta desactivada: %d %v", code, out)
	}
	// Una cédula sin cuenta: se ve el caso, sin cuenta, y solo se puede cerrar.
	casoSinCuenta := tf.newCase(sinCuenta, "OLVIDE_CONTRASENA")
	if caso := tf.tray(back, "abiertos", casoSinCuenta); caso == nil || caso["cuenta"] != nil {
		t.Fatalf("el caso sin cuenta debía verse sin cuenta: %v", caso)
	}
	if code, out := tf.action(back, casoSinCuenta, "restablecer-contrasena", nil); code != http.StatusConflict || errorCode(out) != "no_account" {
		t.Errorf("cédula sin cuenta: %d %v", code, out)
	}
	code, out := tf.action(back, casoSinCuenta, "cerrar", map[string]string{"resultado": "DESCARTADO", "nota": "No es de la operación"})
	if code != http.StatusOK || casoDe(out)["estado"] != "DESCARTADO" {
		t.Fatalf("descartar: %d %v", code, out)
	}
}
