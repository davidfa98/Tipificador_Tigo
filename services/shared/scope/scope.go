// Package scope define el alcance de datos de cada usuario: qué solicitudes
// alcanza a ver y gestionar y qué usuarios administra, según su rol, su
// entidad (la operación que atiende: Tigo, Coltel...) y su regional (la de su
// tienda).
//
//   - Administrador y Coordinador: todo.
//   - Asesor Call Center y Supervisor Call: solo su entidad.
//   - Asesor Tienda y Supervisor Tienda: solo su regional.
//
// El alcance se lee de la base en cada petición y no del token: un cambio de
// entidad o de tienda aplica de inmediato, sin volver a iniciar sesión. Todos
// los servicios lo aplican en el servidor con las reglas de este paquete, para
// que la cola, la búsqueda, los informes y la administración de usuarios
// digan lo mismo.
//
// Mixto (un usuario de Call Center sin entidad, que atiende todas las
// operaciones) está desactivado: no se puede asignar y quien siga sin entidad
// no alcanza ninguna solicitud hasta que le asignen una. La lógica y el dato
// se conservan: se reactiva con la variable ENTIDAD_MIXTO_ENABLED=true.
package scope

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/config"
)

// EnvMixto es la variable de entorno que vuelve a activar la entidad Mixto.
// Debe tener el mismo valor en todos los servicios.
const EnvMixto = "ENTIDAD_MIXTO_ENABLED"

// MixtoEnabled indica si la entidad Mixto está activada en la configuración.
// Por defecto no lo está.
func MixtoEnabled() bool {
	return config.Bool(EnvMixto, false)
}

// NoEntityLabel es el nombre que se muestra para un usuario de Call Center sin
// entidad: Mixto cuando está activado; si no, queda pendiente de asignar.
func NoEntityLabel(mixto bool) string {
	if mixto {
		return "Mixto"
	}
	return "Sin entidad"
}

// Querier es lo mínimo que se necesita de un pool o una transacción.
type Querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Scope es el alcance vigente de un usuario.
type Scope struct {
	UserID int64
	// Role es el rol del token, que es con el que el servicio ya validó el
	// permiso sobre el módulo. Vacío si el usuario ya no existe: sin alcance.
	Role string
	// Entidad: la operación que atiende. Solo cuenta para los roles de Call
	// Center. Sin entidad es Mixto.
	EntidadID *int64
	Entidad   *string
	// Tienda asignada y la regional a la que pertenece esa tienda. Solo
	// cuentan para los roles de tienda.
	TiendaID   *int64
	Tienda     *string
	RegionalID *int64
	Regional   *string
	// Mixto indica si la entidad Mixto está activada.
	Mixto bool
}

// Load lee de la base el alcance vigente del usuario autenticado.
func Load(ctx context.Context, q Querier, c *auth.Claims, mixto bool) (Scope, error) {
	s := Scope{UserID: c.UserID, Mixto: mixto}
	err := q.QueryRow(ctx, `
		SELECT u.entidad_id, e.label, u.tienda_id, t.label, t.parent_id, r.label
		  FROM users u
		  LEFT JOIN catalog_items e ON e.id = u.entidad_id
		  LEFT JOIN catalog_items t ON t.id = u.tienda_id
		  LEFT JOIN catalog_items r ON r.id = t.parent_id
		 WHERE u.id = $1::bigint`, c.UserID).
		Scan(&s.EntidadID, &s.Entidad, &s.TiendaID, &s.Tienda, &s.RegionalID, &s.Regional)
	if errors.Is(err, pgx.ErrNoRows) {
		// El usuario ya no existe: se deja sin rol y, por tanto, sin alcance.
		return s, nil
	}
	if err != nil {
		return s, err
	}
	s.Role = c.Role
	return s, nil
}

// global indica si el rol ve y administra todo.
func global(role string) bool {
	return role == auth.RoleAdministrador || role == auth.RoleCoordinador
}

