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
	if !slices.Equal(RolesGestion, []string{RoleAsesorCall}) {
		t.Fatalf("solo ASESOR_CALL puede gestionar, hay: %v", RolesGestion)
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
