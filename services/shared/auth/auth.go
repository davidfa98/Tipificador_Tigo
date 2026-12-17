// Package auth define los roles, los módulos, la matriz de permisos por rol
// (configurable desde la base de datos) y la validación de los tokens de acceso
// que emite gateway-auth-service.
package auth

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
)

// Roles del sistema. RoleBack es el Back de Accesos: un rol dedicado a crear y
// administrar usuarios, que no usa ningún otro módulo (ver Locked).
const (
	RoleAdministrador    = "ADMINISTRADOR"
	RoleLider            = "LIDER"
	RoleBack             = "BACK"
	RoleSupervisorCall   = "SUPERVISOR_CALL"
	RoleSupervisorTienda = "SUPERVISOR_TIENDA"
	RoleAsesorCall       = "ASESOR_CALL"
	RoleAsesorTienda     = "ASESOR_TIENDA"
)

// LegacyRoleCoordinador es el nombre anterior del rol Líder. La base ya no lo
// guarda (el paso "rol Líder" de shared/dbschema lo cambia al arrancar), pero
// un token emitido por la versión anterior durante el despliegue puede traerlo
// todavía: se acepta como Líder hasta que venza, a los pocos minutos.
const LegacyRoleCoordinador = "COORDINADOR"

// CanonicalRole devuelve el nombre vigente del rol: COORDINADOR pasa a LIDER.
func CanonicalRole(role string) string {
	if role == LegacyRoleCoordinador {
		return RoleLider
	}
	return role
}

// AllRoles lista todos los roles válidos.
var AllRoles = []string{
	RoleAdministrador, RoleLider, RoleBack, RoleSupervisorCall,
	RoleSupervisorTienda, RoleAsesorCall, RoleAsesorTienda,
}

// operativeRoles son los roles de la operación: supervisores y asesores.
var operativeRoles = []string{RoleSupervisorCall, RoleSupervisorTienda, RoleAsesorCall, RoleAsesorTienda}

// creatable indica qué roles puede crear cada rol. El control de accesos está
// centralizado en el Administrador, el Líder y el Back de Accesos, que crean y
// administran usuarios de cualquier entidad y regional (ManagesAllUsers).
//
// La excepción es el Supervisor Call: crea Asesores Call de su propia entidad
// de Call Center (ABAI, Emtelco...) y de su misma operación, y los consulta,
// pero no los edita, no los desactiva ni les restablece la contraseña. El
// límite por entidad lo aplica gateway-auth-service en cada petición. El
// Supervisor Tienda y los asesores no crean ni administran a nadie.
//
// El Líder y el Back de Accesos administran a los supervisores y a los
// asesores. Solo el Administrador crea a otro Administrador, a un Líder o a un
// Back de Accesos, para que nadie cree a alguien de su mismo nivel.
var creatable = map[string][]string{
	RoleAdministrador:  AllRoles,
	RoleLider:          operativeRoles,
	RoleBack:           operativeRoles,
	RoleSupervisorCall: {RoleAsesorCall},
}

