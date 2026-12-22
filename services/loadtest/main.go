// Command loadtest simula un día de operación contra la plataforma para medir
// si la infraestructura aguanta la carga esperada. Registra solicitudes de
// mentira: NO lo corras con la plataforma en operación. Úsalo contra un entorno
// local o de pruebas, y contra el despliegue real solo antes de abrirlo a la
// operación (o con la operación detenida), borrando después lo que dejó.
//
// Simula tres tipos de usuario, todos conectados a la vez:
//
//   - Asesores de tienda: registran solicitudes al ritmo total indicado en -rps.
//   - Asesores de call center: consultan la cola como lo hace la pantalla de
//     Gestión, toman la solicitud más antigua, la trabajan y la cierran.
//   - Supervisores: abren Informes cada minuto y hacen búsquedas.
//
// Los usuarios se crean antes con usuarios.sql, que muestra la contraseña de
// esa corrida, y se borran con limpiar.sql. Ver README.md en esta carpeta.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type options struct {
	urls     []string
	tienda   int
	call     int
	sup      int
	rps      float64
	duration time.Duration
	ramp     time.Duration
	think    time.Duration
	password string
}

type catalogItem struct {
	ID               int64   `json:"id"`
	Code             string  `json:"code"`
	ParentID         *int64  `json:"parent_id"`
	EstadoResultante *string `json:"estado_resultante"`
}

type profile struct {
	ID         int64  `json:"id"`
	Role       string `json:"role"`
	TiendaID   *int64 `json:"tienda_id"`
	RegionalID *int64 `json:"regional_id"`
}

// user es un usuario simulado con su propia sesión.
type user struct {
	username string
	client   *http.Client
	mu       sync.Mutex
	token    string
	profile  profile
}

type runner struct {
	opt      options
	stats    *stats
	next     atomic.Uint64 // reparto de peticiones entre las URL
	docSeq   atomic.Int64
	catalogs map[string][]catalogItem
	created  atomic.Int64
	closed   atomic.Int64
	// closedAtEnd son los cierres de closed que se hicieron todos a la vez al
	// acabarse el tiempo: no cuentan para el ritmo por hora.
	closedAtEnd atomic.Int64
}

func main() {
	var opt options
	var urls string
	flag.StringVar(&urls, "url", "http://localhost:8080", "dirección de la plataforma; varias separadas por coma se usan por turnos")
	flag.IntVar(&opt.tienda, "tienda", 80, "asesores de tienda conectados")
	flag.IntVar(&opt.call, "call", 100, "asesores de call center conectados")
	flag.IntVar(&opt.sup, "sup", 20, "supervisores conectados")
	flag.Float64Var(&opt.rps, "rps", 10, "solicitudes registradas por segundo, entre todos los asesores de tienda")
	flag.DurationVar(&opt.duration, "duration", 3*time.Minute, "duración de la prueba")
	flag.DurationVar(&opt.ramp, "ramp", time.Minute, "tiempo en el que van ingresando los usuarios")
	flag.DurationVar(&opt.think, "think", 6*time.Second, "tiempo promedio que un asesor de call tarda con cada solicitud")
	flag.StringVar(&opt.password, "password", os.Getenv("CARGA_PASSWORD"), "contraseña de los usuarios de carga: la que muestra usuarios.sql (o la variable CARGA_PASSWORD)")
	flag.Parse()
	if opt.password == "" {
		fmt.Fprintln(os.Stderr, "falta la contraseña de los usuarios de carga: ejecuta usuarios.sql y pásala con -password o en la variable CARGA_PASSWORD")
		os.Exit(2)
	}
	for _, u := range strings.Split(urls, ",") {
		if u = strings.TrimRight(strings.TrimSpace(u), "/"); u != "" {
			opt.urls = append(opt.urls, u)
		}
	}
	if len(opt.urls) == 0 {
		fmt.Fprintln(os.Stderr, "falta -url")
		os.Exit(2)
	}

	r := &runner{opt: opt, stats: newStats()}
	// Los documentos de cada corrida no se repiten con los de otra.
	r.docSeq.Store(1_000_000_000 + rand.Int64N(2_000_000_000))
	if !r.run() {
		os.Exit(1)
	}
}

