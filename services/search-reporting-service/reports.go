package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
	scopes "github.com/davidfa98/Tipificador_Tigo/services/shared/scope"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/sla"
)

type overview struct {
	Pendientes          int64      `json:"pendientes"`
	EnGestion           int64      `json:"en_gestion"`
	PorRetomar          int64      `json:"por_retomar"`
	PendienteMasAntigua *time.Time `json:"pendiente_mas_antigua"`
	CreadasEnRango      int64      `json:"creadas_en_rango"`
	GestionadasEnRango  int64      `json:"gestionadas_en_rango"`
	PromedioCierreSegs  *float64   `json:"promedio_cierre_segundos"`
}

// periodStats son los tiempos y el nivel de servicio de un periodo. Se
// calculan para el periodo pedido y para el anterior de igual duración, y así
// el tablero muestra la variación (hoy contra ayer a la misma hora).
type periodStats struct {
	// Radicadas: solicitudes creadas en el periodo.
	Radicadas int64 `json:"radicadas"`
	// Gestionadas: solicitudes cerradas en el periodo.
	Gestionadas int64 `json:"gestionadas"`
	// EsperaSegs: promedio de la radicación a la primera toma, de las
	// radicadas en el periodo que ya se tomaron.
	EsperaSegs *float64 `json:"espera_segundos"`
	// GestionSegs: promedio de la toma al cierre, de las cerradas en el periodo.
	GestionSegs *float64 `json:"gestion_segundos"`
	// AtencionSegs: promedio de la radicación al cierre, de las cerradas en el periodo.
	AtencionSegs *float64 `json:"atencion_segundos"`
	// NivelServicio: de las radicadas en el periodo cuyo resultado ya se
	// conoce (tomadas, o sin tomar y ya fuera del umbral), cuántas se tomaron
	// dentro del umbral. Total 0 es sin datos.
	NivelServicioATiempo int64 `json:"nivel_servicio_a_tiempo"`
	NivelServicioTotal   int64 `json:"nivel_servicio_total"`
}

type resultCount struct {
	Resultado string `json:"resultado"`
	Cantidad  int64  `json:"cantidad"`
}

type agentRow struct {
	AgentID  int64  `json:"agent_id"`
	FullName string `json:"full_name"`
	IsActive bool   `json:"is_active"`
	// EntidadID y Entidad: la entidad que atiende el asesor.
	EntidadID *int64 `json:"entidad_id"`
	Entidad   string `json:"entidad"`
	// EntidadCall es la entidad de Call Center del asesor (ABAI, Emtelco...).
	EntidadCall         *string  `json:"entidad_call"`
	Cerradas            int64    `json:"cerradas"`
	Seguimientos        int64    `json:"seguimientos"`
	Tomadas             int64    `json:"tomadas"`
	EnGestion           int64    `json:"en_gestion"`
	PorRetomar          int64    `json:"por_retomar"`
	PromedioGestionSegs *float64 `json:"promedio_gestion_segundos"`
	// Nivel de servicio del asesor: de sus tomas (manual o automática) del
	// periodo, cuántas fueron dentro del umbral desde la radicación.
	TomasATiempo int64 `json:"tomas_a_tiempo"`
	TomasNuevas  int64 `json:"tomas_nuevas"`
}

type storeRow struct {
	TiendaID    int64   `json:"tienda_id"`
	Tienda      string  `json:"tienda"`
	Regional    *string `json:"regional"`
	Creadas     int64   `json:"creadas"`
	Pendientes  int64   `json:"pendientes"`
	EnGestion   int64   `json:"en_gestion"`
	PorRetomar  int64   `json:"por_retomar"`
	Gestionadas int64   `json:"gestionadas"`
}

type storeAdvisorRow struct {
	UserID      int64   `json:"user_id"`
	FullName    string  `json:"full_name"`
	Tienda      *string `json:"tienda"`
	Creadas     int64   `json:"creadas"`
	Gestionadas int64   `json:"gestionadas"`
}

// entityQueueRow es la cola de una entidad (una operación del catálogo).
type entityQueueRow struct {
	EntidadID           int64      `json:"entidad_id"`
	Entidad             string     `json:"entidad"`
	Pendientes          int64      `json:"pendientes"`
	EnGestion           int64      `json:"en_gestion"`
	PorRetomar          int64      `json:"por_retomar"`
	PendienteMasAntigua *time.Time `json:"pendiente_mas_antigua"`
	// Asesores: asesores call activos asignados a esta entidad. Los que no
	// tienen entidad van en dashboard.AsesoresMixto.
	Asesores int64 `json:"asesores"`
}

// agingBucket es un tramo de antigüedad de la cola: solicitudes pendientes que
// llevan entre DesdeMin y HastaMin minutos desde la radicación. HastaMin nil
// es el último tramo, sin tope.
type agingBucket struct {
	DesdeMin int   `json:"desde_min"`
	HastaMin *int  `json:"hasta_min"`
	Cantidad int64 `json:"cantidad"`
}

// hourPoint es una hora del día (0 a 23, en la zona de la operación).
type hourPoint struct {
	Hora        int   `json:"hora"`
	Radicadas   int64 `json:"radicadas"`
	Gestionadas int64 `json:"gestionadas"`
}

// queueItem es una solicitud de la cola con su antigüedad, para el semáforo.
// No lleva datos del cliente.
type queueItem struct {
	ID        int64     `json:"id"`
	Tienda    string    `json:"tienda"`
	Producto  string    `json:"producto"`
	Entidad   string    `json:"entidad"`
	CreatedAt time.Time `json:"created_at"`
}

