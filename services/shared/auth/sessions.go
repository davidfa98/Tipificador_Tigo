package auth

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// SessionSource dice si la sesión con la que se emitió un token sigue viva.
//
// El token de acceso dura unos minutos y su firma no cambia cuando el usuario
// cierra sesión, lo desactivan o le restablecen la contraseña. Sin esta
// comprobación un token copiado seguiría sirviendo hasta vencer.
type SessionSource interface {
	Alive(ctx context.Context, c *Claims) (bool, error)
}

// DBSessions comprueba la sesión en la tabla user_sessions: debe existir, no
// estar revocada ni vencida, y su usuario debe seguir activo y con el mismo
// rol del token. Guarda la respuesta unos segundos para no consultar la base
// en cada petición: cerrar sesión o desactivar a alguien tarda como máximo
// ese tiempo en aplicar en todos los servicios, y es inmediato en el servicio
// que hizo el cambio (ver Forget).
type DBSessions struct {
	pool *pgxpool.Pool
	ttl  time.Duration

	mu    sync.Mutex
	items map[string]sessionState
}

type sessionState struct {
	alive   bool
	checked time.Time
}

// maxSessionEntries acota la memoria de la copia: son las sesiones vistas en
// los últimos segundos, así que el tope solo se alcanza bajo abuso.
const maxSessionEntries = 20000

// NewDBSessions crea la comprobación de sesiones sobre la base de datos. Con
// ttl 0 consulta la base en cada petición.
func NewDBSessions(pool *pgxpool.Pool, ttl time.Duration) *DBSessions {
	return &DBSessions{pool: pool, ttl: ttl, items: map[string]sessionState{}}
}

// Forget descarta lo recordado. Lo llama el servicio que revoca sesiones para
// que el cambio le aplique de inmediato.
func (s *DBSessions) Forget() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.items = map[string]sessionState{}
	s.mu.Unlock()
}

// isUUID indica si el texto tiene la forma de un identificador de sesión. Uno
// con otra forma no puede existir: se descarta sin consultar la base.
func isUUID(v string) bool {
	if len(v) != 36 {
		return false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
				return false
			}
		}
	}
	return true
}

// Alive indica si la sesión del token sigue viva.
func (s *DBSessions) Alive(ctx context.Context, c *Claims) (bool, error) {
	if !isUUID(c.SessionID) {
		return false, nil
	}
	now := time.Now()
	s.mu.Lock()
	prev, seen := s.items[c.SessionID]
	s.mu.Unlock()
	if seen && now.Sub(prev.checked) < s.ttl {
		return prev.alive, nil
	}

	var active bool
	var role string
	err := s.pool.QueryRow(ctx, `
		SELECT u.is_active, u.role
		  FROM user_sessions s JOIN users u ON u.id = s.user_id
		 WHERE s.id = $1::uuid AND s.user_id = $2::bigint
		   AND s.revoked_at IS NULL AND s.expires_at > now()`, c.SessionID, c.UserID).Scan(&active, &role)
	alive := err == nil && active && CanonicalRole(role) == c.Role
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		// La base no respondió. Con una respuesta anterior se sigue con ella:
		// es preferible a sacar a todos por un tropiezo momentáneo. Sin
		// ninguna no hay con qué decidir.
		if seen {
			slog.Warn("no se pudo comprobar la sesión; se usa la última respuesta", "err", err)
			return prev.alive, nil
		}
		return false, err
	}

	s.mu.Lock()
	if len(s.items) >= maxSessionEntries {
		for k, st := range s.items {
			if now.Sub(st.checked) >= s.ttl {
				delete(s.items, k)
			}
		}
		if len(s.items) >= maxSessionEntries {
			s.items = map[string]sessionState{}
		}
	}
	s.items[c.SessionID] = sessionState{alive: alive, checked: now}
	s.mu.Unlock()
	return alive, nil
}