func (r *runner) run() bool {
	transport := &http.Transport{
		MaxIdleConns:        2000,
		MaxIdleConnsPerHost: 1000,
		IdleConnTimeout:     90 * time.Second,
	}
	newUser := func(prefix string, i int) *user {
		jar, _ := cookiejar.New(nil)
		return &user{
			username: fmt.Sprintf("%s%05d", prefix, i),
			client:   &http.Client{Transport: transport, Jar: jar, Timeout: 30 * time.Second},
		}
	}
	var tienda, call, sup []*user
	for i := 1; i <= r.opt.tienda; i++ {
		tienda = append(tienda, newUser("77100", i))
	}
	for i := 1; i <= r.opt.call; i++ {
		call = append(call, newUser("77200", i))
	}
	for i := 1; i <= r.opt.sup; i++ {
		sup = append(sup, newUser("77300", i))
	}
	all := append(append(append([]*user{}, tienda...), call...), sup...)
	fmt.Printf("Prueba de carga: %d usuarios (%d tienda, %d call, %d supervisores), %g registros por segundo, %s\n",
		len(all), len(tienda), len(call), len(sup), r.opt.rps, r.opt.duration)

	// 1. Ingreso de todos los usuarios, repartido en el tiempo de rampa. El
	// primero va solo: si la contraseña está mal, la prueba para ahí en vez de
	// fallar con todos y dejar bloqueada la dirección por ingresos fallidos.
	if err := r.login(all[0]); err != nil {
		fmt.Fprintf(os.Stderr, "El primer usuario (%s) no pudo ingresar: %v\nRevisa la dirección, que ejecutaste usuarios.sql y que la contraseña es la que mostró.\n", all[0].username, err)
		return false
	}
	var wg sync.WaitGroup
	var loginFailed atomic.Int64
	for i, u := range all[1:] {
		wg.Add(1)
		go func() {
			defer wg.Done()
			time.Sleep(time.Duration(float64(r.opt.ramp) * float64(i+1) / float64(len(all))))
			if err := r.login(u); err != nil {
				if loginFailed.Add(1) <= 3 {
					fmt.Fprintf(os.Stderr, "ingreso de %s: %v\n", u.username, err)
				}
			}
		}()
	}
	wg.Wait()
	if n := loginFailed.Load(); n > 0 {
		fmt.Fprintf(os.Stderr, "%d usuarios no pudieron ingresar.\n", n)
		r.stats.print(0)
		return false
	}
	fmt.Printf("Ingresaron los %d usuarios.\n", len(all))

	var cat struct {
		Catalogs map[string][]catalogItem `json:"catalogs"`
	}
	if status, err := r.do(all[0], "GET /api/catalogs", http.MethodGet, "/api/catalogs", nil, &cat); err != nil || status != http.StatusOK {
		fmt.Fprintf(os.Stderr, "no se pudieron leer los catálogos: estado %d, %v\n", status, err)
		return false
	}
	r.catalogs = cat.Catalogs

	// 2. Operación simultánea durante la duración indicada.
	ctx, cancel := context.WithTimeout(context.Background(), r.opt.duration)
	defer cancel()
	start := time.Now()

	wg.Add(1)
	go func() {
		defer wg.Done()
		r.registerLoop(ctx, tienda, &wg)
	}()
	for _, u := range call {
		wg.Add(2)
		go func() { defer wg.Done(); r.callScreen(ctx, u) }()
		go func() { defer wg.Done(); r.callWork(ctx, u) }()
	}
	for _, u := range sup {
		wg.Add(1)
		go func() { defer wg.Done(); r.supervise(ctx, u) }()
	}
	wg.Wait()
	elapsed := time.Since(start)

	fmt.Printf("\nRegistradas: %d (%.1f por segundo). Cerradas por call: %d.\n",
		r.created.Load(), float64(r.created.Load())/elapsed.Seconds(), r.closed.Load())
	// El ritmo por hora permite comparar la corrida con la meta de la operación
	// (por ejemplo, 1.000 gestiones por hora). No cuenta los cierres que se
	// hacen todos juntos al terminar: inflarían el ritmo.
	perHour := func(n int64) float64 { return float64(n) / elapsed.Hours() }
	fmt.Printf("Ritmo de la prueba: %.0f registros por hora y %.0f gestiones por hora.\n",
		perHour(r.created.Load()), perHour(r.closed.Load()-r.closedAtEnd.Load()))
	return r.stats.print(elapsed)
}

// ---- Asesor de tienda -------------------------------------------------------