type dashboard struct {
	Range string    `json:"range"`
	Desde time.Time `json:"desde"`
	// Hasta: fin del rango (excluido) cuando es un rango de fechas; nil es hasta ahora.
	Hasta      *time.Time `json:"hasta"`
	GeneradoEn time.Time  `json:"generado_en"`
	// TiendaScopeID y RegionalScopeID: la tienda o la regional a la que se
	// limita el informe, por el alcance de quien consulta o por el filtro.
	TiendaScopeID   *int64 `json:"tienda_scope_id"`
	RegionalScopeID *int64 `json:"regional_scope_id"`
	// EntidadID y Entidad: el filtro por entidad aplicado. Sin EntidadID el
	// informe cubre todas las entidades.
	EntidadID *int64  `json:"entidad_id"`
	Entidad   *string `json:"entidad"`
	// EntidadFija: quien consulta está limitado a esa entidad (un Supervisor
	// Call) y no puede cambiar el filtro.
	EntidadFija bool `json:"entidad_fija"`
	// Entidad de Call Center (ABAI, Emtelco...) a la que está limitado el
	// informe: la del usuario, si es de un aliado (EntidadCallFija), o la que
	// eligió en el filtro. Con ella solo cuentan la cola compartida y las
	// gestiones y los asesores de esa entidad.
	EntidadCallID   *int64  `json:"entidad_call_id"`
	EntidadCall     *string `json:"entidad_call"`
	EntidadCallFija bool    `json:"entidad_call_fija"`
	// Motivo de escalamiento elegido en el filtro, si hay.
	MotivoEscalamientoID *int64  `json:"motivo_escalamiento_id"`
	MotivoEscalamiento   *string `json:"motivo_escalamiento"`
	// ProductoID y Producto: el filtro por producto aplicado (Hogar, Mobile...).
	ProductoID *int64  `json:"producto_id"`
	Producto   *string `json:"producto"`
	// SLA: umbrales del semáforo y meta del nivel de servicio.
	SLA     sla.Config `json:"sla"`
	General overview   `json:"general"`
	// Periodo y PeriodoAnterior: tiempos y nivel de servicio del rango y del
	// periodo anterior de igual duración.
	Periodo         periodStats `json:"periodo"`
	PeriodoAnterior periodStats `json:"periodo_anterior"`
	// Antiguedad: la cola pendiente en tramos de 15 minutos.
	Antiguedad []agingBucket `json:"antiguedad"`
	// ColaSemaforo: las solicitudes pendientes más antiguas.
	ColaSemaforo []queueItem `json:"cola_semaforo"`
	// PorHora: radicadas y gestionadas por hora del día en el rango.
	PorHora []hourPoint `json:"por_hora"`
	// ColaPorEntidad trae todas las entidades, haya o no filtro, para comparar
	// las colas; si la entidad es fija, solo esa.
	ColaPorEntidad []entityQueueRow `json:"cola_por_entidad"`
	// AsesoresMixto: asesores call activos sin entidad. Con Mixto activado
	// apoyan todas las colas; desactivado, están pendientes de reasignar.
	AsesoresMixto int64         `json:"asesores_mixto"`
	MixtoEnabled  bool          `json:"mixto_enabled"`
	PorResultado  []resultCount `json:"por_resultado"`
	PorMotivo     []resultCount `json:"por_motivo"`
	// PorMotivoEscalamiento: las solicitudes radicadas en el periodo según el
	// motivo de escalamiento que registró la tienda. No depende del filtro por
	// motivo, para poder comparar el elegido con los demás.
	PorMotivoEscalamiento []reasonCount     `json:"por_motivo_escalamiento"`
	Agentes               []agentRow        `json:"agentes"`
	Tiendas               []storeRow        `json:"tiendas"`
	AsesoresTienda        []storeAdvisorRow `json:"asesores_tienda"`
}

// maxCustomDays es el máximo de días de un rango de fechas elegido.
const maxCustomDays = 92

// colaSemaforoLimit es cuántas solicitudes trae la cola con semáforo.
const colaSemaforoLimit = 15

// rangeStart devuelve el inicio del rango en la zona horaria de la operación.
func (a *app) rangeStart(rng string) (time.Time, bool) {
	now := time.Now().In(a.loc)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, a.loc)
	switch rng {
	case "today":
		return today, true
	case "7d":
		return today.AddDate(0, 0, -6), true
	case "30d":
		return today.AddDate(0, 0, -29), true
	}
	return time.Time{}, false
}

// customRange lee un rango de fechas (desde y hasta, AAAA-MM-DD, ambas
// incluidas). Devuelve el inicio y el fin (excluido) o un mensaje de error.
func (a *app) customRange(desde, hasta string) (from, until time.Time, msg string) {
	d, err1 := time.ParseInLocation("2006-01-02", desde, a.loc)
	h, err2 := time.ParseInLocation("2006-01-02", hasta, a.loc)
	if err1 != nil || err2 != nil {
		return from, until, "Fechas inválidas. Usa el formato AAAA-MM-DD."
	}
	if h.Before(d) {
		return from, until, "La fecha final no puede ser anterior a la inicial."
	}
	now := time.Now().In(a.loc)
	if d.After(now) {
		return from, until, "La fecha inicial no puede ser futura."
	}
	until = h.AddDate(0, 0, 1)
	if until.Sub(d) > maxCustomDays*24*time.Hour+time.Hour {
		return from, until, fmt.Sprintf("El rango no puede superar %d días.", maxCustomDays)
	}
	return d, until, ""
}

