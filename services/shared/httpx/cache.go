package httpx

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"
)

// maxCacheEntries es el tope de entradas de una caché. Las llaves salen del
// alcance de los usuarios (entidad, regional, tienda), así que son pocas; el
// tope evita que un error de programación la deje crecer sin límite.
const maxCacheEntries = 256

// loadTimeout es el tiempo máximo de una carga compartida. No depende de la
// petición que la inició: si ese usuario cierra la pestaña, los demás que
// esperan el mismo dato lo reciben igual.
const loadTimeout = 20 * time.Second

// flight es una carga en curso que comparten todas las peticiones que piden la
// misma llave al tiempo.
type flight[T any] struct {
	done  chan struct{}
	value T
	err   error
}

// run ejecuta la carga y convierte un pánico en error, para no dejar
// esperando para siempre a quienes comparten el resultado.
func (f *flight[T]) run(ctx context.Context, load func(context.Context) (T, error)) {
	defer func() {
		if rec := recover(); rec != nil {
			f.err = fmt.Errorf("pánico al cargar la caché: %v", rec)
		}
	}()
	f.value, f.err = load(ctx)
}

// TTLCache es una caché en memoria, de tamaño acotado, para respuestas de
// lectura frecuente.
type TTLCache[T any] struct {
	ttl     time.Duration
	mu      sync.Mutex
	items   map[string]cacheItem[T]
	flights map[string]*flight[T]
	// gen cambia con cada Clear: una carga que empezó antes no guarda su
	// resultado, que puede ser anterior al cambio que vació la caché.
	gen uint64
}

type cacheItem[T any] struct {
	value   T
	expires time.Time
}

// NewTTLCache crea una caché con el tiempo de vida indicado. Con 0 no guarda
// nada: cada lectura va a la fuente.
func NewTTLCache[T any](ttl time.Duration) *TTLCache[T] {
	return &TTLCache[T]{ttl: ttl, items: map[string]cacheItem[T]{}, flights: map[string]*flight[T]{}}
}

// Get devuelve el valor si existe y no ha vencido.
func (c *TTLCache[T]) Get(key string) (T, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	it, ok := c.items[key]
	if !ok || !time.Now().Before(it.expires) {
		var zero T
		return zero, false
	}
	return it.value, true
}

// Set guarda el valor y descarta las entradas vencidas.
func (c *TTLCache[T]) Set(key string, v T) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.set(key, v)
}

func (c *TTLCache[T]) set(key string, v T) {
	if c.ttl <= 0 {
		return
	}
	now := time.Now()
	for k, it := range c.items {
		if !now.Before(it.expires) {
			delete(c.items, k)
		}
	}
	if _, exists := c.items[key]; !exists && len(c.items) >= maxCacheEntries {
		// Llena: sale la entrada más próxima a vencer.
		var oldest string
		var at time.Time
		for k, it := range c.items {
			if oldest == "" || it.expires.Before(at) {
				oldest, at = k, it.expires
			}
		}
		delete(c.items, oldest)
	}
	c.items[key] = cacheItem[T]{value: v, expires: now.Add(c.ttl)}
}

// Load devuelve el valor de la llave y, si no está o ya venció, lo carga. Las
// peticiones que piden al tiempo una llave que no está comparten una sola
// carga: cuando muchos asesores refrescan a la vez, la base recibe una
// consulta y no una por asesor.
func (c *TTLCache[T]) Load(ctx context.Context, key string, load func(context.Context) (T, error)) (T, error) {
	if c.ttl <= 0 {
		return load(ctx)
	}
	c.mu.Lock()
	if it, ok := c.items[key]; ok && time.Now().Before(it.expires) {
		c.mu.Unlock()
		return it.value, nil
	}
	if f, ok := c.flights[key]; ok {
		c.mu.Unlock()
		select {
		case <-f.done:
			return f.value, f.err
		case <-ctx.Done():
			var zero T
			return zero, ctx.Err()
		}
	}
	f := &flight[T]{done: make(chan struct{})}
	c.flights[key] = f
	gen := c.gen
	c.mu.Unlock()

	loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), loadTimeout)
	f.run(loadCtx, load)
	cancel()

	c.mu.Lock()
	if c.flights[key] == f {
		delete(c.flights, key)
	}
	if f.err == nil && c.gen == gen {
		c.set(key, f.value)
	}
	c.mu.Unlock()
	close(f.done)
	return f.value, f.err
}

// Clear vacía la caché. Quien llegue después no se une a una carga que ya
// estaba en curso: empieza una nueva, que sí ve el cambio.
func (c *TTLCache[T]) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.items = map[string]cacheItem[T]{}
	c.flights = map[string]*flight[T]{}
	c.gen++
}

// SnapshotCache guarda informes ya calculados y serializados, y los mantiene
// al día en segundo plano. Está pensada para tableros que cuestan decenas o
// cientos de milisegundos en la base de datos:
//
//   - El informe no se calcula en cada clic: se entrega la copia en memoria.
//   - Run recalcula, cada ttl y de a uno, los informes que alguien consultó
//     hace poco. Quien consulta nunca espera ese cálculo.
//   - Solo espera quien pide un informe que no está en memoria (el primero del
//     día para ese alcance), y si varios lo piden al tiempo comparten un solo
//     cálculo.
//   - Un informe que nadie consulta en idle deja de recalcularse y sale de la
//     memoria. El número de entradas está acotado.
//
// Cada llave es un alcance completo (rango de fechas, entidad, regional,
// tienda): nadie recibe la copia de otro alcance.
type SnapshotCache struct {
	ttl, idle time.Duration
	// interval es cada cuánto Run revisa qué informes ya cumplieron su ttl.
	interval time.Duration
	mu       sync.Mutex
	items    map[string]*snapshot
}