// registerLoop reparte los registros entre los asesores de tienda al ritmo
// pedido. Antes de guardar consulta si el cliente ya tiene una solicitud
// abierta, igual que el formulario.
func (r *runner) registerLoop(ctx context.Context, tienda []*user, wg *sync.WaitGroup) {
	if len(tienda) == 0 || r.opt.rps <= 0 {
		return
	}
	tick := time.NewTicker(time.Duration(float64(time.Second) / r.opt.rps))
	defer tick.Stop()
	for i := 0; ; i++ {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		u := tienda[i%len(tienda)]
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.register(u)
		}()
	}
}

func (r *runner) register(u *user) {
	doc := fmt.Sprintf("%d", r.docSeq.Add(1))
	tipo := r.pick("TIPO_DOCUMENTO", func(c catalogItem) bool { return c.Code == "CC" })
	if u.profile.TiendaID == nil || u.profile.RegionalID == nil {
		r.stats.add("POST /api/solicitudes", 0, 0)
		return
	}
	q := url.Values{"tipo_documento_id": {fmt.Sprint(tipo)}, "numero_documento": {doc}}
	r.do(u, "GET /api/solicitudes/abierta", http.MethodGet, "/api/solicitudes/abierta?"+q.Encode(), nil, nil)
	body := map[string]any{
		"regional_id":       *u.profile.RegionalID,
		"tienda_id":         *u.profile.TiendaID,
		"operacion_id":      r.pick("OPERACION", nil),
		"producto_id":       r.pick("PRODUCTO", nil),
		"nombre_cliente":    "Cliente Carga " + randomName(),
		"tipo_documento_id": tipo,
		"numero_documento":  doc,
		"numero_contacto_1": randomPhone(),
		"numero_contacto_2": "",
		"numero_qr":         randomPhone(),
		// Un motivo del catálogo que no pida texto adicional.
		"motivo_escalamiento_id": r.pick("MOTIVO_ESCALAMIENTO", func(c catalogItem) bool { return c.Code != "OTRO_MOTIVO" }),
	}
	if status, _ := r.do(u, "POST /api/solicitudes", http.MethodPost, "/api/solicitudes", body, nil); status == http.StatusCreated {
		r.created.Add(1)
	}
}

// ---- Asesor de call center --------------------------------------------------

// callScreen repite las consultas que hace sola la pantalla de Gestión: la cola
// cada 10 segundos, la gestión propia cada 30 y el resumen por agente cada 60.
func (r *runner) callScreen(ctx context.Context, u *user) {
	every(ctx, map[time.Duration]func(){
		10 * time.Second: func() { r.do(u, "GET /api/queue", http.MethodGet, "/api/queue", nil, nil) },
		30 * time.Second: func() { r.do(u, "GET /api/gestion/mine", http.MethodGet, "/api/gestion/mine", nil, nil) },
		60 * time.Second: func() {
			r.do(u, "GET /api/gestion/agents-summary", http.MethodGet, "/api/gestion/agents-summary", nil, nil)
		},
	})
}

// finalClose es el nombre con el que se miden los cierres que todos los
// asesores hacen a la vez al terminar la prueba.
const finalClose = "Cierre al terminar la prueba"

type detail struct {
	Solicitud struct {
		ID int64 `json:"id"`
	} `json:"solicitud"`
}