// AllEntitiesLabel es el nombre que se muestra para quien no está limitado a
// una entidad: el Administrador, el Coordinador y los roles de tienda.
const AllEntitiesLabel = "Todas"

// EntityLabel es el nombre, para mostrar, de la entidad a la que está limitado
// el usuario. Solo los roles de Call Center tienen una.
func (s Scope) EntityLabel() string {
	switch {
	case !auth.RoleUsesEntidad(s.Role):
		return AllEntitiesLabel
	case s.Entidad != nil:
		return *s.Entidad
	}
	return NoEntityLabel(s.Mixto)
}

// Filter limita las solicitudes que alcanza un usuario. Un campo en nil no
// limita por ese dato.
type Filter struct {
	// None: el usuario no alcanza ninguna solicitud.
	None        bool
	OperacionID *int64
	RegionalID  *int64
	TiendaID    *int64
}

// Solicitudes devuelve el filtro de solicitudes del usuario. Vale para todo lo
// que lee o toma una solicitud: cola, toma manual y automática, retoma,
// búsqueda, detalle, historial e informes.
func (s Scope) Solicitudes() Filter {
	switch {
	case global(s.Role):
		return Filter{}
	case auth.RoleUsesEntidad(s.Role):
		if s.EntidadID != nil {
			return Filter{OperacionID: s.EntidadID}
		}
		// Sin entidad es Mixto: todas las operaciones, pero solo si Mixto
		// está activado.
		if s.Mixto {
			return Filter{}
		}
	case auth.RoleNeedsTienda(s.Role):
		if s.RegionalID != nil {
			return Filter{RegionalID: s.RegionalID}
		}
		// Una tienda sin regional en el catálogo: el usuario queda limitado a
		// su tienda, que es lo más que se puede afirmar de su alcance.
		if s.TiendaID != nil {
			return Filter{TiendaID: s.TiendaID}
		}
	}
	return Filter{None: true}
}

// Unassigned explica, para mostrárselo al usuario, por qué no alcanza ninguna
// solicitud. Devuelve una cadena vacía si sí tiene alcance.
func (s Scope) Unassigned() string {
	if !s.Solicitudes().None {
		return ""
	}
	switch {
	case auth.RoleUsesEntidad(s.Role):
		return "Tu usuario no tiene una entidad asignada. Pide a tu coordinador que te asigne una para poder trabajar."
	case auth.RoleNeedsTienda(s.Role):
		return "Tu usuario no tiene una tienda asignada. Pide a tu coordinador que te la asigne para poder trabajar."
	}
	return "Tu usuario no tiene un alcance asignado. Avisa al administrador."
}

// All indica si el filtro no limita nada.
func (f Filter) All() bool {
	return !f.None && f.OperacionID == nil && f.RegionalID == nil && f.TiendaID == nil
}

// Covers indica si una solicitud de esa operación, regional y tienda está
// dentro del filtro.
func (f Filter) Covers(operacionID, regionalID, tiendaID int64) bool {
	return !f.None &&
		(f.OperacionID == nil || *f.OperacionID == operacionID) &&
		(f.RegionalID == nil || *f.RegionalID == regionalID) &&
		(f.TiendaID == nil || *f.TiendaID == tiendaID)
}

// Where devuelve las condiciones SQL del filtro, listas para añadir a un WHERE
// (cada una empieza con " AND"), y sus argumentos. alias es el alias de
// solicitudes_cancelacion en la consulta y first el número del primer
// parámetro libre. Solo incluye las condiciones que aplican: así la cola por
// entidad sigue resolviéndose con su índice y la cola sin límite con el suyo.
func (f Filter) Where(alias string, first int) (string, []any) {
	if f.None {
		return " AND FALSE", nil
	}
	if alias != "" {
		alias += "."
	}
	var sb strings.Builder
	var args []any
	add := func(column string, id *int64) {
		if id == nil {
			return
		}
		fmt.Fprintf(&sb, " AND %s%s = $%d::bigint", alias, column, first+len(args))
		args = append(args, *id)
	}
	add("operacion_id", f.OperacionID)
	add("regional_id", f.RegionalID)
	add("tienda_id", f.TiendaID)
	return sb.String(), args
}

