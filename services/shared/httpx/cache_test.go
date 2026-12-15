package httpx

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Cuando muchos piden a la vez un dato que no está en caché, la fuente recibe
// una sola consulta y todos reciben su resultado.
func TestLoadComparteUnaSolaCarga(t *testing.T) {
	c := NewTTLCache[int](time.Minute)
	var loads atomic.Int32
	release := make(chan struct{})
	load := func(context.Context) (int, error) {
		loads.Add(1)
		<-release
		return 42, nil
	}
	var wg sync.WaitGroup
	results := make([]int, 50)
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, err := c.Load(context.Background(), "k", load)
			if err != nil {
				t.Errorf("Load: %v", err)
			}
			results[i] = v
		}()
	}
	// Se deja que todos lleguen antes de soltar la carga.
	deadline := time.Now().Add(2 * time.Second)
	for loads.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
	close(release)
	wg.Wait()
	if n := loads.Load(); n != 1 {
		t.Fatalf("la fuente se consultó %d veces; debía ser 1", n)
	}
	for i, v := range results {
		if v != 42 {
			t.Fatalf("la petición %d recibió %d", i, v)
		}
	}
	// Ya en caché: no vuelve a cargar.
	if v, _ := c.Load(context.Background(), "k", func(context.Context) (int, error) { return 0, errors.New("no debía cargar") }); v != 42 {
		t.Fatalf("la caché devolvió %d", v)
	}
}

// Un cambio vacía la caché. Una carga que empezó antes del cambio no puede
// dejar guardado un dato viejo, y quien llegue después no se une a ella.
func TestClearDuranteUnaCargaNoGuardaElDatoViejo(t *testing.T) {
	c := NewTTLCache[string](time.Minute)
	started, release := make(chan struct{}), make(chan struct{})
	done := make(chan string)
	go func() {
		v, _ := c.Load(context.Background(), "k", func(context.Context) (string, error) {
			close(started)
			<-release
			return "viejo", nil
		})
		done <- v
	}()
	<-started
	c.Clear() // el cambio ocurre mientras la carga está en curso
	v, err := c.Load(context.Background(), "k", func(context.Context) (string, error) { return "nuevo", nil })
	if err != nil || v != "nuevo" {
		t.Fatalf("después del cambio se recibió %q (%v); debía ser el dato nuevo", v, err)
	}
	close(release)
	<-done
	if v, ok := c.Get("k"); !ok || v != "nuevo" {
		t.Fatalf("en caché quedó %q; la carga vieja no debía pisar el dato nuevo", v)
	}
}

// Con ttl 0 la caché no guarda nada y un error no se guarda nunca.
func TestLoadSinCacheYConError(t *testing.T) {
	var n int
	load := func(context.Context) (int, error) { n++; return n, nil }
	off := NewTTLCache[int](0)
	off.Load(context.Background(), "k", load)
	off.Load(context.Background(), "k", load)
	if n != 2 {
		t.Fatalf("con ttl 0 debía consultar la fuente cada vez: %d", n)
	}
	c := NewTTLCache[int](time.Minute)
	if _, err := c.Load(context.Background(), "k", func(context.Context) (int, error) { return 0, errors.New("falló") }); err == nil {
		t.Fatal("debía devolver el error")
	}
	if v, err := c.Load(context.Background(), "k", func(context.Context) (int, error) { return 7, nil }); err != nil || v != 7 {
		t.Fatalf("después de un error debía volver a cargar: %d %v", v, err)
	}
	// Un pánico en la carga se convierte en error: nadie queda esperando.
	if _, err := c.Load(context.Background(), "p", func(context.Context) (int, error) { panic("boom") }); err == nil {
		t.Fatal("un pánico debía volverse error")
	}
}

