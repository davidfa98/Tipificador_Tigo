package auth

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Módulos de la plataforma. La matriz de permisos dice qué rol usa cada uno.
const (
	ModuleFormulario = "FORMULARIO"
	ModuleGestion    = "GESTION"
	ModuleBusqueda   = "BUSQUEDA"
	ModuleInformes   = "INFORMES"
	ModuleUsuarios   = "USUARIOS"
	ModuleCatalogos  = "CATALOGOS"
)

// AllModules lista los módulos en el orden en que se muestran.
var AllModules = []string{
	ModuleFormulario, ModuleGestion, ModuleBusqueda, ModuleInformes, ModuleUsuarios, ModuleCatalogos,
}

// ValidModule indica si el módulo existe.
func ValidModule(module string) bool {
	return slices.Contains(AllModules, module)
}

// Matrix es la matriz de permisos: rol -> módulo -> permitido.
type Matrix map[string]map[string]bool

// defaults es la matriz inicial. En las casillas configurables debe coincidir
// con la que siembra el paso "permisos por rol" de shared/dbschema (una prueba
// lo verifica). Las casillas fijas las decide Locked, sin importar lo que haya
// guardado en la base.
var defaults = map[string][]string{
	RoleLider:            {ModuleBusqueda, ModuleInformes, ModuleUsuarios, ModuleCatalogos},
	RoleBack:             {ModuleUsuarios},
	RoleSupervisorCall:   {ModuleBusqueda, ModuleInformes},
	RoleSupervisorTienda: {ModuleBusqueda, ModuleInformes},
	RoleAsesorCall:       {ModuleGestion, ModuleBusqueda},
	RoleAsesorTienda:     {ModuleFormulario, ModuleBusqueda},
}

// Locked indica si la celda no es configurable y, en ese caso, su valor fijo:
//
//   - El Administrador siempre tiene todos los módulos, para que nunca quede
//     bloqueado fuera de la plataforma.
//   - El Back de Accesos solo administra usuarios: tiene siempre el módulo
//     Usuarios y ningún otro, para que quien entrega los accesos no vea ni
//     gestione solicitudes de clientes.
//   - Bloqueo duro de gestión: el Asesor Tienda y el Supervisor Tienda nunca
//     gestionan una solicitud ni cambian su estado.
//   - Control de accesos centralizado: los supervisores y los asesores no
//     administran usuarios. Abrirles el módulo sería una vía de escalamiento
//     de privilegios.
func Locked(role, module string) (locked, allowed bool) {
	switch {
	case role == RoleAdministrador:
		return true, true
	case role == RoleBack:
		return true, module == ModuleUsuarios
	case module == ModuleGestion && (role == RoleAsesorTienda || role == RoleSupervisorTienda):
		return true, false
	case module == ModuleUsuarios && len(creatable[role]) == 0:
		return true, false
	}
	return false, false
}

// LockReason explica, para mostrarlo en la matriz, por qué la celda es fija.
// Devuelve una cadena vacía si la celda es configurable.
func LockReason(role, module string) string {
	switch {
	case role == RoleAdministrador:
		return "El Administrador siempre conserva acceso total."
	case role == RoleBack:
		return "El Back de Accesos solo administra usuarios."
	case module == ModuleGestion && (role == RoleAsesorTienda || role == RoleSupervisorTienda):
		return "Bloqueo de seguridad: los roles de tienda no gestionan solicitudes."
	case module == ModuleUsuarios && len(creatable[role]) == 0:
		return "Control de accesos centralizado: solo el Administrador, el Líder y el Back de Accesos administran usuarios."
	}
	return ""
}

// DefaultAllowed es el valor inicial de la celda.
func DefaultAllowed(role, module string) bool {
	if locked, allowed := Locked(role, module); locked {
		return allowed
	}
	return slices.Contains(defaults[role], module)
}

// DefaultMatrix devuelve la matriz inicial completa.
func DefaultMatrix() Matrix {
	m := Matrix{}
	for _, role := range AllRoles {
		m[role] = map[string]bool{}
		for _, module := range AllModules {
			m[role][module] = DefaultAllowed(role, module)
		}
	}
	return m
}

