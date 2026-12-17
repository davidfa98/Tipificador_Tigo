package main

import (
	"net/http"
	"testing"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/pii"
)

// El correo de cada usuario: obligatorio al crearlo, cifrado en la base, uno
// por persona, y solo lo cambia quien administra al usuario. Es a donde la
// mesa de ayuda le avisa de sus casos.
func TestCorreoDeLosUsuarios(t *testing.T) {
	a, ctx, f := permissionsFixture(t)
	api := newUsersAPI(t, a, f)
	tigo, _ := operations(t, a, ctx)
	_, back := f.addCall("Accesos "+f.tag, auth.RoleBack, nil)
	call := map[string]any{"entidad_id": tigo}
	with := func(extra map[string]any) map[string]any {
		out := map[string]any{"entidad_id": tigo}
		for k, v := range extra {
			out[k] = v
		}
		return out
	}

	// Sin correo, o con uno mal escrito, no se crea.
	for _, bad := range []any{"", "   ", "ana.perez", "ana@correo", "ana perez@correo.com", "<b>a</b>@correo.com",
		"ana@correo.com\r\nBcc: otro@correo.com", nil} {
		extra := with(map[string]any{"email": bad})
		if code, out := api.create(back, auth.RoleAsesorCall, extra); code != http.StatusUnprocessableEntity ||
			fieldError(out, "email") != emailRuleMessage {
			t.Errorf("el correo %q debía rechazarse: %d %v", bad, code, out)
		}
	}

	// Se guarda en minúsculas, cifrado y con su huella; la API lo devuelve legible.
	id, user := api.mustCreate(back, auth.RoleAsesorCall, with(map[string]any{"email": "  Ana.Perez." + f.tag + "@Correo.COM "}))
	want := "ana.perez." + f.tag + "@correo.com"
	if user["email"] != want {
		t.Fatalf("correo al crear: %v", user["email"])
	}
	var stored, hash string
	if err := a.pool.QueryRow(ctx, `SELECT email, email_hash FROM users WHERE id = $1::bigint`, id).Scan(&stored, &hash); err != nil {
		t.Fatal(err)
	}
	if !pii.IsEncrypted(stored) || hash != a.cipher.Index(pii.Email, want) {
		t.Fatalf("el correo debía guardarse cifrado y con su huella: %q %q", stored, hash)
	}
	if got, _ := api.list(back, nil); got[id]["email"] != want {
		t.Errorf("el listado debía traer el correo: %v", got[id])
	}

	// Un correo es de una sola persona, se escriba como se escriba.
	if code, out := api.create(back, auth.RoleAsesorCall, with(map[string]any{"email": "ANA.PEREZ." + f.tag + "@correo.com"})); code != http.StatusUnprocessableEntity ||
		fieldError(out, "email") != emailTaken {
		t.Errorf("un correo repetido debía rechazarse: %d %v", code, out)
	}
	otro, _ := api.mustCreate(back, auth.RoleAsesorCall, call)

	// Editar: se cambia si viene, no se puede dejar vacío y tampoco repetir.
	nuevo := "ana.nuevo." + f.tag + "@correo.com"
	if code, user := api.patch(back, id, map[string]any{"email": nuevo}); code != http.StatusOK || user["email"] != nuevo {
		t.Fatalf("cambiar el correo: %d %v", code, user)
	}
	if code, user := api.patch(back, id, map[string]any{"full_name": "Agente " + f.tag + " Otro"}); code != http.StatusOK || user["email"] != nuevo {
		t.Fatalf("editar el nombre no debía tocar el correo: %d %v", code, user)
	}
	if code, out := api.patch(back, id, map[string]any{"email": ""}); code != http.StatusUnprocessableEntity || fieldError(out, "email") == "" {
		t.Errorf("el correo no se puede borrar: %d %v", code, out)
	}
	if code, out := api.patch(back, otro, map[string]any{"email": nuevo}); code != http.StatusUnprocessableEntity ||
		fieldError(out, "email") != emailTaken {
		t.Errorf("otro usuario no puede quedar con el mismo correo: %d %v", code, out)
	}

	// Un usuario anterior al cambio, sin correo, se ve sin correo y se le puede poner.
	viejo, _ := f.addCall("Agente "+f.tag+" Viejo", auth.RoleAsesorCall, &tigo)
	if got, _ := api.list(back, nil); got[viejo]["email"] != nil {
		t.Errorf("un usuario sin correo debía verse sin correo: %v", got[viejo])
	}
	if code, user := api.patch(back, viejo, map[string]any{"email": "viejo." + f.tag + "@correo.com"}); code != http.StatusOK ||
		user["email"] != "viejo."+f.tag+"@correo.com" {
		t.Errorf("ponerle correo a un usuario anterior: %d %v", code, user)
	}

	// Un supervisor de otra entidad no alcanza al usuario: tampoco su correo.
	// Se le responde igual que si no existiera.
	supID, sup := f.addCall("Supervisor "+f.tag, auth.RoleSupervisorCall, &tigo)
	_, emtelco, _ := callEntities(t, a, ctx)
	f.setEntidadCall(supID, &emtelco)
	if code, _ := api.patch(sup, id, map[string]any{"email": "otro." + f.tag + "@correo.com"}); code != http.StatusNotFound {
		t.Errorf("un supervisor de otra entidad no debía cambiar correos: %d", code)
	}
}