type snapshot struct {
	value    Encoded
	built    time.Time
	lastUsed time.Time
	build    func(context.Context) (Encoded, error)
	flight   *flight[Encoded]
}

// NewSnapshotCache crea la caché. ttl es cada cuánto se recalcula un informe
// en uso. Con 0 no guarda nada: cada consulta calcula el informe.
func NewSnapshotCache(ttl time.Duration) *SnapshotCache {
	// Un informe sigue al día mientras alguien lo haya consultado en los
	// últimos minutos: volver a Informes después de pasar por otra pantalla no
	// espera un cálculo.
	idle := 10 * ttl
	if idle < 10*time.Minute {
		idle = 10 * time.Minute
	}
	interval := ttl / 4
	if interval < time.Second {
		interval = time.Second
	}
	if interval > 15*time.Second {
		interval = 15 * time.Second
	}
	return &SnapshotCache{ttl: ttl, idle: idle, interval: interval, items: map[string]*snapshot{}}
}

// maxAge es la edad máxima de una copia que se entrega sin recalcular. Run la
// renueva al cumplir ttl; este margen solo se agota si Run no pudo hacerlo
// (por ejemplo, la base no respondió), y entonces la consulta recalcula.
func (c *SnapshotCache) maxAge() time.Duration {
	return c.ttl + 2*c.interval
}

// Get devuelve el informe de la llave. build lo calcula; se guarda también
// para recalcularlo en segundo plano, así que no debe depender de la petición.
func (c *SnapshotCache) Get(ctx context.Context, key string, build func(context.Context) (Encoded, error)) (Encoded, error) {
	if c.ttl <= 0 {
		return build(ctx)
	}
	now := time.Now()
	c.mu.Lock()
	s := c.items[key]
	if s == nil {
		c.evictLocked(now)
		s = &snapshot{}
		c.items[key] = s
	}
	s.lastUsed, s.build = now, build
	if !s.built.IsZero() && now.Sub(s.built) < c.maxAge() {
		v := s.value
		c.mu.Unlock()
		return v, nil
	}
	f := s.flight
	if f == nil {
		f = c.startLocked(s)
	}
	c.mu.Unlock()
	select {
	case <-f.done:
		return f.value, f.err
	case <-ctx.Done():
		return Encoded{}, ctx.Err()
	}
}

// startLocked lanza el cálculo de un informe. Corre aparte de la petición que
// lo pidió, para que no se pierda si ese usuario se va.
func (c *SnapshotCache) startLocked(s *snapshot) *flight[Encoded] {
	f := &flight[Encoded]{done: make(chan struct{})}
	s.flight = f
	build := s.build
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
		f.run(ctx, build)
		cancel()
		c.mu.Lock()
		if f.err == nil {
			s.value, s.built = f.value, time.Now()
		}
		if s.flight == f {
			s.flight = nil
		}
		c.mu.Unlock()
		close(f.done)
	}()
	return f
}

// evictLocked saca los informes que nadie consulta y, si aun así está llena,
// el que lleva más tiempo sin consultarse.
func (c *SnapshotCache) evictLocked(now time.Time) {
	for k, s := range c.items {
		if s.flight == nil && now.Sub(s.lastUsed) > c.idle {
			delete(c.items, k)
		}
	}
	if len(c.items) < maxCacheEntries {
		return
	}
	var oldest string
	var at time.Time
	for k, s := range c.items {
		if s.flight == nil && (oldest == "" || s.lastUsed.Before(at)) {
			oldest, at = k, s.lastUsed
		}
	}
	if oldest != "" {
		delete(c.items, oldest)
	}
}

// Run mantiene al día, hasta que ctx termine, los informes en uso. Los
// recalcula de a uno para no ocupar más de una conexión de la base.
func (c *SnapshotCache) Run(ctx context.Context) {
	if c.ttl <= 0 {
		return
	}
	t := time.NewTicker(c.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			c.refreshDue(ctx)
		}
	}
}

func (c *SnapshotCache) refreshDue(ctx context.Context) {
	now := time.Now()
	type due struct {
		key   string
		built time.Time
	}
	var pending []due
	c.mu.Lock()
	c.evictLocked(now)
	for k, s := range c.items {
		if s.flight == nil && !s.built.IsZero() && now.Sub(s.built) >= c.ttl {
			pending = append(pending, due{k, s.built})
		}
	}
	c.mu.Unlock()
	// Primero el más antiguo.
	sort.Slice(pending, func(i, j int) bool { return pending[i].built.Before(pending[j].built) })
	for _, d := range pending {
		if ctx.Err() != nil {
			return
		}
		c.mu.Lock()
		s := c.items[d.key]
		if s == nil || s.flight != nil {
			c.mu.Unlock()
			continue
		}
		f := c.startLocked(s)
		c.mu.Unlock()
		select {
		case <-f.done:
			if f.err != nil {
				// Se sigue entregando la copia anterior hasta maxAge.
				slog.Warn("no se pudo refrescar un informe en caché", "err", f.err, "key", d.key)
			}
		case <-ctx.Done():
			return
		}
	}
}

// Len devuelve cuántos informes hay en memoria.
func (c *SnapshotCache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.items)
}

// Clear vacía la caché.
func (c *SnapshotCache) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.items = map[string]*snapshot{}
}