// La caché nunca crece sin límite, aunque le lleguen llaves siempre distintas.
func TestLaCacheEstaAcotada(t *testing.T) {
	c := NewTTLCache[int](time.Hour)
	for i := range maxCacheEntries * 3 {
		c.Set(string(rune('a'+i%26))+time.Duration(i).String(), i)
	}
	c.mu.Lock()
	n := len(c.items)
	c.mu.Unlock()
	if n > maxCacheEntries {
		t.Fatalf("la caché tiene %d entradas; el tope es %d", n, maxCacheEntries)
	}
	s := NewSnapshotCache(time.Hour)
	for i := range maxCacheEntries * 3 {
		s.Get(context.Background(), time.Duration(i).String(), func(context.Context) (Encoded, error) { return Encoded{}, nil })
	}
	if s.Len() > maxCacheEntries {
		t.Fatalf("la caché de informes tiene %d entradas; el tope es %d", s.Len(), maxCacheEntries)
	}
}

func snapshotBuilder(n *atomic.Int32, delay time.Duration) func(context.Context) (Encoded, error) {
	return func(context.Context) (Encoded, error) {
		v := n.Add(1)
		time.Sleep(delay)
		return Encode(map[string]int32{"version": v})
	}
}

// El informe no se calcula en cada clic: se calcula una vez, aunque lo pidan
// muchos a la vez, y después sale de memoria.
func TestSnapshotNoSeCalculaEnCadaClic(t *testing.T) {
	c := NewSnapshotCache(time.Minute)
	var builds atomic.Int32
	build := snapshotBuilder(&builds, 30*time.Millisecond)
	var wg sync.WaitGroup
	etags := make([]string, 40)
	for i := range etags {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e, err := c.Get(context.Background(), "hoy|todo", build)
			if err != nil {
				t.Errorf("Get: %v", err)
			}
			etags[i] = e.ETag
		}()
	}
	wg.Wait()
	for range 100 {
		c.Get(context.Background(), "hoy|todo", build)
	}
	if n := builds.Load(); n != 1 {
		t.Fatalf("el informe se calculó %d veces; debía ser 1", n)
	}
	for _, e := range etags {
		if e != etags[0] || e == "" {
			t.Fatalf("no todos recibieron la misma copia: %q y %q", e, etags[0])
		}
	}
	// Otro alcance es otra copia.
	other, _ := c.Get(context.Background(), "hoy|tigo", build)
	if other.ETag == etags[0] || builds.Load() != 2 {
		t.Fatalf("otro alcance debía calcular su propia copia")
	}
}

// Run recalcula en segundo plano los informes en uso: quien consulta recibe
// la copia nueva sin esperar el cálculo.
func TestSnapshotSeRefrescaEnSegundoPlano(t *testing.T) {
	c := NewSnapshotCache(60 * time.Millisecond)
	c.interval = 10 * time.Millisecond
	var builds atomic.Int32
	build := snapshotBuilder(&builds, 0)
	first, err := c.Get(context.Background(), "k", build)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)

	deadline := time.Now().Add(3 * time.Second)
	for builds.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if builds.Load() < 3 {
		t.Fatalf("Run no refrescó el informe: %d cálculos", builds.Load())
	}
	before := builds.Load()
	start := time.Now()
	latest, err := c.Get(context.Background(), "k", func(context.Context) (Encoded, error) {
		time.Sleep(time.Second) // si la consulta calculara, tardaría esto
		return Encoded{}, nil
	})
	if err != nil || time.Since(start) > 200*time.Millisecond {
		t.Fatalf("la consulta esperó un cálculo: %v %v", time.Since(start), err)
	}
	if latest.ETag == first.ETag {
		t.Fatalf("la copia en memoria no cambió tras %d refrescos", before)
	}
}

// Un informe que nadie consulta deja de recalcularse y sale de la memoria.
func TestSnapshotOlvidaLoQueNadieConsulta(t *testing.T) {
	c := NewSnapshotCache(20 * time.Millisecond)
	c.interval = 5 * time.Millisecond
	c.idle = 60 * time.Millisecond
	var builds atomic.Int32
	c.Get(context.Background(), "k", snapshotBuilder(&builds, 0))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)
	deadline := time.Now().Add(3 * time.Second)
	for c.Len() > 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if c.Len() != 0 {
		t.Fatal("el informe sin consultas siguió en memoria")
	}
	settled := builds.Load()
	time.Sleep(80 * time.Millisecond)
	if builds.Load() != settled {
		t.Fatalf("el informe siguió recalculándose sin que nadie lo consultara")
	}
}

