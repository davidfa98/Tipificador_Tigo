package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/dbschema"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/pii"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/ratelimit"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/scope"
)

// Pruebas de integración de la cola. Requieren una base con el esquema y los
// catálogos cargados:
//
//	TEST_DATABASE_URL=postgres://... go test ./leads-queue-service/
//
// Sin la variable se omiten. Crean sus propios datos y los borran al terminar.
func testApp(t *testing.T) (*app, context.Context) {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL no definida")
	}
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 20
	cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeExec
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	// La base de pruebas puede venir de una versión anterior del esquema.
	if pending := dbschema.Apply(ctx, pool, schemaSteps(), 2*schemaCleanupAfter); len(pending) > 0 {
		t.Fatalf("la base de pruebas no quedó con el esquema actual: falta %q", pending[0].Name)
	}
	cipher, err := pii.New(testKey)
	if err != nil {
		t.Fatal(err)
	}
	return &app{
		pool: pool, cipher: cipher, loc: time.UTC, abandonAfter: 30 * time.Minute, returnSkip: 30 * time.Minute,
		summaryCache: httpx.NewTTLCache[httpx.Encoded](time.Second),
		queueCache:   httpx.NewTTLCache[httpx.Encoded](time.Second), queueMaxItems: 50,
		formLimiter: ratelimit.New(1000, time.Minute), lookupLimiter: ratelimit.New(1000, time.Minute),
	}, ctx
}

// testKey es una llave de 32 bytes en base64 solo para las pruebas.
const testKey = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="

// todas es el alcance sin límite (el del Administrador): las pruebas de la
// mecánica de la cola no dependen de la entidad.
var todas = scope.Filter{}

type fixture struct {
	agents []int64
	leads  []int64 // en orden FIFO (más antigua primero)
}

// seed crea asesores y solicitudes pendientes con created_at muy antiguo, para
// que queden al frente de la cola sin importar qué más haya en la base. Las
// solicitudes se insertan en claro y sin huella, como las que existían antes
// del cifrado: la cola debe seguir funcionando con ellas.
func seed(t *testing.T, a *app, ctx context.Context, nAgents, nLeads int) fixture {
	t.Helper()
	// El usuario de ingreso es una cédula: solo dígitos.
	tag := time.Now().UnixNano() % 1_000_000_000
	var f fixture
	for i := 0; i < nAgents; i++ {
		var id int64
		if err := a.pool.QueryRow(ctx, `
			INSERT INTO users (username, password_hash, full_name, role, entidad_call_id)
			VALUES ($1, 'x', 'Agente De Prueba', 'ASESOR_CALL',
			        (SELECT id FROM catalog_items WHERE catalog_type = 'ENTIDAD' AND alcance_general ORDER BY id LIMIT 1))
			RETURNING id`,
			fmt.Sprintf("%09d%02d", tag, i)).Scan(&id); err != nil {
			t.Fatal(err)
		}
		f.agents = append(f.agents, id)
	}
	base := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < nLeads; i++ {
		var id int64
		if err := a.pool.QueryRow(ctx, `
			INSERT INTO solicitudes_cancelacion (
				regional_id, tienda_id, operacion_id, producto_id, nombre_cliente, tipo_documento_id,
				numero_documento, numero_contacto_1, numero_qr, created_by_user_id, created_at)
			SELECT t.parent_id, t.id,
			       (SELECT id FROM catalog_items WHERE catalog_type = 'OPERACION' ORDER BY id LIMIT 1),
			       (SELECT id FROM catalog_items WHERE catalog_type = 'PRODUCTO' ORDER BY id LIMIT 1),
			       'CLIENTE DE PRUEBA',
			       (SELECT id FROM catalog_items WHERE catalog_type = 'TIPO_DOCUMENTO' ORDER BY id LIMIT 1),
			       $1, '3000000000', '3000000000', $2::bigint, $3::timestamptz
			  FROM catalog_items t WHERE t.catalog_type = 'TIENDA' AND t.parent_id IS NOT NULL ORDER BY t.id LIMIT 1
			RETURNING id`,
			fmt.Sprintf("IT%d%04d", time.Now().UnixNano()%1_000_000_000, i), f.agents[0],
			base.Add(time.Duration(i)*time.Second)).Scan(&id); err != nil {
			t.Fatal(err)
		}
		f.leads = append(f.leads, id)
	}
	t.Cleanup(func() {
		_, _ = a.pool.Exec(ctx, `DELETE FROM solicitudes_cancelacion WHERE id = ANY($1::bigint[])`, f.leads)
		_, _ = a.pool.Exec(ctx, `DELETE FROM users WHERE id = ANY($1::bigint[])`, f.agents)
	})
	return f
}