// Allowed indica si el rol puede usar el módulo. Las celdas fijas mandan sobre
// lo que diga la matriz; una celda ausente toma su valor inicial.
func (m Matrix) Allowed(role, module string) bool {
	if !ValidRole(role) || !ValidModule(module) {
		return false
	}
	if locked, allowed := Locked(role, module); locked {
		return allowed
	}
	if v, ok := m[role][module]; ok {
		return v
	}
	return DefaultAllowed(role, module)
}

// Modules devuelve, en orden, los módulos que el rol puede usar.
func (m Matrix) Modules(role string) []string {
	out := []string{}
	for _, module := range AllModules {
		if m.Allowed(role, module) {
			out = append(out, module)
		}
	}
	return out
}

// Complete devuelve la matriz con todas las celdas resueltas, lista para
// mostrarla.
func (m Matrix) Complete() Matrix {
	out := Matrix{}
	for _, role := range AllRoles {
		out[role] = map[string]bool{}
		for _, module := range AllModules {
			out[role][module] = m.Allowed(role, module)
		}
	}
	return out
}

// PermissionSource entrega la matriz de permisos vigente.
type PermissionSource interface {
	Matrix(ctx context.Context) (Matrix, error)
}

// StaticPermissions es una matriz fija. Se usa en pruebas y como valor inicial.
type StaticPermissions Matrix

// Matrix devuelve la matriz fija.
func (s StaticPermissions) Matrix(context.Context) (Matrix, error) { return Matrix(s), nil }

// DBPermissions lee la matriz de la tabla role_permissions. Como se consulta en
// cada petición, guarda una copia unos segundos: un cambio del Administrador
// tarda como máximo ese tiempo en aplicar en todos los servicios.
type DBPermissions struct {
	pool *pgxpool.Pool
	ttl  time.Duration

	mu      sync.Mutex
	current Matrix
	loaded  time.Time
}

// NewDBPermissions crea la fuente de permisos sobre la base de datos.
func NewDBPermissions(pool *pgxpool.Pool, ttl time.Duration) *DBPermissions {
	return &DBPermissions{pool: pool, ttl: ttl}
}

// Invalidate descarta la copia en memoria. El servicio que cambia la matriz lo
// llama para aplicar el cambio de inmediato.
func (p *DBPermissions) Invalidate() {
	p.mu.Lock()
	p.loaded = time.Time{}
	p.mu.Unlock()
}

// Matrix devuelve la matriz vigente.
func (p *DBPermissions) Matrix(ctx context.Context) (Matrix, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.current != nil && time.Since(p.loaded) < p.ttl {
		return p.current, nil
	}
	m, err := p.load(ctx)
	if err != nil {
		// Con una copia anterior se sigue atendiendo con ella: es preferible a
		// tumbar la operación por un tropiezo momentáneo de la base. Sin
		// ninguna copia no hay con qué decidir y se devuelve el error.
		if p.current != nil {
			slog.Warn("no se pudieron refrescar los permisos; se usa la última copia", "err", err)
			return p.current, nil
		}
		return nil, err
	}
	p.current, p.loaded = m, time.Now()
	return m, nil
}

func (p *DBPermissions) load(ctx context.Context) (Matrix, error) {
	m := DefaultMatrix()
	rows, err := p.pool.Query(ctx, `SELECT role, module, allowed FROM role_permissions`)
	if err == nil {
		for rows.Next() {
			var role, module string
			var allowed bool
			if err := rows.Scan(&role, &module, &allowed); err != nil {
				rows.Close()
				return nil, err
			}
			if _, ok := m[role]; ok && ValidModule(module) {
				m[role][module] = allowed
			}
		}
		rows.Close()
		err = rows.Err()
	}
	// Si la tabla todavía no existe nadie ha podido cambiar la matriz: rige la
	// inicial. Pasa solo mientras termina de aplicarse la actualización.
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "42P01" {
		return DefaultMatrix(), nil
	}
	if err != nil {
		return nil, err
	}
	return m, nil
}
