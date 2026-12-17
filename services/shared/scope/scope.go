// Package scope define el alcance de datos de cada usuario: qué solicitudes
// alcanza a ver y gestionar, según su rol, su entidad (la operación que
// atiende: Tigo, Coltel...) y su regional (la de su tienda).
//
//   - Administrador y Líder: todo.
//   - Asesor Call Center y Supervisor Call: solo su entidad.
//   - Asesor Tienda y Supervisor Tienda: solo su regional.
//   - Back de Accesos: ninguna. Solo administra usuarios.
//
// El alcance se lee de la base en cada petición y no del token: un cambio de
// entidad o de tienda aplica de inmediato, sin volver a iniciar sesión. Todos
// los servicios lo aplican en el servidor con las reglas de este paquete, para
// que la cola, la búsqueda y los informes digan lo mismo.
//
// La administración de usuarios no tiene alcance por entidad ni por regional:
// está centralizada en el Administrador, el Líder y el Back de Accesos, que
// administran usuarios de todas (auth.CanManageRole dice de qué roles).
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
	return "Sin operación"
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
	// EntidadCallID y EntidadCall: la entidad de Call Center (ABAI, Emtelco,
	// Tigo) de un Asesor Call o Supervisor Call. EntidadCallGeneral es true
	// cuando esa entidad ve a todas las demás (Tigo); si no, es un aliado y
	// solo ve lo suyo.
	EntidadCallID      *int64
	EntidadCall        *string
	EntidadCallGeneral bool
	// Mixto indica si la entidad Mixto está activada.
	Mixto bool
}

// Load lee de la base el alcance vigente del usuario autenticado.
func Load(ctx context.Context, q Querier, c *auth.Claims, mixto bool) (Scope, error) {
	s := Scope{UserID: c.UserID, Mixto: mixto}
	err := q.QueryRow(ctx, `
		SELECT u.entidad_id, e.label, u.tienda_id, t.label, t.parent_id, r.label,
		       u.entidad_call_id, ec.label, COALESCE(ec.alcance_general, FALSE)
		  FROM users u
		  LEFT JOIN catalog_items e ON e.id = u.entidad_id
		  LEFT JOIN catalog_items ec ON ec.id = u.entidad_call_id
		  LEFT JOIN catalog_items t ON t.id = u.tienda_id
		  LEFT JOIN catalog_items r ON r.id = t.parent_id
		 WHERE u.id = $1::bigint`, c.UserID).
		Scan(&s.EntidadID, &s.Entidad, &s.TiendaID, &s.Tienda, &s.RegionalID, &s.Regional,
			&s.EntidadCallID, &s.EntidadCall, &s.EntidadCallGeneral)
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

// global indica si el rol alcanza las solicitudes de todas las entidades y
// regionales.
func global(role string) bool {
	return role == auth.RoleAdministrador || role == auth.RoleLider
}

// AllEntitiesLabel es el nombre que se muestra para quien no está limitado a
// una entidad: el Administrador, el Líder y los roles de tienda.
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
	// EntidadCallID limita a las gestiones de una entidad de Call Center: las
	// que tiene o cerró un asesor de esa entidad. Las solicitudes sin tomar no
	// tienen entidad y las alcanzan todas: es la cola compartida.
	EntidadCallID *int64
}

// CallEntity devuelve la entidad de Call Center a la que está limitado el
// usuario, o nil si no lo limita ninguna: el Administrador, el Líder, los
// roles de tienda y quien pertenece a la entidad general (Tigo). El segundo
// valor es false cuando es un usuario de Call Center sin entidad asignada, que
// no alcanza nada.
func (s Scope) CallEntity() (*int64, bool) {
	switch {
	case !auth.RoleUsesEntidad(s.Role):
		return nil, true
	case s.EntidadCallID == nil:
		return nil, false
	case s.EntidadCallGeneral:
		return nil, true
	}
	return s.EntidadCallID, true
}

// Solicitudes devuelve el filtro de solicitudes del usuario. Vale para todo lo
// que lee o toma una solicitud: cola, toma manual y automática, retoma,
// búsqueda, detalle, historial e informes.
func (s Scope) Solicitudes() Filter {
	switch {
	case global(s.Role):
		return Filter{}
	case auth.RoleUsesEntidad(s.Role):
		// Un usuario de Call Center necesita las dos cosas: su entidad de Call
		// Center (ABAI, Emtelco, Tigo) y su operación (Tigo, Coltel).
		call, ok := s.CallEntity()
		if !ok {
			break
		}
		if s.EntidadID != nil {
			return Filter{OperacionID: s.EntidadID, EntidadCallID: call}
		}
		// Sin operación es Mixto: todas las operaciones, pero solo si Mixto
		// está activado.
		if s.Mixto {
			return Filter{EntidadCallID: call}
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
	case auth.RoleUsesEntidad(s.Role) && s.EntidadCallID == nil:
		return "Tu usuario no tiene una entidad de Call Center asignada. Pide a tu líder que te asigne una para poder trabajar."
	case auth.RoleUsesEntidad(s.Role):
		return "Tu usuario no tiene una operación asignada. Pide a tu líder que te asigne una para poder trabajar."
	case auth.RoleNeedsTienda(s.Role):
		return "Tu usuario no tiene una tienda asignada. Pide a tu líder que te la asigne para poder trabajar."
	}
	return "Tu usuario no tiene un alcance asignado. Avisa al administrador."
}

// All indica si el filtro no limita nada.
func (f Filter) All() bool {
	return !f.None && f.OperacionID == nil && f.RegionalID == nil && f.TiendaID == nil && f.EntidadCallID == nil
}

// Covers indica si una solicitud de esa operación, regional y tienda está
// dentro del filtro. entidadCallID es la entidad de Call Center que la tiene o
// la cerró (nil si nadie la ha tomado).
func (f Filter) Covers(operacionID, regionalID, tiendaID int64, entidadCallID *int64) bool {
	return !f.None &&
		(f.OperacionID == nil || *f.OperacionID == operacionID) &&
		(f.RegionalID == nil || *f.RegionalID == regionalID) &&
		(f.TiendaID == nil || *f.TiendaID == tiendaID) &&
		(f.EntidadCallID == nil || entidadCallID == nil || *f.EntidadCallID == *entidadCallID)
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
	if f.EntidadCallID != nil {
		fmt.Fprintf(&sb, " AND (%[1]sentidad_call_id IS NULL OR %[1]sentidad_call_id = $%[2]d::bigint)",
			alias, first+len(args))
		args = append(args, *f.EntidadCallID)
	}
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
	return part("o", f.OperacionID) + part("r", f.RegionalID) + part("t", f.TiendaID) + part("c", f.EntidadCallID)
}