// callWork toma la solicitud más antigua, la trabaja y la cierra, una tras otra.
func (r *runner) callWork(ctx context.Context, u *user) {
	sleep(ctx, time.Duration(rand.Int64N(int64(5*time.Second))))
	for ctx.Err() == nil {
		var d detail
		status, _ := r.do(u, "POST /api/queue/take-next", http.MethodPost, "/api/queue/take-next", nil, &d)
		switch status {
		case http.StatusOK:
		case http.StatusConflict:
			// Ya tenía una en curso (de una corrida anterior): se termina esa.
			var mine struct {
				Actual *struct {
					ID int64 `json:"id"`
				} `json:"actual"`
			}
			r.do(u, "GET /api/gestion/mine", http.MethodGet, "/api/gestion/mine", nil, &mine)
			if mine.Actual == nil {
				sleep(ctx, 2*time.Second)
				continue
			}
			d.Solicitud.ID = mine.Actual.ID
		default:
			// Cola vacía (404) o un error: se espera un momento, como una persona.
			sleep(ctx, 2*time.Second+time.Duration(rand.Int64N(int64(2*time.Second))))
			continue
		}
		id := d.Solicitud.ID
		// Tiempo de la llamada con el cliente.
		sleep(ctx, r.opt.think/2+time.Duration(rand.Int64N(int64(r.opt.think))))
		closeName := "POST /api/gestion/{id}/close"
		if ctx.Err() != nil {
			// La prueba terminó: todos los asesores cierran a la vez lo que
			// tenían en curso, para no dejar solicitudes en gestión. Esa ráfaga
			// no es parte de la operación normal y se mide aparte.
			closeName = finalClose
		} else if rand.IntN(3) == 0 {
			r.do(u, "PATCH /api/gestion/{id}", http.MethodPatch, fmt.Sprintf("/api/gestion/%d", id),
				map[string]any{"observacion": "Avance de la prueba de carga"}, nil)
		}
		// Uno de cada cinco queda por retomar; el resto se cierra.
		wanted := "GESTIONADO"
		if rand.IntN(5) == 0 {
			wanted = "RETOMAR"
		}
		body := map[string]any{
			"resultado_id": r.pick("RESULTADO_GESTION", func(c catalogItem) bool {
				return c.EstadoResultante != nil && *c.EstadoResultante == wanted
			}),
			"motivo_id":   r.pick("MOTIVO_CANCELACION", nil),
			"observacion": "Gestion de la prueba de carga",
		}
		if status, _ := r.do(u, closeName, http.MethodPost, fmt.Sprintf("/api/gestion/%d/close", id), body, nil); status == http.StatusOK {
			r.closed.Add(1)
			if closeName == finalClose {
				r.closedAtEnd.Add(1)
			}
		}
	}
}

// ---- Supervisor -------------------------------------------------------------

// supervise abre Informes cada minuto y hace una búsqueda cada 15 segundos.
func (r *runner) supervise(ctx context.Context, u *user) {
	ranges := []string{"today", "today", "today", "7d", "30d"}
	every(ctx, map[time.Duration]func(){
		60 * time.Second: func() {
			r.do(u, "GET /api/reports/dashboard", http.MethodGet, "/api/reports/dashboard?range="+ranges[rand.IntN(len(ranges))], nil, nil)
		},
		15 * time.Second: func() {
			q := url.Values{}
			switch rand.IntN(3) {
			case 0:
				q.Set("q", "CLIENTE CARGA "+randomName())
				q.Set("by", "nombre")
			case 1:
				q.Set("q", fmt.Sprint(r.docSeq.Load()-rand.Int64N(50)))
				q.Set("by", "documento")
			default:
				q.Set("q", randomPhone())
				q.Set("by", "telefono")
			}
			r.do(u, "GET /api/search", http.MethodGet, "/api/search?"+q.Encode(), nil, nil)
		},
	})
}

// ---- Sesión y peticiones ----------------------------------------------------

// loginWait es la medición de los ingresos a los que la plataforma pidió
// esperar: no son fallos, es el turno de ingreso o el límite por dirección IP
// haciendo su trabajo. La prueba espera y vuelve a intentar, como una persona.
const loginWait = "Ingreso: espera y reintenta"

func (r *runner) login(u *user) error {
	var out struct {
		AccessToken string  `json:"access_token"`
		User        profile `json:"user"`
	}
	body := map[string]any{"username": u.username, "password": r.opt.password}
	for attempt := 1; ; attempt++ {
		var fail struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		status, retryAfter, err := r.send(u, "POST /api/auth/login", http.MethodPost, "/api/auth/login", body, &out, &fail)
		if err != nil {
			return err
		}
		switch {
		case status == http.StatusOK:
			u.mu.Lock()
			u.token, u.profile = out.AccessToken, out.User
			u.mu.Unlock()
			return nil
		case fail.Error.Code == "bot_check_failed":
			return errors.New("el ingreso pide la verificación anti-bot (Turnstile) y la prueba no puede resolverla: corre la prueba antes de activarla")
		case fail.Error.Code == "too_many_failures":
			return fmt.Errorf("la plataforma bloqueó esta dirección por ingresos fallidos (%s): revisa la contraseña y espera a que pase el bloqueo", fail.Error.Message)
		case (status == http.StatusTooManyRequests || status == http.StatusServiceUnavailable) && attempt < 8:
			// Ya se contó como petición; se reclasifica para no darla por fallo.
			r.stats.move("POST /api/auth/login", loginWait, status)
			wait := 5 * time.Second
			if status == http.StatusTooManyRequests {
				wait = 20 * time.Second // el límite por dirección IP es por minuto
			}
			if retryAfter > 0 && retryAfter < time.Minute {
				wait = retryAfter
			}
			time.Sleep(wait + time.Duration(rand.Int64N(int64(2*time.Second))))
		default:
			return fmt.Errorf("estado %d %s %s", status, fail.Error.Code, fail.Error.Message)
		}
	}
}