// Veinte asesores piden a la vez la siguiente solicitud: nadie recibe una
// repetida y entre todos se llevan exactamente las más antiguas.
func TestTakeNextIsAtomicAndFIFO(t *testing.T) {
	a, ctx := testApp(t)
	const agents, leads = 20, 30
	f := seed(t, a, ctx, agents, leads)

	got := make([]int64, agents)
	errs := make([]error, agents)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range f.agents {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			got[i], errs[i] = a.takeNext(ctx, f.agents[i], todas)
		}()
	}
	close(start)
	wg.Wait()

	seen := map[int64]bool{}
	for i, id := range got {
		if errs[i] != nil {
			t.Fatalf("agente %d: %v", i, errs[i])
		}
		if seen[id] {
			t.Fatalf("la solicitud %d se asignó a dos asesores", id)
		}
		seen[id] = true
	}
	sort.Slice(got, func(i, j int) bool { return got[i] < got[j] })
	for i, id := range got {
		if id != f.leads[i] {
			t.Fatalf("no se respetó FIFO: tomadas %v, las más antiguas eran %v", got, f.leads[:agents])
		}
	}

	// Un asesor con gestión en curso no puede tomar otra.
	if _, err := a.takeNext(ctx, f.agents[0], todas); !isOneActiveViolation(err) {
		t.Fatalf("se esperaba bloqueo por gestión en curso, se obtuvo: %v", err)
	}
}

// Una solicitud abandonada vuelve a PENDIENTE sin asesor y recupera su lugar.
func TestReleaseAbandonedReturnsToQueue(t *testing.T) {
	a, ctx := testApp(t)
	f := seed(t, a, ctx, 2, 2)

	first, err := a.takeNext(ctx, f.agents[0], todas)
	if err != nil || first != f.leads[0] {
		t.Fatalf("toma inicial: id=%d err=%v", first, err)
	}
	// Con actividad reciente no se libera.
	if _, err := a.releaseAbandoned(ctx); err != nil {
		t.Fatal(err)
	}
	var estado string
	if err := a.pool.QueryRow(ctx, `SELECT estado_gestion FROM solicitudes_cancelacion WHERE id = $1::bigint`, first).Scan(&estado); err != nil || estado != "EN_GESTION" {
		t.Fatalf("no debía liberarse: estado=%s err=%v", estado, err)
	}
	// Se simula inactividad superior al límite.
	if _, err := a.pool.Exec(ctx, `UPDATE solicitudes_cancelacion SET last_activity_at = now() - interval '31 minutes' WHERE id = $1::bigint`, first); err != nil {
		t.Fatal(err)
	}
	if _, err := a.releaseAbandoned(ctx); err != nil {
		t.Fatal(err)
	}
	var agent *int64
	if err := a.pool.QueryRow(ctx, `SELECT estado_gestion, assigned_agent_id FROM solicitudes_cancelacion WHERE id = $1::bigint`, first).Scan(&estado, &agent); err != nil {
		t.Fatal(err)
	}
	if estado != "PENDIENTE" || agent != nil {
		t.Fatalf("debía volver a PENDIENTE sin asesor: estado=%s agente=%v", estado, agent)
	}
	var liberaciones int
	if err := a.pool.QueryRow(ctx, `SELECT count(*) FROM gestion_historial WHERE solicitud_id = $1::bigint AND accion = 'LIBERACION_AUTOMATICA' AND agent_id = $2::bigint`, first, f.agents[0]).Scan(&liberaciones); err != nil || liberaciones != 1 {
		t.Fatalf("falta el registro de liberación: n=%d err=%v", liberaciones, err)
	}
	// Otro asesor la recibe de primera: conservó su posición original.
	again, err := a.takeNext(ctx, f.agents[1], todas)
	if err != nil || again != first {
		t.Fatalf("la liberada debía salir primero: id=%d err=%v", again, err)
	}
	// El primer asesor quedó libre y recibe la siguiente.
	next, err := a.takeNext(ctx, f.agents[0], todas)
	if err != nil || next != f.leads[1] {
		t.Fatalf("siguiente toma: id=%d err=%v", next, err)
	}
	if _, err := a.takeNext(ctx, f.agents[0], todas); !isOneActiveViolation(err) && !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("error inesperado: %v", err)
	}
}

