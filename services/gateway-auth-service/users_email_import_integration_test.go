package main

import (
	"net/http"
	"strings"
	"testing"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/pii"
)

// Carga de correos en bloque: solo completa correos vacíos, cifrados y con su
// huella, de los usuarios que administra quien carga; reporta cada fila que no
// aplica y con dry_run no guarda nada. Requiere TEST_DATABASE_URL.
func TestCargaDeCorreos(t *testing.T) {
	a, ctx, f := permissionsFixture(t)
	h := serve(a)
	_, back := f.addCall("Accesos "+f.tag, auth.RoleBack, nil)
	_, lider := f.addCall("Lider "+f.tag, auth.RoleLider, nil)
	_, supCall := f.addCall("Supervisor "+f.tag, auth.RoleSupervisorCall, nil)

	asesor := func(name string) (int64, string) {
		return f.add("Agente "+f.tag+" "+name, auth.RoleAsesorCall, nil, true, "x")
	}
	sinCorreo1, ced1 := asesor("Uno")
	sinCorreo2, ced2 := asesor("Dos")
	conOtro, cedOtro := asesor("Otro")
	conMismo, cedMismo := asesor("Mismo")
	dueno, _ := asesor("Dueno")
	_, cedF := asesor("F")
	_, cedG := asesor("G")
	_, cedH := asesor("H")
	_, cedAdmin := f.add("Admin "+f.tag, auth.RoleAdministrador, nil, true, "x")

	mail := func(local string) string { return local + "." + f.tag + "@correo.com" }
	setEmail(t, a, ctx, conOtro, mail("otro.anterior"))
	setEmail(t, a, ctx, conMismo, mail("mismo"))
	setEmail(t, a, ctx, dueno, mail("ocupado"))

	rows := []map[string]string{
		{"username": " " + ced1 + " ", "email": "  " + strings.ToUpper(mail("uno")) + " "}, // 1 ok, normalizado
		{"username": ced2, "email": mail("dos")},                                           // 2 ok
		{"username": ced1, "email": mail("uno")},                                           // 3 fila repetida
		{"username": cedOtro, "email": mail("otro.nuevo")},                                 // 4 ya tiene otro
		{"username": cedMismo, "email": mail("mismo")},                                     // 5 ya tenía el mismo
		{"username": "8999999999", "email": mail("nadie")},                                 // 6 no existe
		{"username": "abc", "email": mail("x")},                                            // 7 cédula inválida
		{"username": cedF, "email": "no-es-correo"},                                        // 8 correo inválido
		{"username": cedF, "email": mail("ocupado")},                                       // 9 correo de otro
		{"username": cedG, "email": mail("compartido")},                                    // 10 mismo correo, dos cédulas
		{"username": cedH, "email": mail("compartido")},                                    // 11
		{"username": cedAdmin, "email": mail("admin")},                                     // 12 rol que no administra el Líder
	}
	want := map[int]string{
		3: emailImportRepeated, 4: emailImportHasOther, 5: emailImportUnchanged, 6: emailImportNotFound,
		7: emailImportBadCedula, 8: emailImportBadEmail, 9: emailImportTaken, 10: emailImportDupEmail,
		11: emailImportDupEmail, 12: emailImportNotFound,
	}
	check := func(label string, out map[string]any, applied int) {
		t.Helper()
		if got := int(out["applied"].(float64)); got != applied {
			t.Errorf("%s: aplicadas %d, esperaba %d (%v)", label, got, applied, out)
		}
		got := map[int]string{}
		for _, raw := range out["issues"].([]any) {
			issue := raw.(map[string]any)
			got[int(issue["row"].(float64))] = issue["status"].(string)
			if issue["message"] == "" {
				t.Errorf("%s: la fila %v no trae mensaje", label, issue)
			}
		}
		for row, status := range want {
			if got[row] != status {
				t.Errorf("%s: fila %d quedó %q, esperaba %q", label, row, got[row], status)
			}
		}
		if len(got) != len(want) {
			t.Errorf("%s: filas con novedad %v, esperaba %v", label, got, want)
		}
	}
	stored := func(id int64) *string {
		t.Helper()
		var email *string
		if err := a.pool.QueryRow(ctx, `SELECT email FROM users WHERE id = $1::bigint`, id).Scan(&email); err != nil {
			t.Fatal(err)
		}
		return email
	}

	// Sin el módulo para administrar a todos no se puede cargar.
	if code, out := request(t, h, supCall, http.MethodPost, "/api/users/emails", map[string]any{"rows": rows}); code != http.StatusForbidden {
		t.Errorf("el Supervisor Call no debía poder cargar correos: %d %v", code, out)
	}
	// Vacío o con demasiadas filas se rechaza.
	if code, _ := request(t, h, back, http.MethodPost, "/api/users/emails", map[string]any{"rows": []any{}}); code != http.StatusUnprocessableEntity {
		t.Errorf("una carga vacía debía rechazarse: %d", code)
	}
	big := make([]map[string]string, emailImportMaxRows+1)
	for i := range big {
		big[i] = map[string]string{"username": ced1, "email": mail("uno")}
	}
	if code, _ := request(t, h, back, http.MethodPost, "/api/users/emails", map[string]any{"rows": big}); code != http.StatusUnprocessableEntity {
		t.Errorf("una carga de más de %d filas debía rechazarse: %d", emailImportMaxRows, code)
	}

	// Simulación: dice lo mismo que la carga y no guarda nada.
	code, out := request(t, h, lider, http.MethodPost, "/api/users/emails", map[string]any{"rows": rows, "dry_run": true})
	if code != http.StatusOK || out["dry_run"] != true {
		t.Fatalf("simular la carga: %d %v", code, out)
	}
	check("simulación", out, 2)
	if stored(sinCorreo1) != nil || stored(sinCorreo2) != nil {
		t.Fatal("la simulación no debía guardar correos")
	}

	// Carga real: completa los dos vacíos, cifrados y con su huella.
	code, out = request(t, h, lider, http.MethodPost, "/api/users/emails", map[string]any{"rows": rows})
	if code != http.StatusOK {
		t.Fatalf("cargar correos: %d %v", code, out)
	}
	check("carga", out, 2)
	for id, plain := range map[int64]string{sinCorreo1: mail("uno"), sinCorreo2: mail("dos")} {
		var enc, hash string
		if err := a.pool.QueryRow(ctx, `SELECT email, email_hash FROM users WHERE id = $1::bigint`, id).Scan(&enc, &hash); err != nil {
			t.Fatal(err)
		}
		got, err := a.cipher.Decrypt(pii.Email, enc)
		if !pii.IsEncrypted(enc) || err != nil || got != plain || hash != a.cipher.Index(pii.Email, plain) {
			t.Errorf("el correo de %d debía quedar cifrado como %q: %q %v", id, plain, got, err)
		}
	}
	if got, _ := a.cipher.Decrypt(pii.Email, *stored(conOtro)); got != mail("otro.anterior") {
		t.Errorf("a quien ya tenía correo no se le debía cambiar: %q", got)
	}

	// Una segunda carga igual ya no aplica nada: los correos quedaron puestos.
	code, out = request(t, h, back, http.MethodPost, "/api/users/emails", map[string]any{"rows": rows[:2]})
	if code != http.StatusOK || out["applied"].(float64) != 0 {
		t.Errorf("repetir la carga no debía aplicar nada: %d %v", code, out)
	}
}