// catalogFilter lee un filtro ?<campo>=<id> del informe, que debe ser un
// valor del catálogo indicado: así el filtro no admite valores arbitrarios
// (que además llenarían la caché). Devuelve nil si no se pidió filtro, y el
// padre del valor (la regional de una tienda).
func (a *app) catalogFilter(ctx context.Context, raw, catalogType, what string) (id *int64, label *string, parent *int64, msg string, err error) {
	if raw == "" || raw == "todas" || raw == "todos" {
		return nil, nil, nil, "", nil
	}
	n, parseErr := strconv.ParseInt(raw, 10, 64)
	if parseErr != nil || n <= 0 {
		return nil, nil, nil, what + " inválida.", nil
	}
	var l string
	err = a.pool.QueryRow(ctx, `
		SELECT label, parent_id FROM catalog_items WHERE id = $1::bigint AND catalog_type = $2`, n, catalogType).Scan(&l, &parent)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, nil, what + " no existe en el catálogo.", nil
	}
	if err != nil {
		return nil, nil, nil, "", err
	}
	return &n, &l, parent, "", nil
}

// reasonCount es una barra de la distribución por motivo de escalamiento.
type reasonCount struct {
	ID       int64  `json:"id"`
	Motivo   string `json:"motivo"`
	Cantidad int64  `json:"cantidad"`
}

// entityFilter lee el filtro ?entidad=<id>: una operación del catálogo.
func (a *app) entityFilter(ctx context.Context, raw string) (id *int64, label *string, msg string, err error) {
	id, label, _, msg, err = a.catalogFilter(ctx, raw, "OPERACION", "La entidad")
	if msg == "La entidad inválida." {
		msg = "Entidad inválida."
	}
	return id, label, msg, err
}

// limits es a qué se limita un informe: el alcance de quien consulta (su
// tienda o su regional, y su entidad si la tiene fija) y los filtros que haya
// pedido. nil es sin límite.
type limits struct {
	tienda, regional, entidad, producto *int64
	// entidadFija: la entidad viene del alcance, no de un filtro elegido.
	entidadFija bool
	// entidadCall: la entidad de Call Center; entidadCallFija, que viene del
	// alcance. motivoEsc: el motivo de escalamiento del filtro.
	entidadCall, motivoEsc *int64
	entidadCallFija        bool
}

func (l limits) key() string {
	part := func(id *int64) string {
		if id == nil {
			return "*"
		}
		return strconv.FormatInt(*id, 10)
	}
	return fmt.Sprintf("t%s|r%s|e%s|p%s|%t|c%s|%t|m%s", part(l.tienda), part(l.regional), part(l.entidad),
		part(l.producto), l.entidadFija, part(l.entidadCall), l.entidadCallFija, part(l.motivoEsc))
}