// Devolver una gestión la deja de inmediato en la cola, en su lugar original y
// sin asesor. Quien la devolvió recibe otra en la toma automática y la devuelta
// le llega a otro asesor.
func TestReturnToQueue(t *testing.T) {
	a, ctx := testApp(t)
	f := seed(t, a, ctx, 2, 2)

	first, err := a.takeNext(ctx, f.agents[0], todas)
	if err != nil || first != f.leads[0] {
		t.Fatalf("toma inicial: id=%d err=%v", first, err)
	}
	// Otro asesor no puede devolver una gestión ajena.
	if _, err := a.returnToQueue(ctx, f.agents[1], first, "no es mía"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("se esperaba rechazo por gestión ajena, se obtuvo: %v", err)
	}
	destino, err := a.returnToQueue(ctx, f.agents[0], first, "El cliente pide que lo llame otro asesor")
	if err != nil || destino != "PENDIENTE" {
		t.Fatalf("devolución: destino=%s err=%v", destino, err)
	}
	var estado string
	var agent *int64
	if err := a.pool.QueryRow(ctx, `SELECT estado_gestion, assigned_agent_id FROM solicitudes_cancelacion WHERE id = $1::bigint`, first).Scan(&estado, &agent); err != nil {
		t.Fatal(err)
	}
	if estado != "PENDIENTE" || agent != nil {
		t.Fatalf("debía volver a PENDIENTE sin asesor: estado=%s agente=%v", estado, agent)
	}
	var devoluciones int
	if err := a.pool.QueryRow(ctx, `SELECT count(*) FROM gestion_historial WHERE solicitud_id = $1::bigint AND accion = 'DEVOLUCION' AND agent_id = $2::bigint AND observacion <> ''`, first, f.agents[0]).Scan(&devoluciones); err != nil || devoluciones != 1 {
		t.Fatalf("falta el registro de la devolución: n=%d err=%v", devoluciones, err)
	}
	// Ya no está en gestión: no se puede devolver dos veces.
	if _, err := a.returnToQueue(ctx, f.agents[0], first, "otra vez"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("se esperaba rechazo por no estar en gestión, se obtuvo: %v", err)
	}
	// Quien la devolvió queda libre y recibe la siguiente, no la misma.
	next, err := a.takeNext(ctx, f.agents[0], todas)
	if err != nil || next != f.leads[1] {
		t.Fatalf("debía recibir otra solicitud: id=%d (devuelta %d) err=%v", next, first, err)
	}
	// La devuelta conservó su lugar: a otro asesor le sale de primera.
	other, err := a.takeNext(ctx, f.agents[1], todas)
	if err != nil || other != first {
		t.Fatalf("la devuelta debía salirle primero a otro asesor: id=%d err=%v", other, err)
	}
}

// Una solicitud retomada que se devuelve vuelve a RETOMAR con el mismo asesor.
func TestReturnRetomadaKeepsAgent(t *testing.T) {
	a, ctx := testApp(t)
	f := seed(t, a, ctx, 1, 1)
	if _, err := a.pool.Exec(ctx, `
		UPDATE solicitudes_cancelacion
		   SET estado_gestion = 'EN_GESTION', prev_estado = 'RETOMAR', assigned_agent_id = $2::bigint,
		       assigned_at = now(), last_activity_at = now()
		 WHERE id = $1::bigint`, f.leads[0], f.agents[0]); err != nil {
		t.Fatal(err)
	}
	destino, err := a.returnToQueue(ctx, f.agents[0], f.leads[0], "La dejo para más tarde")
	if err != nil || destino != "RETOMAR" {
		t.Fatalf("devolución de retomada: destino=%s err=%v", destino, err)
	}
	var agent *int64
	if err := a.pool.QueryRow(ctx, `SELECT assigned_agent_id FROM solicitudes_cancelacion WHERE id = $1::bigint`, f.leads[0]).Scan(&agent); err != nil {
		t.Fatal(err)
	}
	if agent == nil || *agent != f.agents[0] {
		t.Fatalf("debía seguir a nombre del mismo asesor: %v", agent)
	}
}

// explainIn devuelve el plan que elige la base para una consulta, dentro de la
// transacción dada.
func explainIn(t *testing.T, ctx context.Context, tx pgx.Tx, sql string, args ...any) string {
	t.Helper()
	rows, err := tx.Query(ctx, "EXPLAIN "+sql, args...)
	if err != nil {
		t.Fatalf("%v\n%s", err, sql)
	}
	defer rows.Close()
	var plan strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(line + "\n")
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return plan.String()
}

