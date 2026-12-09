package auth

import (
	"slices"
	"testing"
	"time"
)

func TestCreationMatrix(t *testing.T) {
	allowed := map[string][]string{
		RoleAdministrador:    AllRoles,
		RoleCoordinador:      {RoleSupervisorCall, RoleSupervisorTienda},
		RoleSupervisorCall:   {RoleAsesorCall},
		RoleSupervisorTienda: {RoleAsesorTienda},
		RoleAsesorCall:       {},
		RoleAsesorTienda:     {},
	}
	for _, actor := range AllRoles {
		for _, target := range AllRoles {
			want := slices.Contains(allowed[actor], target)
			if got := CanManageRole(actor, target); got != want {
				t.Errorf("CanManageRole(%s, %s) = %v, want %v", actor, target, got, want)
			}
		}
	}
}

func TestGestionIsExclusive(t *testing.T) {
	want := []string{RoleAsesorCall, RoleAdministrador}
	if !slices.Equal(RolesGestion, want) {
		t.Fatalf("solo %v pueden gestionar, hay: %v", want, RolesGestion)
	}
	// Bloqueo duro: los roles de tienda y de supervisión nunca gestionan.
	for _, r := range []string{RoleAsesorTienda, RoleSupervisorTienda, RoleSupervisorCall, RoleCoordinador} {
		if slices.Contains(RolesGestion, r) {
			t.Errorf("%s no puede gestionar", r)
		}
	}
}

func TestAdministradorUsaTodosLosModulos(t *testing.T) {
	grupos := map[string][]string{
		"formulario": RolesFormulario, "gestión": RolesGestion, "resumen de agentes": RolesResumenAgentes,
		"búsqueda": RolesBusqueda, "supervisión": RolesSupervision, "catálogos": RolesCatalogos,
	}
	for nombre, roles := range grupos {
		if !slices.Contains(roles, RoleAdministrador) {
			t.Errorf("el Administrador debe tener acceso a %s", nombre)
		}
	}
	if !slices.Equal(RolesFormulario, []string{RoleAsesorTienda, RoleAdministrador}) {
		t.Errorf("solo ASESOR_TIENDA y ADMINISTRADOR registran solicitudes, hay: %v", RolesFormulario)
	}
}

func TestCatalogosSoloCoordinadorYAdministrador(t *testing.T) {
	want := []string{RoleCoordinador, RoleAdministrador}
	if !slices.Equal(RolesCatalogos, want) {
		t.Fatalf("solo %v administran catálogos, hay: %v", want, RolesCatalogos)
	}
	// Los supervisores y los asesores nunca cambian un catálogo.
	for _, r := range []string{RoleSupervisorCall, RoleSupervisorTienda, RoleAsesorCall, RoleAsesorTienda} {
		if slices.Contains(RolesCatalogos, r) {
			t.Errorf("%s no puede administrar catálogos", r)
		}
	}
}

func TestTokenRoundTrip(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	tok, _, err := Sign(secret, Claims{UserID: 7, Username: "a", Role: RoleAsesorCall, SessionID: "s"}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	c, err := Parse(secret, tok)
	if err != nil || c.UserID != 7 || c.Role != RoleAsesorCall {
		t.Fatalf("token inválido: %v %+v", err, c)
	}
	if _, err := Parse([]byte("otra-llave-de-32-caracteres-xxxxxxx"), tok); err == nil {
		t.Error("debe rechazar una firma con otra llave")
	}
	expired, _, _ := Sign(secret, Claims{UserID: 7, Role: RoleAsesorCall}, -time.Minute)
	if _, err := Parse(secret, expired); err == nil {
		t.Error("debe rechazar un token vencido")
	}
	bad, _, _ := Sign(secret, Claims{UserID: 7, Role: "ROOT"}, time.Minute)
	if _, err := Parse(secret, bad); err == nil {
		t.Error("debe rechazar un rol inexistente")
	}
}