// handleDashboard entrega el panel de supervisión, limitado al alcance de
// quien lo consulta:
//
//   - Supervisor Call: solo su entidad. El filtro por entidad queda fijo en
//     ella y pedir otra responde 403.
//   - Supervisor Tienda: solo su regional (o solo su tienda, con
//     REPORT_SCOPE_SUPERVISOR_TIENDA=TIENDA). Puede filtrar dentro de ella.
//   - Líder y Administrador: todo, con los filtros opcionales.
//
// Filtros: range (today, 7d, 30d o custom con desde y hasta), entidad,
// producto, regional y tienda. Todas las consultas están acotadas por rango de
// fechas o por estados abiertos (conjuntos pequeños). El resultado no se
// calcula en cada clic: se guarda en memoria, una copia por rango, filtros y
// alcance, y se refresca en segundo plano cada REPORT_CACHE_SECONDS.
func (a *app) handleDashboard(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	q := r.URL.Query()
	rng := q.Get("range")
	if rng == "" {
		rng = "today"
	}
	var customFrom, customUntil time.Time
	if rng == "custom" {
		var msg string
		customFrom, customUntil, msg = a.customRange(q.Get("desde"), q.Get("hasta"))
		if msg != "" {
			httpx.Error(w, http.StatusBadRequest, "invalid_range", msg)
			return
		}
	} else if _, ok := a.rangeStart(rng); !ok {
		httpx.Error(w, http.StatusBadRequest, "invalid_range", "Rango inválido. Usa today, 7d, 30d o custom.")
		return
	}
	entidadID, entidad, msg, err := a.entityFilter(r.Context(), q.Get("entidad"))
	var productoID, regionalID, tiendaID, tiendaRegional, entidadCallID, motivoEscID *int64
	var producto, entidadCall, motivoEsc *string
	if err == nil && msg == "" {
		entidadCallID, entidadCall, _, msg, err = a.catalogFilter(r.Context(), q.Get("entidad_call"), "ENTIDAD", "La entidad de Call Center")
	}
	if err == nil && msg == "" {
		motivoEscID, motivoEsc, _, msg, err = a.catalogFilter(r.Context(), q.Get("motivo_escalamiento"), "MOTIVO_ESCALAMIENTO", "El motivo de escalamiento")
	}
	if err == nil && msg == "" {
		productoID, producto, _, msg, err = a.catalogFilter(r.Context(), q.Get("producto"), "PRODUCTO", "El producto")
	}
	if err == nil && msg == "" {
		regionalID, _, _, msg, err = a.catalogFilter(r.Context(), q.Get("regional"), "REGIONAL", "La regional")
	}
	if err == nil && msg == "" {
		tiendaID, _, tiendaRegional, msg, err = a.catalogFilter(r.Context(), q.Get("tienda"), "TIENDA", "La tienda")
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if msg != "" {
		httpx.Error(w, http.StatusBadRequest, "invalid_filter", msg)
		return
	}
	sc, err := a.scopeOf(r)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if unassigned(w, sc) {
		return
	}
	f := sc.Solicitudes()
	lim := limits{tienda: f.TiendaID, regional: f.RegionalID, entidad: entidadID, producto: productoID,
		entidadCall: entidadCallID, motivoEsc: motivoEscID}
	if c.Role == auth.RoleSupervisorTienda && a.supervisorTiendaOwnStore && sc.TiendaID != nil {
		lim.tienda, lim.regional = sc.TiendaID, nil
	}
	// Filtros de regional y tienda: solo dentro del alcance.
	if regionalID != nil {
		if lim.tienda != nil || lim.regional != nil && *lim.regional != *regionalID {
			httpx.Error(w, http.StatusForbidden, "forbidden_scope", "Solo puedes consultar los informes de tu alcance.")
			return
		}
		lim.regional = regionalID
	}
	if tiendaID != nil {
		if lim.tienda != nil && *lim.tienda != *tiendaID ||
			lim.regional != nil && (tiendaRegional == nil || *tiendaRegional != *lim.regional) {
			httpx.Error(w, http.StatusForbidden, "forbidden_scope", "Solo puedes consultar los informes de tu alcance.")
			return
		}
		lim.tienda = tiendaID
	}
	if f.OperacionID != nil {
		// Alcance por entidad: el informe es el de la entidad del usuario.
		if entidadID != nil && *entidadID != *f.OperacionID {
			httpx.Error(w, http.StatusForbidden, "forbidden_scope", "Solo puedes consultar los informes de tu operación.")
			return
		}
		lim.entidad, lim.entidadFija, entidad = f.OperacionID, true, sc.Entidad
	}
	if f.EntidadCallID != nil {
		// Alcance por entidad de Call Center: un aliado solo ve su informe.
		// Pedir el de otra entidad se rechaza; no se responde con datos.
		if entidadCallID != nil && *entidadCallID != *f.EntidadCallID {
			httpx.Error(w, http.StatusForbidden, "forbidden_scope", "Solo puedes consultar los informes de tu entidad.")
			return
		}
		lim.entidadCall, lim.entidadCallFija, entidadCall = f.EntidadCallID, true, sc.EntidadCall
	}
	key := rng + "|" + lim.key()
	if rng == "custom" {
		key += "|" + customFrom.Format("2006-01-02") + "|" + customUntil.Format("2006-01-02")
	}
	// El informe sale de memoria: una copia por rango y alcance, que se
	// recalcula en segundo plano mientras alguien la consulte. El cálculo no
	// usa nada de esta petición (el inicio del rango se vuelve a leer en cada
	// refresco, porque cambia a medianoche).
	enc, err := a.cache.Get(r.Context(), key, func(ctx context.Context) (httpx.Encoded, error) {
		from, until := customFrom, &customUntil
		if rng != "custom" {
			from, _ = a.rangeStart(rng)
			until = nil
		}
		d, err := a.buildDashboard(ctx, rng, from, until, lim)
		if err != nil {
			return httpx.Encoded{}, err
		}
		d.Entidad = entidad
		d.Producto = producto
		d.EntidadCall = entidadCall
		d.MotivoEscalamiento = motivoEsc
		return httpx.Encode(d)
	})
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	httpx.WriteEncoded(w, r, enc, httpx.CacheNoStore)
}

// Filtros de las consultas del informe, con parámetros con nombre. Cada uno
// recibe el prefijo de la tabla de solicitudes ("" o "s.").
func inPlace(p string) string {
	return `(@tienda::bigint IS NULL OR ` + p + `tienda_id = @tienda::bigint)
	    AND (@regional::bigint IS NULL OR ` + p + `regional_id = @regional::bigint)`
}

func inEntity(p string) string {
	return inEntityAnyReason(p) + `
	    AND (@motivo_esc::bigint IS NULL OR ` + p + `motivo_escalamiento_id = @motivo_esc::bigint)`
}

// inEntityAnyReason es inEntity sin el filtro por motivo de escalamiento. La
// entidad de Call Center deja pasar las solicitudes sin tomar (la cola es
// compartida) y las que tiene o cerró esa entidad.
func inEntityAnyReason(p string) string {
	return `(@entidad::bigint IS NULL OR ` + p + `operacion_id = @entidad::bigint)
	    AND (@producto::bigint IS NULL OR ` + p + `producto_id = @producto::bigint)
	    AND ` + inCallEntity(p)
}

func inCallEntity(p string) string {
	return `(@entidad_call::bigint IS NULL OR ` + p + `entidad_call_id IS NULL
	         OR ` + p + `entidad_call_id = @entidad_call::bigint)`
}

func inScope(p string) string { return inPlace(p) + ` AND ` + inEntity(p) }

// inRange limita una columna de fecha al rango [@desde, @hasta); sin @hasta
// el rango llega hasta ahora.
func inRange(col string) string {
	return `(` + col + ` >= @desde::timestamptz AND (@hasta::timestamptz IS NULL OR ` + col + ` < @hasta::timestamptz))`
}

// queryRows ejecuta una consulta y pasa cada renglón a scan.
func queryRows(ctx context.Context, a *app, what, sql string, args pgx.NamedArgs, scan func(pgx.Rows) error) error {
	rows, err := a.pool.Query(ctx, sql, args)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	defer rows.Close()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

// periodQuery calcula periodStats para el rango [@desde, @hasta). La espera
// hasta la toma se mide con la primera toma (primera_toma_at), que no cambia
// aunque la solicitud se devuelva a la cola y se vuelva a tomar.
//
// Son dos recorridos de solicitudes, cada uno por su índice de fecha: las
// radicadas en el rango y las cerradas en el rango. La primera toma viene en
// la propia solicitud (la mantiene la base, ver dbschema.FirstTake): antes se
// buscaba en el historial solicitud por solicitud, y con decenas de miles en
// el rango esa búsqueda era casi todo el tiempo del informe. avg no cuenta
// los valores nulos: el promedio de la gestión solo incluye las que tienen
// fecha de toma y el de la espera, las que ya se tomaron.
var periodQuery = `
	SELECT c.radicadas, g.gestionadas, g.gestion, g.atencion, c.espera, c.a_tiempo, c.total
	  FROM (SELECT count(*) AS radicadas,
	               extract(epoch FROM avg(primera_toma_at - created_at))::float8 AS espera,
	               count(*) FILTER (WHERE primera_toma_at IS NOT NULL
	                                  AND primera_toma_at - created_at <= @ns::interval) AS a_tiempo,
	               count(*) FILTER (WHERE primera_toma_at IS NOT NULL
	                                   OR @ahora::timestamptz - created_at > @ns::interval) AS total
	          FROM solicitudes_cancelacion
	         WHERE ` + inRange("created_at") + ` AND ` + inScope("") + `) c,
	       (SELECT count(*) AS gestionadas,
	               extract(epoch FROM avg(managed_at - assigned_at))::float8 AS gestion,
	               extract(epoch FROM avg(managed_at - created_at))::float8 AS atencion
	          FROM solicitudes_cancelacion
	         WHERE ` + inRange("managed_at") + ` AND ` + inScope("") + `) g`

func (a *app) periodStats(ctx context.Context, args pgx.NamedArgs) (periodStats, error) {
	var p periodStats
	err := a.pool.QueryRow(ctx, periodQuery, args).Scan(&p.Radicadas, &p.Gestionadas, &p.GestionSegs,
		&p.AtencionSegs, &p.EsperaSegs, &p.NivelServicioATiempo, &p.NivelServicioTotal)
	return p, err
}

// buildDashboard arma el informe dentro de los límites dados, para el rango
// [since, until); until nil es hasta ahora.
func (a *app) buildDashboard(ctx context.Context, rng string, since time.Time, until *time.Time, lim limits) (*dashboard, error) {
	cfg := a.sla
	if cfg == (sla.Config{}) {
		cfg = sla.FromEnv()
	}
	now := time.Now()
	d := &dashboard{Range: rng, Desde: since, Hasta: until, GeneradoEn: now.UTC(),
		TiendaScopeID: lim.tienda, RegionalScopeID: lim.regional,
		EntidadID: lim.entidad, EntidadFija: lim.entidadFija, ProductoID: lim.producto, MixtoEnabled: a.mixto,
		EntidadCallID: lim.entidadCall, EntidadCallFija: lim.entidadCallFija, MotivoEscalamientoID: lim.motivoEsc,
		PorMotivoEscalamiento: []reasonCount{},
		SLA:                   cfg, Antiguedad: []agingBucket{}, ColaSemaforo: []queueItem{}, PorHora: make([]hourPoint, 24),
		ColaPorEntidad: []entityQueueRow{}, PorResultado: []resultCount{}, PorMotivo: []resultCount{},
		Agentes: []agentRow{}, Tiendas: []storeRow{}, AsesoresTienda: []storeAdvisorRow{}}
	args := pgx.NamedArgs{
		"desde": since, "hasta": until, "ahora": now,
		"tienda": lim.tienda, "regional": lim.regional, "entidad": lim.entidad, "producto": lim.producto,
		"entidad_call": lim.entidadCall, "motivo_esc": lim.motivoEsc,
		"ns": time.Duration(cfg.NivelServicioMin) * time.Minute,
		"tz": a.loc.String(), "mixto": a.mixto, "sin_entidad": scopes.NoEntityLabel(a.mixto),
	}

	// 1. Panel general.
	err := a.pool.QueryRow(ctx, `
		SELECT
		  (SELECT count(*) FROM solicitudes_cancelacion WHERE estado_gestion = 'PENDIENTE' AND `+inScope("")+`),
		  (SELECT count(*) FROM solicitudes_cancelacion WHERE estado_gestion = 'EN_GESTION' AND `+inScope("")+`),
		  (SELECT count(*) FROM solicitudes_cancelacion WHERE estado_gestion = 'RETOMAR' AND `+inScope("")+`),
		  (SELECT min(created_at) FROM solicitudes_cancelacion WHERE estado_gestion = 'PENDIENTE' AND `+inScope("")+`)`,
		args).Scan(&d.General.Pendientes, &d.General.EnGestion, &d.General.PorRetomar, &d.General.PendienteMasAntigua)
	if err != nil {
		return nil, fmt.Errorf("panel general: %w", err)
	}

	// 2. Tiempos y nivel de servicio del periodo y del anterior de igual
	// duración (hoy contra ayer hasta la misma hora).
	if d.Periodo, err = a.periodStats(ctx, args); err != nil {
		return nil, fmt.Errorf("periodo: %w", err)
	}
	end := now
	if until != nil && until.Before(now) {
		end = *until
	}
	prev := pgx.NamedArgs{}
	for k, v := range args {
		prev[k] = v
	}
	prev["desde"], prev["hasta"] = since.Add(-end.Sub(since)), since
	if d.PeriodoAnterior, err = a.periodStats(ctx, prev); err != nil {
		return nil, fmt.Errorf("periodo anterior: %w", err)
	}
	d.General.CreadasEnRango = d.Periodo.Radicadas
	d.General.GestionadasEnRango = d.Periodo.Gestionadas
	d.General.PromedioCierreSegs = d.Periodo.AtencionSegs

	// 3. Antigüedad de la cola pendiente, en tramos de 15 minutos (el último,
	// de una hora en adelante).
	buckets := make([]int64, 5)
	if err := queryRows(ctx, a, "antigüedad", `
		SELECT LEAST(GREATEST(floor(extract(epoch FROM (@ahora::timestamptz - created_at)) / 900), 0), 4)::int, count(*)
		  FROM solicitudes_cancelacion
		 WHERE estado_gestion = 'PENDIENTE' AND `+inScope("")+`
		 GROUP BY 1`, args, func(rows pgx.Rows) error {
		var b int
		var n int64
		if err := rows.Scan(&b, &n); err != nil {
			return err
		}
		buckets[b] = n
		return nil
	}); err != nil {
		return nil, err
	}
	for i, n := range buckets {
		ab := agingBucket{DesdeMin: i * 15, Cantidad: n}
		if i < 4 {
			h := (i + 1) * 15
			ab.HastaMin = &h
		}
		d.Antiguedad = append(d.Antiguedad, ab)
	}

	// 4. Las solicitudes pendientes más antiguas, para el semáforo. Sin datos
	// del cliente: solo de dónde vienen y desde cuándo esperan.
	if err := queryRows(ctx, a, "cola semáforo", `
		SELECT s.id, t.label, p.label, o.label, s.created_at
		  FROM solicitudes_cancelacion s
		  JOIN catalog_items t ON t.id = s.tienda_id
		  JOIN catalog_items p ON p.id = s.producto_id
		  JOIN catalog_items o ON o.id = s.operacion_id
		 WHERE s.estado_gestion = 'PENDIENTE' AND `+inScope("s.")+`
		 ORDER BY s.created_at ASC, s.id ASC
		 LIMIT `+strconv.Itoa(colaSemaforoLimit), args, func(rows pgx.Rows) error {
		var qi queueItem
		if err := rows.Scan(&qi.ID, &qi.Tienda, &qi.Producto, &qi.Entidad, &qi.CreatedAt); err != nil {
			return err
		}
		d.ColaSemaforo = append(d.ColaSemaforo, qi)
		return nil
	}); err != nil {
		return nil, err
	}

	// 5. Radicadas y gestionadas por hora del día, en la zona de la operación.
	for h := range d.PorHora {
		d.PorHora[h].Hora = h
	}
	if err := queryRows(ctx, a, "por hora", `
		SELECT h, sum(r)::bigint, sum(g)::bigint FROM (
		  SELECT extract(hour FROM created_at AT TIME ZONE @tz::text)::int AS h, 1 AS r, 0 AS g
		    FROM solicitudes_cancelacion WHERE `+inRange("created_at")+` AND `+inScope("")+`
		  UNION ALL
		  SELECT extract(hour FROM managed_at AT TIME ZONE @tz::text)::int, 0, 1
		    FROM solicitudes_cancelacion WHERE `+inRange("managed_at")+` AND `+inScope("")+`
		) x GROUP BY h`, args, func(rows pgx.Rows) error {
		var h int
		var r, g int64
		if err := rows.Scan(&h, &r, &g); err != nil {
			return err
		}
		if h >= 0 && h < 24 {
			d.PorHora[h].Radicadas, d.PorHora[h].Gestionadas = r, g
		}
		return nil
	}); err != nil {
		return nil, err
	}

	// 6. Cola por entidad: cuánto hay represado en cada operación y cuántos
	// asesores la atienden. No depende del filtro por entidad, salvo que la
	// entidad sea fija: quien está limitado a una no ve la cola de las demás.
	var soloEntidad *int64
	if lim.entidadFija {
		soloEntidad = lim.entidad
	}
	args["solo_entidad"] = soloEntidad
	if err := queryRows(ctx, a, "cola por entidad", `
		SELECT o.id, o.label, COALESCE(q.pendientes, 0), COALESCE(q.en_gestion, 0), COALESCE(q.retomar, 0),
		       q.mas_antigua, COALESCE(ag.asesores, 0)
		  FROM catalog_items o
		  LEFT JOIN (SELECT operacion_id,
		                    count(*) FILTER (WHERE estado_gestion = 'PENDIENTE') AS pendientes,
		                    count(*) FILTER (WHERE estado_gestion = 'EN_GESTION') AS en_gestion,
		                    count(*) FILTER (WHERE estado_gestion = 'RETOMAR') AS retomar,
		                    min(created_at) FILTER (WHERE estado_gestion = 'PENDIENTE') AS mas_antigua
		               FROM solicitudes_cancelacion
		              WHERE estado_gestion IN ('PENDIENTE', 'EN_GESTION', 'RETOMAR') AND `+inPlace("")+`
		                AND (@producto::bigint IS NULL OR producto_id = @producto::bigint)
		                AND `+inCallEntity("")+`
		                AND (@motivo_esc::bigint IS NULL OR motivo_escalamiento_id = @motivo_esc::bigint)
		              GROUP BY operacion_id) q ON q.operacion_id = o.id
		  LEFT JOIN (SELECT entidad_id, count(*) AS asesores FROM users
		              WHERE role = 'ASESOR_CALL' AND is_active AND entidad_id IS NOT NULL
		                AND (@entidad_call::bigint IS NULL OR entidad_call_id = @entidad_call::bigint)
		              GROUP BY entidad_id) ag ON ag.entidad_id = o.id
		 WHERE o.catalog_type = 'OPERACION' AND (o.is_active OR q.operacion_id IS NOT NULL)
		   AND (@solo_entidad::bigint IS NULL OR o.id = @solo_entidad::bigint)
		 ORDER BY o.sort_order ASC, o.label ASC`, args, func(rows pgx.Rows) error {
		var er entityQueueRow
		if err := rows.Scan(&er.EntidadID, &er.Entidad, &er.Pendientes, &er.EnGestion, &er.PorRetomar,
			&er.PendienteMasAntigua, &er.Asesores); err != nil {
			return err
		}
		d.ColaPorEntidad = append(d.ColaPorEntidad, er)
		return nil
	}); err != nil {
		return nil, err
	}
	// Asesores sin entidad. A quien tiene la entidad fija solo le cuentan si
	// Mixto está activado, que es cuando apoyan también su cola.
	if !lim.entidadFija || a.mixto {
		if err := a.pool.QueryRow(ctx, `
			SELECT count(*) FROM users WHERE role = 'ASESOR_CALL' AND is_active AND entidad_id IS NULL
			   AND ($1::bigint IS NULL OR entidad_call_id = $1::bigint)`, lim.entidadCall).
			Scan(&d.AsesoresMixto); err != nil {
			return nil, fmt.Errorf("asesores mixto: %w", err)
		}
	}

	// 7. Cierres por resultado y por motivo de cancelación.
	for _, c := range []struct {
		col  string
		dest *[]resultCount
	}{{"resultado_id", &d.PorResultado}, {"motivo_id", &d.PorMotivo}} {
		if err := queryRows(ctx, a, "por "+c.col, `
			SELECT c.label, count(*)
			  FROM solicitudes_cancelacion s JOIN catalog_items c ON c.id = s.`+c.col+`
			 WHERE `+inRange("s.managed_at")+` AND `+inScope("s.")+`
			 GROUP BY c.label ORDER BY count(*) DESC, c.label`, args, func(rows pgx.Rows) error {
			var rc resultCount
			if err := rows.Scan(&rc.Resultado, &rc.Cantidad); err != nil {
				return err
			}
			*c.dest = append(*c.dest, rc)
			return nil
		}); err != nil {
			return nil, err
		}
	}

	// 7.1 Radicadas por motivo de escalamiento.
	if err := queryRows(ctx, a, "por motivo de escalamiento", `
		SELECT c.id, c.label, count(*)
		  FROM solicitudes_cancelacion s JOIN catalog_items c ON c.id = s.motivo_escalamiento_id
		 WHERE `+inRange("s.created_at")+` AND `+inPlace("s.")+` AND `+inEntityAnyReason("s.")+`
		 GROUP BY c.id, c.label ORDER BY count(*) DESC, c.label`, args, func(rows pgx.Rows) error {
		var rc reasonCount
		if err := rows.Scan(&rc.ID, &rc.Motivo, &rc.Cantidad); err != nil {
			return err
		}
		d.PorMotivoEscalamiento = append(d.PorMotivoEscalamiento, rc)
		return nil
	}); err != nil {
		return nil, err
	}

	// 8. Gestiones por agente. Con filtro por entidad salen los asesores que
	// la atienden (los de esa entidad y, si Mixto está activado, los Mixto) y
	// los que tengan gestiones en ella.
	//
	// El historial del rango se recorre una sola vez (subconsulta h): de ahí
	// salen los cierres, los seguimientos, las tomas y, de las tomas nuevas,
	// cuántas fueron a tiempo. Antes eran dos recorridos del mismo rango, cada
	// uno cruzado con las solicitudes, y era la consulta más cara del informe.
	// El cruce con la solicitud hace falta siempre: da el alcance y la fecha
	// de registro contra la que se mide la toma. Todo registro del historial
	// tiene su solicitud (llave foránea obligatoria), así que sin filtros el
	// cruce no descarta nada y los números son los mismos.
	if err := queryRows(ctx, a, "por agente", `
		SELECT u.id, u.full_name, u.is_active,
		       CASE WHEN u.role = 'ASESOR_CALL' THEN u.entidad_id END,
		       CASE WHEN u.role = 'ASESOR_CALL' THEN COALESCE(e.label, @sin_entidad::text) ELSE '`+scopes.AllEntitiesLabel+`' END,
		       ec.label,
		       COALESCE(h.cierres, 0), COALESCE(h.seguimientos, 0), COALESCE(h.tomadas, 0),
		       COALESCE(s.en_gestion, 0), COALESCE(s.retomar, 0), g.promedio,
		       COALESCE(h.a_tiempo, 0), COALESCE(h.nuevas, 0)
		  FROM users u
		  LEFT JOIN catalog_items e ON e.id = u.entidad_id
		  LEFT JOIN catalog_items ec ON ec.id = u.entidad_call_id
		  LEFT JOIN (
		        SELECT h.agent_id,
		               count(*) FILTER (WHERE h.accion = 'CIERRE') AS cierres,
		               count(*) FILTER (WHERE h.accion = 'SEGUIMIENTO') AS seguimientos,
		               count(*) FILTER (WHERE h.accion IN ('TOMA_MANUAL', 'TOMA_AUTOMATICA', 'RETOMA')) AS tomadas,
		               count(*) FILTER (WHERE h.accion IN ('TOMA_MANUAL', 'TOMA_AUTOMATICA')) AS nuevas,
		               count(*) FILTER (WHERE h.accion IN ('TOMA_MANUAL', 'TOMA_AUTOMATICA')
		                                  AND h.created_at - sh.created_at <= @ns::interval) AS a_tiempo
		          FROM gestion_historial h
		          JOIN solicitudes_cancelacion sh ON sh.id = h.solicitud_id AND `+inScope("sh.")+`
		         WHERE `+inRange("h.created_at")+`
		           AND h.accion IN ('CIERRE', 'SEGUIMIENTO', 'TOMA_MANUAL', 'TOMA_AUTOMATICA', 'RETOMA')
		         GROUP BY h.agent_id) h ON h.agent_id = u.id
		  LEFT JOIN (
		        SELECT assigned_agent_id,
		               count(*) FILTER (WHERE estado_gestion = 'EN_GESTION') AS en_gestion,
		               count(*) FILTER (WHERE estado_gestion = 'RETOMAR') AS retomar
		          FROM solicitudes_cancelacion
		         WHERE estado_gestion IN ('EN_GESTION', 'RETOMAR') AND `+inScope("")+`
		         GROUP BY assigned_agent_id) s ON s.assigned_agent_id = u.id
		  LEFT JOIN (
		        SELECT assigned_agent_id, extract(epoch FROM avg(managed_at - assigned_at))::float8 AS promedio
		          FROM solicitudes_cancelacion
		         WHERE `+inRange("managed_at")+` AND assigned_at IS NOT NULL AND `+inScope("")+`
		         GROUP BY assigned_agent_id) g ON g.assigned_agent_id = u.id
		 WHERE (@entidad_call::bigint IS NULL OR u.entidad_call_id = @entidad_call::bigint)
		   AND ((u.role = 'ASESOR_CALL'
		         AND (h.agent_id IS NOT NULL OR s.assigned_agent_id IS NOT NULL
		              OR (u.is_active AND (@entidad::bigint IS NULL OR u.entidad_id = @entidad::bigint
		                                   OR (u.entidad_id IS NULL AND @mixto::boolean)))))
		     OR (u.role = 'ADMINISTRADOR' AND (h.agent_id IS NOT NULL OR s.assigned_agent_id IS NOT NULL)))
		 ORDER BY COALESCE(h.cierres, 0) DESC, u.full_name ASC
		 LIMIT 500`, args, func(rows pgx.Rows) error {
		var ar agentRow
		if err := rows.Scan(&ar.AgentID, &ar.FullName, &ar.IsActive, &ar.EntidadID, &ar.Entidad, &ar.EntidadCall,
			&ar.Cerradas, &ar.Seguimientos, &ar.Tomadas,
			&ar.EnGestion, &ar.PorRetomar, &ar.PromedioGestionSegs, &ar.TomasATiempo, &ar.TomasNuevas); err != nil {
			return err
		}
		d.Agentes = append(d.Agentes, ar)
		return nil
	}); err != nil {
		return nil, err
	}

	// 9. Resumen por tienda.
	if err := queryRows(ctx, a, "por tienda", `
		SELECT t.id, t.label, r.label, COALESCE(c.creadas, 0), COALESCE(o.pendientes, 0),
		       COALESCE(o.en_gestion, 0), COALESCE(o.retomar, 0), COALESCE(g.gestionadas, 0)
		  FROM catalog_items t
		  LEFT JOIN catalog_items r ON r.id = t.parent_id
		  LEFT JOIN (SELECT tienda_id, count(*) AS creadas FROM solicitudes_cancelacion
		              WHERE `+inRange("created_at")+` AND `+inEntity("")+`
		              GROUP BY tienda_id) c ON c.tienda_id = t.id
		  LEFT JOIN (SELECT tienda_id,
		                    count(*) FILTER (WHERE estado_gestion = 'PENDIENTE') AS pendientes,
		                    count(*) FILTER (WHERE estado_gestion = 'EN_GESTION') AS en_gestion,
		                    count(*) FILTER (WHERE estado_gestion = 'RETOMAR') AS retomar
		               FROM solicitudes_cancelacion
		              WHERE estado_gestion IN ('PENDIENTE', 'EN_GESTION', 'RETOMAR') AND `+inEntity("")+`
		              GROUP BY tienda_id) o ON o.tienda_id = t.id
		  LEFT JOIN (SELECT tienda_id, count(*) AS gestionadas FROM solicitudes_cancelacion
		              WHERE `+inRange("managed_at")+` AND `+inEntity("")+`
		              GROUP BY tienda_id) g ON g.tienda_id = t.id
		 WHERE t.catalog_type = 'TIENDA' AND (@tienda::bigint IS NULL OR t.id = @tienda::bigint)
		   AND (@regional::bigint IS NULL OR t.parent_id = @regional::bigint)
		   AND (t.is_active OR c.creadas > 0 OR o.tienda_id IS NOT NULL)
		 ORDER BY COALESCE(c.creadas, 0) DESC, t.label ASC`, args, func(rows pgx.Rows) error {
		var sr storeRow
		if err := rows.Scan(&sr.TiendaID, &sr.Tienda, &sr.Regional, &sr.Creadas, &sr.Pendientes, &sr.EnGestion,
			&sr.PorRetomar, &sr.Gestionadas); err != nil {
			return err
		}
		d.Tiendas = append(d.Tiendas, sr)
		return nil
	}); err != nil {
		return nil, err
	}

	// 10. Solicitudes registradas por asesor de tienda.
	if err := queryRows(ctx, a, "por asesor de tienda", `
		SELECT u.id, u.full_name, t.label, COALESCE(c.creadas, 0), COALESCE(c.gestionadas, 0)
		  FROM users u
		  LEFT JOIN catalog_items t ON t.id = u.tienda_id
		  LEFT JOIN (SELECT created_by_user_id, count(*) AS creadas,
		                    count(*) FILTER (WHERE estado_gestion = 'GESTIONADO') AS gestionadas
		               FROM solicitudes_cancelacion
		              WHERE `+inRange("created_at")+` AND `+inScope("")+`
		              GROUP BY created_by_user_id) c ON c.created_by_user_id = u.id
		 WHERE ((u.role = 'ASESOR_TIENDA' AND (u.is_active OR c.creadas > 0)
		         AND (@tienda::bigint IS NULL OR u.tienda_id = @tienda::bigint)
		         AND (@regional::bigint IS NULL OR t.parent_id = @regional::bigint))
		     OR (u.role = 'ADMINISTRADOR' AND c.creadas > 0 AND @tienda::bigint IS NULL AND @regional::bigint IS NULL))
		 ORDER BY COALESCE(c.creadas, 0) DESC, u.full_name ASC
		 LIMIT 500`, args, func(rows pgx.Rows) error {
		var sa storeAdvisorRow
		if err := rows.Scan(&sa.UserID, &sa.FullName, &sa.Tienda, &sa.Creadas, &sa.Gestionadas); err != nil {
			return err
		}
		d.AsesoresTienda = append(d.AsesoresTienda, sa)
		return nil
	}); err != nil {
		return nil, err
	}
	return d, nil
}