// Key identifica el filtro, para separar las copias en caché de cada alcance.
func (f Filter) Key() string {
	if f.None {
		return "ninguna"
	}
	part := func(prefix string, id *int64) string {
		if id == nil {
			return prefix + "*"
		}
		return prefix + strconv.FormatInt(*id, 10)
	}
	return part("o", f.OperacionID) + part("r", f.RegionalID) + part("t", f.TiendaID)
}

// UserFilter limita a qué usuarios administra alguien: qué roles y, dentro de
// ellos, de qué entidad o de qué regional.
type UserFilter struct {
	// None: no administra a nadie.
	None bool
	// Roles que puede crear y administrar.
	Roles []string
	// EntidadID: solo usuarios de esa entidad.
	EntidadID *int64
	// RegionalID: solo usuarios cuya tienda es de esa regional. TiendaID:
	// solo los de esa tienda (cuando la tienda no tiene regional).
	RegionalID *int64
	TiendaID   *int64
}

// Users devuelve a qué usuarios administra el usuario, si su rol tiene el
// módulo Usuarios:
//
//   - Administrador: todos los roles, sin límite.
//   - Coordinador: supervisores y asesores, sin límite.
//   - Supervisor Call: asesores de Call Center de su misma entidad.
//   - Supervisor Tienda: asesores de tienda de su misma regional.
func (s Scope) Users() UserFilter {
	roles := auth.CreatableRoles(s.Role)
	if len(roles) == 0 {
		return UserFilter{None: true}
	}
	switch {
	case global(s.Role):
		return UserFilter{Roles: roles}
	case s.Role == auth.RoleSupervisorCall:
		if s.EntidadID != nil {
			return UserFilter{Roles: roles, EntidadID: s.EntidadID}
		}
		if s.Mixto {
			return UserFilter{Roles: roles}
		}
	case s.Role == auth.RoleSupervisorTienda:
		if s.RegionalID != nil {
			return UserFilter{Roles: roles, RegionalID: s.RegionalID}
		}
		if s.TiendaID != nil {
			return UserFilter{Roles: roles, TiendaID: s.TiendaID}
		}
	}
	return UserFilter{None: true}
}

// UsersUnassigned explica por qué el usuario no administra a nadie aunque su
// rol tenga el módulo Usuarios. Devuelve una cadena vacía si sí administra.
func (s Scope) UsersUnassigned() string {
	if !s.Users().None {
		return ""
	}
	switch s.Role {
	case auth.RoleSupervisorCall:
		return "Tu usuario no tiene una entidad asignada. Pide a tu coordinador que te asigne una para poder administrar usuarios."
	case auth.RoleSupervisorTienda:
		return "Tu usuario no tiene una tienda asignada. Pide a tu coordinador que te la asigne para poder administrar usuarios."
	}
	return "Tu rol no administra usuarios."
}

// Covers indica si un usuario con ese rol, entidad, regional y tienda está
// dentro de lo que el filtro deja administrar.
func (f UserFilter) Covers(role string, entidadID, regionalID, tiendaID *int64) bool {
	if f.None {
		return false
	}
	manageable := false
	for _, r := range f.Roles {
		if r == role {
			manageable = true
			break
		}
	}
	return manageable && within(f.EntidadID, entidadID) && within(f.RegionalID, regionalID) && within(f.TiendaID, tiendaID)
}

// within indica si el valor cumple el límite; sin límite, siempre.
func within(limit, value *int64) bool {
	return limit == nil || (value != nil && *value == *limit)
}