// ManagesAllUsers indica si el rol administra usuarios (editar, desactivar,
// restablecer) sin límite de entidad: el Administrador, el Líder y el Back de
// Accesos. Los demás roles con módulo Usuarios (el Supervisor Call) solo crean
// y consultan a los de su entidad.
func ManagesAllUsers(role string) bool {
	return role == RoleAdministrador || role == RoleLider || role == RoleBack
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

// RolesWithEntidad son los roles que trabajan por entidad (la operación que
// atienden: Tigo, Coltel...): los de Call Center. A ellos la entidad les
// limita lo que ven, gestionan y administran. A los demás no les aplica.
var RolesWithEntidad = []string{RoleSupervisorCall, RoleAsesorCall}

// RoleUsesEntidad indica si el rol trabaja por entidad.
func RoleUsesEntidad(role string) bool {
	return slices.Contains(RolesWithEntidad, role)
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
	c.Role = CanonicalRole(c.Role)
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

// Guard valida tokens de acceso y permisos en cada microservicio.
type Guard struct {
	secret   []byte
	perms    PermissionSource
	sessions SessionSource
}

// NewGuard crea el validador. El secreto debe tener al menos 32 caracteres.
// Mientras no se le asigne otra fuente con WithPermissions aplica la matriz
// inicial de permisos.
func NewGuard(secret string) (*Guard, error) {
	if len(secret) < 32 {
		return nil, errors.New("JWT_SECRET debe tener al menos 32 caracteres")
	}
	return &Guard{secret: []byte(secret), perms: StaticPermissions(DefaultMatrix())}, nil
}

// WithPermissions define de dónde se lee la matriz de permisos por rol.
func (g *Guard) WithPermissions(src PermissionSource) *Guard {
	g.perms = src
	return g
}

// WithSessions hace que, además de la firma y la vigencia del token, se
// compruebe que su sesión siga viva: no revocada (cierre de sesión,
// contraseña restablecida) y con el usuario activo y en el mismo rol.
func (g *Guard) WithSessions(src SessionSource) *Guard {
	g.sessions = src
	return g
}

// Permissions devuelve la fuente de permisos del validador.
func (g *Guard) Permissions() PermissionSource { return g.perms }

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

// RequireAuth exige un token válido de cualquier rol. Un usuario con cambio de
// contraseña pendiente no puede usar ningún módulo.
func (g *Guard) RequireAuth(next http.HandlerFunc) http.Handler {
	return g.require(nil, false, next)
}

// RequireAuthAllowPending es igual a RequireAuth pero admite usuarios con
// cambio de contraseña pendiente. Solo se usa en los endpoints de perfil y
// contraseña.
func (g *Guard) RequireAuthAllowPending(next http.HandlerFunc) http.Handler {
	return g.require(nil, true, next)
}

// RequireModule exige que el rol del usuario tenga permitido el módulo en la
// matriz de permisos vigente. Se consulta en cada petición: un cambio del
// Administrador aplica sin que nadie tenga que volver a iniciar sesión.
func (g *Guard) RequireModule(module string, next http.HandlerFunc) http.Handler {
	return g.RequireAnyModule([]string{module}, next)
}

// RequireAnyModule exige al menos uno de los módulos indicados.
func (g *Guard) RequireAnyModule(modules []string, next http.HandlerFunc) http.Handler {
	return g.require(func(w http.ResponseWriter, r *http.Request, c *Claims) bool {
		m, err := g.perms.Matrix(r.Context())
		if err != nil {
			// Sin poder leer los permisos no se deja pasar a nadie.
			slog.Error("no se pudieron leer los permisos", "err", err, "path", r.URL.Path)
			httpx.Error(w, http.StatusServiceUnavailable, "permissions_unavailable",
				"No se pudieron verificar tus permisos. Intenta de nuevo en un momento.")
			return false
		}
		for _, module := range modules {
			if m.Allowed(c.Role, module) {
				return true
			}
		}
		httpx.Error(w, http.StatusForbidden, "forbidden", "Tu rol no tiene permiso para este módulo.")
		return false
	}, false, next)
}

// RequireRole exige que el rol esté entre los indicados, sin pasar por la
// matriz. Se usa para lo que nunca es configurable, como administrar la propia
// matriz de permisos, que es exclusivo del Administrador.
func (g *Guard) RequireRole(roles []string, next http.HandlerFunc) http.Handler {
	return g.require(func(w http.ResponseWriter, _ *http.Request, c *Claims) bool {
		if slices.Contains(roles, c.Role) {
			return true
		}
		httpx.Error(w, http.StatusForbidden, "forbidden", "Tu rol no tiene permiso para esta acción.")
		return false
	}, false, next)
}

func (g *Guard) require(allow func(http.ResponseWriter, *http.Request, *Claims) bool, allowPending bool, next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := g.Authenticate(r)
		if err != nil {
			httpx.Error(w, http.StatusUnauthorized, "unauthorized", "Sesión inválida o vencida. Inicia sesión de nuevo.")
			return
		}
		if g.sessions != nil {
			alive, err := g.sessions.Alive(r.Context(), c)
			if err != nil {
				// Sin poder comprobar la sesión no se deja pasar a nadie.
				slog.Error("no se pudo comprobar la sesión", "err", err, "path", r.URL.Path)
				httpx.Error(w, http.StatusServiceUnavailable, "session_unavailable",
					"No se pudo verificar tu sesión. Intenta de nuevo en un momento.")
				return
			}
			if !alive {
				httpx.Error(w, http.StatusUnauthorized, "unauthorized", "Sesión inválida o vencida. Inicia sesión de nuevo.")
				return
			}
		}
		if c.MustChangePassword && !allowPending {
			httpx.Error(w, http.StatusForbidden, "password_change_required", "Debes cambiar tu contraseña antes de continuar.")
			return
		}
		if allow != nil && !allow(w, r, c) {
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, c)))
	})
}