// refresh renueva el token con la cookie de sesión, como hace el navegador.
func (r *runner) refresh(u *user) bool {
	var out struct {
		AccessToken string `json:"access_token"`
	}
	status, _, _ := r.send(u, "POST /api/auth/refresh", http.MethodPost, "/api/auth/refresh", nil, &out, nil)
	if status != http.StatusOK || out.AccessToken == "" {
		return false
	}
	u.mu.Lock()
	u.token = out.AccessToken
	u.mu.Unlock()
	return true
}

// tokenExpired es la medición de las peticiones que encontraron el token de
// acceso vencido (dura 10 minutos). No son fallos: la prueba renueva la sesión
// con la cookie y repite la petición, igual que el navegador, sin que el
// usuario lo note. Solo aparecen en pruebas de más de 10 minutos.
const tokenExpired = "Token vencido: renueva y repite"

// do envía una petición y la mide. Si el token venció, lo renueva y repite.
func (r *runner) do(u *user, name, method, path string, body, out any) (int, error) {
	status, _, err := r.send(u, name, method, path, body, out, nil)
	if status == http.StatusUnauthorized && !strings.HasPrefix(path, "/api/auth/") && r.refresh(u) {
		// Ya se contó como petición; se reclasifica para no darla por fallo.
		r.stats.move(name, tokenExpired, status)
		status, _, err = r.send(u, name, method, path, body, out, nil)
	}
	return status, err
}

// send envía una petición y la mide. Llena out si la respuesta fue exitosa y
// fail si no lo fue. Devuelve también la espera que pidió el servidor en la
// cabecera Retry-After, si la envió.
func (r *runner) send(u *user, name, method, path string, body, out, fail any) (int, time.Duration, error) {
	base := r.opt.urls[int(r.next.Add(1))%len(r.opt.urls)]
	var reader io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, base+path, reader)
	if err != nil {
		return 0, 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("X-TT-Client", "web")
	u.mu.Lock()
	token := u.token
	u.mu.Unlock()
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	start := time.Now()
	res, err := u.client.Do(req)
	if err != nil {
		r.stats.add(name, time.Since(start), 0)
		return 0, 0, err
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	r.stats.add(name, time.Since(start), res.StatusCode)
	if out != nil && res.StatusCode < 300 {
		_ = json.Unmarshal(data, out)
	}
	if fail != nil && res.StatusCode >= 300 {
		_ = json.Unmarshal(data, fail)
	}
	var retryAfter time.Duration
	if secs, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil && secs > 0 {
		retryAfter = time.Duration(secs) * time.Second
	}
	return res.StatusCode, retryAfter, nil
}

// pick elige al azar un valor activo de un catálogo.
func (r *runner) pick(catalog string, ok func(catalogItem) bool) int64 {
	var ids []int64
	for _, c := range r.catalogs[catalog] {
		if ok == nil || ok(c) {
			ids = append(ids, c.ID)
		}
	}
	if len(ids) == 0 {
		return 0
	}
	return ids[rand.IntN(len(ids))]
}

// every ejecuta cada función con su intervalo, con un desfase inicial al azar
// para que los usuarios no consulten todos en el mismo instante.
func every(ctx context.Context, tasks map[time.Duration]func()) {
	var wg sync.WaitGroup
	for interval, fn := range tasks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if !sleep(ctx, time.Duration(rand.Int64N(int64(interval)))) {
				return
			}
			t := time.NewTicker(interval)
			defer t.Stop()
			for {
				fn()
				select {
				case <-ctx.Done():
					return
				case <-t.C:
				}
			}
		}()
	}
	wg.Wait()
}

func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

func randomPhone() string { return fmt.Sprintf("3%09d", rand.Int64N(1_000_000_000)) }

func randomName() string {
	const letters = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	b := make([]byte, 6)
	for i := range b {
		b[i] = letters[rand.IntN(len(letters))]
	}
	return string(b)
}

