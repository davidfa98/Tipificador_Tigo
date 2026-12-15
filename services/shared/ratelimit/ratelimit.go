// Package ratelimit limita cuántas veces por ventana de tiempo puede repetirse
// una acción por clave (una dirección IP o un usuario). Es la primera barrera
// contra automatismos: frena la fuerza bruta en el ingreso, el envío masivo del
// formulario y el raspado de datos por búsqueda.
//
// El conteo vive en la memoria de cada instancia del servicio. Con varias
// instancias el límite efectivo se multiplica por la cantidad de instancias.
package ratelimit

import (
	"sync"
	"time"
)

// Limiter cuenta eventos por clave en una ventana fija.
type Limiter struct {
	mu     sync.Mutex
	max    int
	window time.Duration
	hits   map[string]*bucket
	now    func() time.Time
	// swept es la última vez que se sacaron los contadores vencidos.
	swept time.Time
}

type bucket struct {
	count int
	reset time.Time
}

// New crea un limitador de max eventos por ventana. Con max <= 0 no limita.
func New(max int, window time.Duration) *Limiter {
	return &Limiter{max: max, window: window, hits: map[string]*bucket{}, now: time.Now}
}

// current devuelve el contador vigente de la clave, o nil si no tiene.
func (l *Limiter) current(key string, now time.Time) *bucket {
	// La limpieza recorre todo el mapa: se hace como mucho una vez por
	// segundo, para que un ataque con muchas claves distintas no convierta
	// cada petición en un recorrido completo.
	if len(l.hits) > 10000 && now.Sub(l.swept) >= time.Second {
		l.swept = now
		for k, b := range l.hits {
			if now.After(b.reset) {
				delete(l.hits, k)
			}
		}
	}
	if b, ok := l.hits[key]; ok && !now.After(b.reset) {
		return b
	}
	return nil
}

// Allow registra un evento y dice si todavía cabe en la ventana.
func (l *Limiter) Allow(key string) bool {
	if l.max <= 0 {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	b := l.current(key, now)
	if b == nil {
		l.hits[key] = &bucket{count: 1, reset: now.Add(l.window)}
		return true
	}
	b.count++
	return b.count <= l.max
}

// Hit registra un evento sin decidir nada. Con Blocked sirve para contar solo
// los fallos (por ejemplo, contraseñas erradas) y bloquear al llegar al tope.
func (l *Limiter) Hit(key string) {
	if l.max <= 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if b := l.current(key, now); b != nil {
		b.count++
		return
	}
	l.hits[key] = &bucket{count: 1, reset: now.Add(l.window)}
}

// Blocked dice si la clave ya llegó al tope en la ventana vigente, y cuánto
// falta para que se libere. No registra ningún evento.
func (l *Limiter) Blocked(key string) (bool, time.Duration) {
	if l.max <= 0 {
		return false, 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if b := l.current(key, now); b != nil && b.count >= l.max {
		return true, b.reset.Sub(now)
	}
	return false, 0
}

// Reset olvida la clave.
func (l *Limiter) Reset(key string) {
	l.mu.Lock()
	delete(l.hits, key)
	l.mu.Unlock()
}