// Si el refresco falla se sigue entregando la copia anterior un rato; cuando
// ya es demasiado vieja, la consulta recalcula y recibe el error.
func TestSnapshotConLaFuenteCaida(t *testing.T) {
	c := NewSnapshotCache(30 * time.Millisecond)
	c.interval = 10 * time.Millisecond
	ok, _ := Encode("bien")
	if _, err := c.Get(context.Background(), "k", func(context.Context) (Encoded, error) { return ok, nil }); err != nil {
		t.Fatal(err)
	}
	failing := func(context.Context) (Encoded, error) { return Encoded{}, errors.New("base caída") }
	if e, err := c.Get(context.Background(), "k", failing); err != nil || e.ETag != ok.ETag {
		t.Fatalf("con la copia vigente no debía recalcular: %v", err)
	}
	time.Sleep(c.maxAge() + 10*time.Millisecond)
	if _, err := c.Get(context.Background(), "k", failing); err == nil {
		t.Fatal("con la copia vencida y la fuente caída debía devolver el error")
	}
}

func TestETagY304(t *testing.T) {
	e, err := Encode(map[string]any{"a": 1, "html": "<script>"})
	if err != nil {
		t.Fatal(err)
	}
	other, _ := Encode(map[string]any{"a": 2})
	if e.ETag == other.ETag || e.ETag == "" {
		t.Fatalf("el ETag debe identificar el contenido: %q %q", e.ETag, other.ETag)
	}
	serve := func(method, inm string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/x", nil)
		if inm != "" {
			req.Header.Set("If-None-Match", inm)
		}
		rec := httptest.NewRecorder()
		WriteEncoded(rec, req, e, CacheNoStore)
		return rec
	}
	if rec := serve(http.MethodGet, ""); rec.Code != 200 || rec.Body.String() != string(e.Body) ||
		rec.Header().Get("ETag") != e.ETag || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("respuesta completa incorrecta: %d %v", rec.Code, rec.Header())
	}
	strong := e.ETag[2:] // sin W/: lo que devuelve un navegador o un borde que no lo conserva
	for _, inm := range []string{e.ETag, strong, `"otra", ` + e.ETag, "*"} {
		if rec := serve(http.MethodGet, inm); rec.Code != http.StatusNotModified || rec.Body.Len() != 0 {
			t.Errorf("If-None-Match %q debía responder 304 sin cuerpo: %d", inm, rec.Code)
		}
	}
	for _, inm := range []string{other.ETag, `"x"`, "W/"} {
		if rec := serve(http.MethodGet, inm); rec.Code != 200 {
			t.Errorf("If-None-Match %q debía responder 200: %d", inm, rec.Code)
		}
	}
	// Solo las lecturas se revalidan.
	if rec := serve(http.MethodPost, e.ETag); rec.Code != 200 {
		t.Errorf("un POST no se responde con 304: %d", rec.Code)
	}
}

// Las cabeceras de seguridad van en todas las respuestas, también en un error.
func TestCabecerasDeSeguridad(t *testing.T) {
	h := Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := r.Context().Deadline(); !ok {
			t.Error("la petición no tiene tiempo máximo")
		}
		Error(w, http.StatusTeapot, "x", "y")
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/x", nil))
	want := map[string]string{
		"X-Content-Type-Options":       "nosniff",
		"X-Frame-Options":              "DENY",
		"Referrer-Policy":              "no-referrer",
		"Content-Security-Policy":      "default-src 'none'; frame-ancestors 'none'",
		"Cross-Origin-Resource-Policy": "same-origin",
		"Cache-Control":                "no-store",
	}
	for k, v := range want {
		if got := rec.Header().Get(k); got != v {
			t.Errorf("%s = %q; se esperaba %q", k, got, v)
		}
	}
	for _, k := range SecurityHeaders {
		if rec.Header().Get(k) == "" {
			t.Errorf("falta %s", k)
		}
	}
}