// ---- Resultados -------------------------------------------------------------

type series struct {
	durations []time.Duration
	status    map[int]int
}

type stats struct {
	mu     sync.Mutex
	series map[string]*series
}

func newStats() *stats { return &stats{series: map[string]*series{}} }

// add registra una petición. El estado 0 es un fallo de conexión.
func (s *stats) add(name string, d time.Duration, status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	se := s.series[name]
	if se == nil {
		se = &series{status: map[int]int{}}
		s.series[name] = se
	}
	se.durations = append(se.durations, d)
	se.status[status]++
}

// move pasa la última medición de una petición a otra fila de la tabla. Sirve
// para separar los ingresos a los que la plataforma pidió esperar.
func (s *stats) move(from, to string, status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	src := s.series[from]
	if src == nil || len(src.durations) == 0 || src.status[status] == 0 {
		return
	}
	// Las mediciones se guardan sin su estado: se mueve una cualquiera, la
	// última, que es de una respuesta rápida de "espera" en casi todos los casos.
	d := src.durations[len(src.durations)-1]
	src.durations = src.durations[:len(src.durations)-1]
	if src.status[status]--; src.status[status] == 0 {
		delete(src.status, status)
	}
	if len(src.durations) == 0 {
		delete(s.series, from)
	}
	dst := s.series[to]
	if dst == nil {
		dst = &series{status: map[int]int{}}
		s.series[to] = dst
	}
	dst.durations = append(dst.durations, d)
	dst.status[status]++
}

// expected dice si un estado es parte normal de la operación: cola vacía al
// pedir la siguiente (404), alguien tomó antes la solicitud (409) y similares.
func expected(name string, status int) bool {
	if status >= 200 && status < 300 {
		return true
	}
	switch name {
	case loginWait:
		return status == http.StatusTooManyRequests || status == http.StatusServiceUnavailable
	case tokenExpired:
		return status == http.StatusUnauthorized
	case "POST /api/queue/take-next":
		return status == http.StatusNotFound || status == http.StatusConflict
	case "POST /api/gestion/{id}/close", "PATCH /api/gestion/{id}", finalClose:
		return status == http.StatusConflict
	}
	return false
}

// print muestra la tabla de resultados y devuelve true si la prueba pasó: sin
// fallos de conexión ni errores del servidor, y sin respuestas inesperadas.
func (s *stats) print(elapsed time.Duration) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	names := make([]string, 0, len(s.series))
	for n := range s.series {
		names = append(names, n)
	}
	sort.Strings(names)

	var total, failed int
	fmt.Printf("\n%-34s %8s %8s %8s %8s %8s  %s\n", "Petición", "Cantidad", "p50 ms", "p95 ms", "p99 ms", "máx ms", "Respuestas")
	for _, n := range names {
		se := s.series[n]
		sort.Slice(se.durations, func(i, j int) bool { return se.durations[i] < se.durations[j] })
		pct := func(p float64) int64 {
			return se.durations[min(len(se.durations)-1, int(p*float64(len(se.durations))))].Milliseconds()
		}
		codes := make([]int, 0, len(se.status))
		for c := range se.status {
			codes = append(codes, c)
		}
		sort.Ints(codes)
		var parts []string
		for _, c := range codes {
			label := fmt.Sprint(c)
			if c == 0 {
				label = "sin conexión"
			}
			parts = append(parts, fmt.Sprintf("%s: %d", label, se.status[c]))
			total += se.status[c]
			if !expected(n, c) {
				failed += se.status[c]
			}
		}
		fmt.Printf("%-34s %8d %8d %8d %8d %8d  %s\n", n, len(se.durations), pct(0.50), pct(0.95), pct(0.99),
			se.durations[len(se.durations)-1].Milliseconds(), strings.Join(parts, ", "))
	}
	if elapsed > 0 {
		fmt.Printf("\nTotal: %d peticiones en %s (%.0f por segundo).\n", total, elapsed.Round(time.Second), float64(total)/elapsed.Seconds())
	}
	if failed > 0 {
		fmt.Printf("RESULTADO: FALLÓ. %d peticiones con error o respuesta inesperada (%.2f %%).\n", failed, 100*float64(failed)/float64(total))
		return false
	}
	fmt.Println("RESULTADO: PASÓ. Ninguna petición falló.")
	return true
}
