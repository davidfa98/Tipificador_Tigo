// Package auth define los roles, la matriz de permisos (RBAC) y la validación
// de los tokens de acceso que emite gateway-auth-service.
package auth

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
)

// Roles del sistema.
const (
	RoleAdministrador    = "ADMINISTRADOR"
	RoleCoordinador      = "COORDINADOR"
	RoleSupervisorCall   = "SUPERVISOR_CALL"
	RoleSupervisorTienda = "SUPERVISOR_TIENDA"
	RoleAsesorCall       = "ASESOR_CALL"
	RoleAsesorTienda     = "ASESOR_TIENDA"
)

// AllRoles lista todos los roles válidos.
var AllRoles = []string{
	RoleAdministrador, RoleCoordinador, RoleSupervisorCall,
	RoleSupervisorTienda, RoleAsesorCall, RoleAsesorTienda,
}

// Grupos de roles por permiso. Son la única fuente de verdad del RBAC.
var (
	// Registran solicitudes en el Módulo Formulario. El Administrador tiene
	// acceso a todos los módulos.
	RolesFormulario = []string{RoleAsesorTienda, RoleAdministrador}
	// Gestionan leads. Bloqueo duro: ningún rol de tienda, ningún supervisor
	// y tampoco el Coordinador. El Administrador tiene acceso a todos los módulos.
	RolesGestion = []string{RoleAsesorCall, RoleAdministrador}
	// Consultan el resumen rápido por agente del Módulo Gestión.
	RolesResumenAgentes = []string{RoleAsesorCall, RoleSupervisorCall, RoleCoordinador, RoleAdministrador}
	// Usan el Módulo Búsqueda (solo lectura).
	RolesBusqueda = AllRoles
	// Ven el Módulo Informes y administran usuarios.
	RolesSupervision = []string{RoleAdministrador, RoleCoordinador, RoleSupervisorCall, RoleSupervisorTienda}
	// Administran los catálogos. Un cambio aquí afecta el formulario y la
	// tipificación de toda la operación, por eso los supervisores no entran.
	RolesCatalogos = []string{RoleCoordinador, RoleAdministrador}
)

// creatable indica qué roles puede crear y administrar cada rol.
var creatable = map[string][]string{
	RoleAdministrador:    AllRoles,
	RoleCoordinador:      {RoleSupervisorCall, RoleSupervisorTienda},
	RoleSupervisorCall:   {RoleAsesorCall},
	RoleSupervisorTienda: {RoleAsesorTienda},
}

// CreatableRoles devuelve los roles que el rol dado puede crear.
func CreatableRoles(role string) []string {
	return slices.Clone(creatable[role])
}

// CanManageRole indica si actor puede crear o administrar usuarios con rol target.
func CanManageRole(actor, target string) bool {
	return slices.Contains(creatable[actor], target)
}

// RoleNeedsTienda indica si el rol exige una tienda asignada.
func RoleNeedsTienda(role string) bool {
	return role == RoleAsesorTienda || role == RoleSupervisorTienda
}

// ValidRole indica si el rol existe.
func ValidRole(role string) bool {
	return slices.Contains(AllRoles, role)
}

// Claims es el contenido del token de acceso.
type Claims struct {
	UserID             int64  `json:"uid"`
	Username           string `json:"usr"`
	FullName           string `json:"name"`
	Role               string `json:"role"`
	TiendaID           *int64 `json:"tienda,omitempty"`
	SessionID          string `json:"sid"`
	MustChangePassword bool   `json:"pwd,omitempty"`
	jwt.RegisteredClaims
}

const issuer = "tipificador-gateway-auth"

// Sign firma un token de acceso con HS256.
func Sign(secret []byte, c Claims, ttl time.Duration) (string, time.Time, error) {
	now := time.Now()
	exp := now.Add(ttl)
	c.RegisteredClaims = jwt.RegisteredClaims{
		Issuer:    issuer,
		IssuedAt:  jwt.NewNumericDate(now),
		ExpiresAt: jwt.NewNumericDate(exp),
	}
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString(secret)
	return tok, exp, err
}

// Parse valida la firma, el emisor y la vigencia del token.
func Parse(secret []byte, token string) (*Claims, error) {
	var c Claims
	_, err := jwt.ParseWithClaims(token, &c, func(*jwt.Token) (any, error) { return secret, nil },
		jwt.WithValidMethods([]string{"HS256"}), jwt.WithIssuer(issuer), jwt.WithExpirationRequired())
	if err != nil {
		return nil, err
	}
	if c.UserID <= 0 || !ValidRole(c.Role) {
		return nil, errors.New("token sin identidad válida")
	}
	return &c, nil
}

type ctxKey struct{}

// From devuelve la identidad autenticada de la solicitud.
func From(ctx context.Context) *Claims {
	c, _ := ctx.Value(ctxKey{}).(*Claims)
	return c
}

// Guard valida tokens de acceso en cada microservicio.
type Guard struct {
	secret []byte
}

// NewGuard crea el validador. El secreto debe tener al menos 32 caracteres.
func NewGuard(secret string) (*Guard, error) {
	if len(secret) < 32 {
		return nil, errors.New("JWT_SECRET debe tener al menos 32 caracteres")
	}
	return &Guard{secret: []byte(secret)}, nil
}

// Secret devuelve la llave de firma.
func (g *Guard) Secret() []byte { return g.secret }

// Authenticate extrae y valida el token de la cabecera Authorization.
func (g *Guard) Authenticate(r *http.Request) (*Claims, error) {
	h := r.Header.Get("Authorization")
	if !strings.HasPrefix(h, "Bearer ") {
		return nil, errors.New("sin token")
	}
	return Parse(g.secret, strings.TrimPrefix(h, "Bearer "))
}

// Require exige un token válido y que el rol esté entre los permitidos.
// Un usuario con cambio de contraseña pendiente no puede usar ningún módulo.
func (g *Guard) Require(roles []string, next http.HandlerFunc) http.Handler {
	return g.require(roles, false, next)
}

// RequireAllowPending es igual a Require pero admite usuarios con cambio de
// contraseña pendiente. Solo se usa en los endpoints de perfil y contraseña.
func (g *Guard) RequireAllowPending(roles []string, next http.HandlerFunc) http.Handler {
	return g.require(roles, true, next)
}

func (g *Guard) require(roles []string, allowPending bool, next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := g.Authenticate(r)
		if err != nil {
			httpx.Error(w, http.StatusUnauthorized, "unauthorized", "Sesión inválida o vencida. Inicia sesión de nuevo.")
			return
		}
		if c.MustChangePassword && !allowPending {
			httpx.Error(w, http.StatusForbidden, "password_change_required", "Debes cambiar tu contraseña antes de continuar.")
			return
		}
		if !slices.Contains(roles, c.Role) {
			httpx.Error(w, http.StatusForbidden, "forbidden", "Tu rol no tiene permiso para esta acción.")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, c)))
	})
}