// Los filtros por entidad y por regional no degradan la cola FIFO. Con un
// volumen realista (decenas de miles de solicitudes cerradas y unos cientos
// abiertas), la siguiente pendiente sale directamente de un índice ya ordenado
// por antigüedad, con entidad o sin ella, sin ordenar ni recorrer la tabla; y
// ningún filtro de búsqueda o de informes por entidad o por regional recorre
// la tabla completa. Todo ocurre en una transacción que se descarta: no queda
// nada en la base.
func TestLaColaYLosFiltrosPorAlcanceUsanIndices(t *testing.T) {
	a, ctx := testApp(t)
	f := seed(t, a, ctx, 1, 1)
	tx, err := a.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Dos entidades, varias regionales, 40.000 cerradas a lo largo de un año y
	// 400 abiertas recientes, copiadas de una solicitud válida.
	//
	// Las regionales se leen con FOR KEY SHARE: las pruebas de otros servicios
	// corren al mismo tiempo sobre la misma base y crean y borran regionales
	// propias. Sin ese bloqueo, una de ellas podía desaparecer entre esta
	// lectura y la carga de abajo, que fallaba por la llave foránea. Así, quien
	// la quiera borrar espera a que esta transacción termine.
	var tigo, coltel int64
	var regionales []int64
	if err := tx.QueryRow(ctx, `
		SELECT (SELECT id FROM catalog_items WHERE catalog_type = 'OPERACION' AND code = 'TIGO'),
		       (SELECT id FROM catalog_items WHERE catalog_type = 'OPERACION' AND code = 'COLTEL'),
		       (SELECT array_agg(r.id ORDER BY r.id)
		          FROM (SELECT id FROM catalog_items
		                 WHERE catalog_type = 'REGIONAL' AND is_active FOR KEY SHARE) r)`).
		Scan(&tigo, &coltel, &regionales); err != nil || len(regionales) < 2 {
		t.Fatalf("se necesitan las operaciones TIGO y COLTEL y dos regionales: %v %v", regionales, err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO solicitudes_cancelacion (
			regional_id, tienda_id, operacion_id, producto_id, nombre_cliente, tipo_documento_id,
			numero_documento, numero_documento_hash, numero_contacto_1, numero_qr, created_by_user_id,
			estado_gestion, managed_at, created_at)
		SELECT ($2::bigint[])[1 + n % array_length($2::bigint[], 1)], s.tienda_id,
		       CASE WHEN n % 2 = 0 THEN $3::bigint ELSE $4::bigint END, s.producto_id, s.nombre_cliente,
		       s.tipo_documento_id, 'PLAN' || n, 'plan-' || n, s.numero_contacto_1, s.numero_qr, s.created_by_user_id,
		       CASE WHEN n <= 40000 THEN 'GESTIONADO' WHEN n % 10 = 0 THEN 'RETOMAR' ELSE 'PENDIENTE' END,
		       CASE WHEN n <= 40000 THEN now() - make_interval(mins => (40400 - n) * 13) END,
		       now() - make_interval(mins => (40400 - n) * 13)
		  FROM solicitudes_cancelacion s, generate_series(1, 40400) AS n
		 WHERE s.id = $1::bigint`, f.leads[0], regionales, tigo, coltel); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `ANALYZE solicitudes_cancelacion`); err != nil {
		t.Fatal(err)
	}

	// indexed exige que la consulta no recorra la tabla completa.
	indexed := func(what, plan string) {
		t.Helper()
		if strings.Contains(plan, "Seq Scan on solicitudes_cancelacion") {
			t.Errorf("%s no debía recorrer toda la tabla:\n%s", what, plan)
		}
	}
	// uses exige, además, que la resuelva uno de esos índices.
	uses := func(what, plan string, indexes ...string) {
		t.Helper()
		indexed(what, plan)
		for _, index := range indexes {
			if strings.Contains(plan, "Scan using "+index+" on") {
				return
			}
		}
		t.Errorf("%s debía resolverse con el índice %s:\n%s", what, strings.Join(indexes, " o "), plan)
	}
	// ordered exige que no haya que ordenar: el índice ya entrega el orden.
	ordered := func(what, plan string) {
		t.Helper()
		if strings.Contains(plan, "Sort") {
			t.Errorf("%s no debía ordenar: el índice ya entrega la cola por antigüedad:\n%s", what, plan)
		}
	}

	// La cola FIFO: la siguiente pendiente, con entidad y sin ella. Es la
	// consulta real de la toma automática.
	// Con entidad la resuelve el índice de pendientes (parcial y ordenado por
	// entidad y antigüedad) o, si la base lo prefiere, el general de la cola
	// por entidad: los dos entregan el mismo orden.
	porEntidad := []string{"solicitudes_pendientes_idx", "solicitudes_cola_entidad_idx"}
	for name, c := range map[string]struct {
		f       scope.Filter
		indexes []string
	}{
		"la toma automática de un asesor de Tigo":   {scope.Filter{OperacionID: &tigo}, porEntidad},
		"la toma automática de un asesor de Coltel": {scope.Filter{OperacionID: &coltel}, porEntidad},
		"la toma automática sin límite de entidad":  {scope.Filter{}, []string{"solicitudes_cola_fifo_idx"}},
	} {
		sql, args := nextPendingSQL(c.f, "", 1)
		plan := explainIn(t, ctx, tx, sql, args...)
		uses(name, plan, c.indexes...)
		ordered(name, plan)
	}
	// La página de la cola que ve el asesor (las pendientes más antiguas): con
	// pocas pendientes la base puede preferir ordenarlas, pero nunca recorre
	// la tabla; parte siempre de un índice de la cola.
	for name, f := range map[string]scope.Filter{
		"la cola de un asesor de Tigo": {OperacionID: &tigo}, "la cola sin límite de entidad": {},
	} {
		where, args := f.Where("s", 2)
		indexed(name, explainIn(t, ctx, tx, `SELECT s.id FROM solicitudes_cancelacion s
			 WHERE s.estado_gestion = 'PENDIENTE'`+where+` ORDER BY s.created_at ASC, s.id ASC LIMIT $1::int`,
			append([]any{50}, args...)...))
	}

	// Informes: la pendiente más antigua de una entidad y de una regional
	// salen del índice, sin tocar la tabla.
	plan := explainIn(t, ctx, tx, `SELECT min(created_at) FROM solicitudes_cancelacion
		 WHERE estado_gestion = 'PENDIENTE' AND operacion_id = $1::bigint`, tigo)
	uses("la pendiente más antigua de una entidad", plan, porEntidad...)
	plan = explainIn(t, ctx, tx, `SELECT min(created_at) FROM solicitudes_cancelacion
		 WHERE estado_gestion = 'PENDIENTE' AND regional_id = $1::bigint`, regionales[0])
	uses("la pendiente más antigua de una regional", plan, "solicitudes_abiertas_regional_idx")

	// Contar la cola de una entidad, que es lo que la pantalla de Gestión pide
	// una y otra vez, nunca recorre la tabla, tampoco con el límite por entidad
	// de Call Center de un aliado. Con estas pocas filas la base puede elegir
	// cualquier índice de la cola; con volumen usa el de pendientes, que se
	// resuelve sin visitar la tabla (ver el informe).
	aliado := int64(1)
	for name, f := range map[string]scope.Filter{
		"contar la cola de una entidad":             {OperacionID: &tigo},
		"contar la cola de un aliado en su entidad": {OperacionID: &tigo, EntidadCallID: &aliado},
	} {
		where, args := f.Where("s", 1)
		plan := explainIn(t, ctx, tx,
			`SELECT count(*) FROM solicitudes_cancelacion s WHERE s.estado_gestion = 'PENDIENTE'`+where, args...)
		indexed(name, plan)
	}

	// El resto de filtros por alcance de informes y búsqueda: lo abierto y lo
	// creado o gestionado en el periodo, por entidad y por regional. Ninguno
	// recorre la tabla.
	desde := time.Now().Add(-30 * 24 * time.Hour)
	for name, column := range map[string]struct {
		column string
		id     int64
	}{"una entidad": {"operacion_id", coltel}, "una regional": {"regional_id", regionales[1]}} {
		for what, sql := range map[string]string{
			"lo abierto de ":           `SELECT estado_gestion, count(*) FROM solicitudes_cancelacion WHERE estado_gestion IN ('PENDIENTE', 'EN_GESTION', 'RETOMAR') AND %s = $1::bigint GROUP BY estado_gestion`,
			"lo pendiente de ":         `SELECT count(*) FROM solicitudes_cancelacion WHERE estado_gestion = 'PENDIENTE' AND %s = $1::bigint`,
			"lo más reciente de ":      `SELECT id FROM solicitudes_cancelacion WHERE %s = $1::bigint ORDER BY created_at DESC, id DESC LIMIT 50`,
			"lo creado en el mes en ":  `SELECT count(*) FROM solicitudes_cancelacion WHERE %s = $1::bigint AND created_at >= $2::timestamptz`,
			"lo cerrado en el mes en ": `SELECT count(*) FROM solicitudes_cancelacion WHERE %s = $1::bigint AND managed_at >= $2::timestamptz`,
		} {
			args := []any{column.id}
			if strings.Contains(sql, "$2") {
				args = append(args, desde)
			}
			indexed(what+name, explainIn(t, ctx, tx, fmt.Sprintf(sql, column.column), args...))
		}
	}
}
