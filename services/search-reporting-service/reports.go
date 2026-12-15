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

type resultCount struct {
	Resultado string `json:"resultado"`
	Cantidad  int64  `json:"cantidad"`
}

type agentRow struct {
	AgentID  int64  `json:"agent_id"`
	FullName string `json:"full_name"`
	IsActive bool   `json:"is_active"`
	// EntidadID y Entidad: la entidad que atiende el asesor.
	EntidadID           *int64   `json:"entidad_id"`
	Entidad             string   `json:"entidad"`
	Cerradas            int64    `json:"cerradas"`
	Seguimientos        int64    `json:"seguimientos"`
	Tomadas             int64    `json:"tomadas"`
	EnGestion           int64    `json:"en_gestion"`
	PorRetomar          int64    `json:"por_retomar"`
	PromedioGestionSegs *float64 `json:"promedio_gestion_segundos"`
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

type dashboard struct {
	Range      string    `json:"range"`
	Desde      time.Time `json:"desde"`
	GeneradoEn time.Time `json:"generado_en"`
	// TiendaScopeID y RegionalScopeID: el alcance de quien consulta, cuando es
	// un rol de tienda. El informe solo cuenta esa tienda o esa regional.
	TiendaScopeID   *int64 `json:"tienda_scope_id"`
	RegionalScopeID *int64 `json:"regional_scope_id"`
	// EntidadID y Entidad: el filtro por entidad aplicado. Sin EntidadID el
	// informe cubre todas las entidades.
	EntidadID *int64  `json:"entidad_id"`
	Entidad   *string `json:"entidad"`
	// EntidadFija: quien consulta está limitado a esa entidad (un Supervisor
	// Call) y no puede cambiar el filtro.
	EntidadFija bool     `json:"entidad_fija"`
	General     overview `json:"general"`
	// ColaPorEntidad trae todas las entidades, haya o no filtro, para comparar
	// las colas; si la entidad es fija, solo esa.
	ColaPorEntidad []entityQueueRow `json:"cola_por_entidad"`
	// AsesoresMixto: asesores call activos sin entidad. Con Mixto activado
	// apoyan todas las colas; desactivado, están pendientes de reasignar.
	AsesoresMixto  int64             `json:"asesores_mixto"`
	MixtoEnabled   bool              `json:"mixto_enabled"`
	PorResultado   []resultCount     `json:"por_resultado"`
	Agentes        []agentRow        `json:"agentes"`
	Tiendas        []storeRow        `json:"tiendas"`
	AsesoresTienda []storeAdvisorRow `json:"asesores_tienda"`
}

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

// entityFilter lee el filtro ?entidad=<id> del informe. Devuelve nil si no se
// pidió filtro. La entidad debe ser una operación del catálogo: así el filtro
// no admite valores arbitrarios (que además llenarían la caché).
func (a *app) entityFilter(ctx context.Context, raw string) (id *int64, label *string, msg string, err error) {
	if raw == "" || raw == "todas" {
		return nil, nil, "", nil
	}
	n, parseErr := strconv.ParseInt(raw, 10, 64)
	if parseErr != nil || n <= 0 {
		return nil, nil, "Entidad inválida.", nil
	}
	var l string
	err = a.pool.QueryRow(ctx, `
		SELECT label FROM catalog_items WHERE id = $1::bigint AND catalog_type = 'OPERACION'`, n).Scan(&l)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, "La entidad no existe en el catálogo de operaciones.", nil
	}
	if err != nil {
		return nil, nil, "", err
	}
	return &n, &l, "", nil
}

// limits es a qué se limita un informe: el alcance de quien consulta (su
// tienda o su regional, y su entidad si la tiene fija) y el filtro por entidad
// que haya pedido. nil es sin límite.
type limits struct {
	tienda, regional, entidad *int64
	// entidadFija: la entidad viene del alcance, no de un filtro elegido.
	entidadFija bool
}

func (l limits) key() string {
	part := func(id *int64) string {
		if id == nil {
			return "*"
		}
		return strconv.FormatInt(*id, 10)
	}
	return fmt.Sprintf("t%s|r%s|e%s|%t", part(l.tienda), part(l.regional), part(l.entidad), l.entidadFija)
}

// handleDashboard entrega el panel de supervisión, limitado al alcance de
// quien lo consulta:
//
//   - Supervisor Call: solo su entidad. El filtro por entidad queda fijo en
//     ella y pedir otra responde 403.
//   - Supervisor Tienda: solo su regional (o solo su tienda, con
//     REPORT_SCOPE_SUPERVISOR_TIENDA=TIENDA).
//   - Líder y Administrador: todo, con el filtro opcional ?entidad=<id>.
//
// Todas las consultas están acotadas por rango de fechas o por estados
// abiertos (conjuntos pequeños). El resultado no se calcula en cada clic: se
// guarda en memoria, una copia por rango y alcance, y se refresca en segundo
// plano cada REPORT_CACHE_SECONDS.
func (a *app) handleDashboard(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	rng := r.URL.Query().Get("range")
	if rng == "" {
		rng = "today"
	}
	if _, ok := a.rangeStart(rng); !ok {
		httpx.Error(w, http.StatusBadRequest, "invalid_range", "Rango inválido. Usa today, 7d o 30d.")
		return
	}
	entidadID, entidad, msg, err := a.entityFilter(r.Context(), r.URL.Query().Get("entidad"))
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if msg != "" {
		httpx.Error(w, http.StatusBadRequest, "invalid_entity", msg)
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
	lim := limits{tienda: f.TiendaID, regional: f.RegionalID, entidad: entidadID}
	if c.Role == auth.RoleSupervisorTienda && a.supervisorTiendaOwnStore && sc.TiendaID != nil {
		lim.tienda, lim.regional = sc.TiendaID, nil
	}
	if f.OperacionID != nil {
		// Alcance por entidad: el informe es el de la entidad del usuario.
		if entidadID != nil && *entidadID != *f.OperacionID {
			httpx.Error(w, http.StatusForbidden, "forbidden_scope", "Solo puedes consultar los informes de tu entidad.")
			return
		}
		lim.entidad, lim.entidadFija, entidad = f.OperacionID, true, sc.Entidad
	}
	// El informe sale de memoria: una copia por rango y alcance, que se
	// recalcula en segundo plano mientras alguien la consulte. El cálculo no
	// usa nada de esta petición (el inicio del rango se vuelve a leer en cada
	// refresco, porque cambia a medianoche).
	enc, err := a.cache.Get(r.Context(), rng+"|"+lim.key(), func(ctx context.Context) (httpx.Encoded, error) {
		from, _ := a.rangeStart(rng)
		d, err := a.buildDashboard(ctx, rng, from, lim)
		if err != nil {
			return httpx.Encoded{}, err
		}
		d.Entidad = entidad
		return httpx.Encode(d)
	})
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	httpx.WriteEncoded(w, r, enc, httpx.CacheNoStore)
}

// buildDashboard arma el informe dentro de los límites dados. Los parámetros
// de las consultas son siempre: $1 inicio del rango, $2 tienda, $3 entidad y
// $4 regional; un límite en NULL no filtra.
func (a *app) buildDashboard(ctx context.Context, rng string, since time.Time, lim limits) (*dashboard, error) {
	d := &dashboard{Range: rng, Desde: since, GeneradoEn: time.Now().UTC(),
		TiendaScopeID: lim.tienda, RegionalScopeID: lim.regional,
		EntidadID: lim.entidad, EntidadFija: lim.entidadFija, MixtoEnabled: a.mixto,
		ColaPorEntidad: []entityQueueRow{}, PorResultado: []resultCount{}, Agentes: []agentRow{},
		Tiendas: []storeRow{}, AsesoresTienda: []storeAdvisorRow{}}
	scope, entidad, regional := lim.tienda, lim.entidad, lim.regional
	const (
		inEntity = `($3::bigint IS NULL OR operacion_id = $3::bigint)`
		inPlace  = `($2::bigint IS NULL OR tienda_id = $2::bigint) AND ($4::bigint IS NULL OR regional_id = $4::bigint)`
		inScope  = inPlace + ` AND ` + inEntity
	)

	// 1. Panel general.
	err := a.pool.QueryRow(ctx, `
		SELECT
		  (SELECT count(*) FROM solicitudes_cancelacion WHERE estado_gestion = 'PENDIENTE' AND `+inScope+`),
		  (SELECT count(*) FROM solicitudes_cancelacion WHERE estado_gestion = 'EN_GESTION' AND `+inScope+`),
		  (SELECT count(*) FROM solicitudes_cancelacion WHERE estado_gestion = 'RETOMAR' AND `+inScope+`),
		  (SELECT min(created_at) FROM solicitudes_cancelacion WHERE estado_gestion = 'PENDIENTE' AND `+inScope+`),
		  (SELECT count(*) FROM solicitudes_cancelacion WHERE created_at >= $1::timestamptz AND `+inScope+`),
		  (SELECT count(*) FROM solicitudes_cancelacion WHERE managed_at >= $1::timestamptz AND `+inScope+`),
		  (SELECT extract(epoch FROM avg(managed_at - created_at))::float8 FROM solicitudes_cancelacion
		    WHERE managed_at >= $1::timestamptz AND `+inScope+`)`,
		since, scope, entidad, regional).Scan(&d.General.Pendientes, &d.General.EnGestion, &d.General.PorRetomar,
		&d.General.PendienteMasAntigua, &d.General.CreadasEnRango, &d.General.GestionadasEnRango,
		&d.General.PromedioCierreSegs)
	if err != nil {
		return nil, fmt.Errorf("panel general: %w", err)
	}

	// 2. Cola por entidad: cuánto hay represado en cada operación y cuántos
	// asesores la atienden. No depende del filtro por entidad, salvo que la
	// entidad sea fija: quien está limitado a una no ve la cola de las demás.
	var soloEntidad *int64
	if lim.entidadFija {
		soloEntidad = lim.entidad
	}
	rows, err := a.pool.Query(ctx, `
		SELECT o.id, o.label, COALESCE(q.pendientes, 0), COALESCE(q.en_gestion, 0), COALESCE(q.retomar, 0),
		       q.mas_antigua, COALESCE(ag.asesores, 0)
		  FROM catalog_items o
		  LEFT JOIN (SELECT operacion_id,
		                    count(*) FILTER (WHERE estado_gestion = 'PENDIENTE') AS pendientes,
		                    count(*) FILTER (WHERE estado_gestion = 'EN_GESTION') AS en_gestion,
		                    count(*) FILTER (WHERE estado_gestion = 'RETOMAR') AS retomar,
		                    min(created_at) FILTER (WHERE estado_gestion = 'PENDIENTE') AS mas_antigua
		               FROM solicitudes_cancelacion
		              WHERE estado_gestion IN ('PENDIENTE', 'EN_GESTION', 'RETOMAR')
		                AND ($1::bigint IS NULL OR tienda_id = $1::bigint)
		                AND ($2::bigint IS NULL OR regional_id = $2::bigint)
		              GROUP BY operacion_id) q ON q.operacion_id = o.id
		  LEFT JOIN (SELECT entidad_id, count(*) AS asesores FROM users
		              WHERE role = 'ASESOR_CALL' AND is_active AND entidad_id IS NOT NULL
		              GROUP BY entidad_id) ag ON ag.entidad_id = o.id
		 WHERE o.catalog_type = 'OPERACION' AND (o.is_active OR q.operacion_id IS NOT NULL)
		   AND ($3::bigint IS NULL OR o.id = $3::bigint)
		 ORDER BY o.sort_order ASC, o.label ASC`, scope, regional, soloEntidad)
	if err != nil {
		return nil, fmt.Errorf("cola por entidad: %w", err)
	}
	for rows.Next() {
		var er entityQueueRow
		if err := rows.Scan(&er.EntidadID, &er.Entidad, &er.Pendientes, &er.EnGestion, &er.PorRetomar,
			&er.PendienteMasAntigua, &er.Asesores); err != nil {
			rows.Close()
			return nil, err
		}
		d.ColaPorEntidad = append(d.ColaPorEntidad, er)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Asesores sin entidad. A quien tiene la entidad fija solo le cuentan si
	// Mixto está activado, que es cuando apoyan también su cola.
	if !lim.entidadFija || a.mixto {
		if err := a.pool.QueryRow(ctx, `
			SELECT count(*) FROM users WHERE role = 'ASESOR_CALL' AND is_active AND entidad_id IS NULL`).
			Scan(&d.AsesoresMixto); err != nil {
			return nil, fmt.Errorf("asesores mixto: %w", err)
		}
	}

	// 3. Cierres por resultado.
	rows, err = a.pool.Query(ctx, `
		SELECT c.label, count(*)
		  FROM solicitudes_cancelacion s JOIN catalog_items c ON c.id = s.resultado_id
		 WHERE s.managed_at >= $1::timestamptz AND ($2::bigint IS NULL OR s.tienda_id = $2::bigint)
		   AND ($3::bigint IS NULL OR s.operacion_id = $3::bigint)
		   AND ($4::bigint IS NULL OR s.regional_id = $4::bigint)
		 GROUP BY c.label ORDER BY count(*) DESC, c.label`, since, scope, entidad, regional)
	if err != nil {
		return nil, fmt.Errorf("por resultado: %w", err)
	}
	for rows.Next() {
		var rc resultCount
		if err := rows.Scan(&rc.Resultado, &rc.Cantidad); err != nil {
			rows.Close()
			return nil, err
		}
		d.PorResultado = append(d.PorResultado, rc)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// 4. Gestiones por agente. El JOIN con solicitudes solo se usa cuando hay
	// que filtrar por tienda, regional o entidad; sin filtro se lee únicamente
	// el historial. Con filtro por entidad salen los asesores que la atienden
	// (los de esa entidad y, si Mixto está activado, los Mixto) y los que
	// tengan gestiones en ella. $5 es si Mixto está activado y $6 el nombre
	// que se muestra para el asesor sin entidad.
	histFrom := `gestion_historial h`
	if scope != nil || entidad != nil || regional != nil {
		histFrom = `gestion_historial h JOIN solicitudes_cancelacion sh
		            ON sh.id = h.solicitud_id
		           AND ($2::bigint IS NULL OR sh.tienda_id = $2::bigint)
		           AND ($3::bigint IS NULL OR sh.operacion_id = $3::bigint)
		           AND ($4::bigint IS NULL OR sh.regional_id = $4::bigint)`
	}
	rows, err = a.pool.Query(ctx, `
		SELECT u.id, u.full_name, u.is_active,
		       CASE WHEN u.role = 'ASESOR_CALL' THEN u.entidad_id END,
		       CASE WHEN u.role = 'ASESOR_CALL' THEN COALESCE(e.label, $6::text) ELSE '`+scopes.AllEntitiesLabel+`' END,
		       COALESCE(h.cierres, 0), COALESCE(h.seguimientos, 0), COALESCE(h.tomadas, 0),
		       COALESCE(s.en_gestion, 0), COALESCE(s.retomar, 0), g.promedio
		  FROM users u
		  LEFT JOIN catalog_items e ON e.id = u.entidad_id
		  LEFT JOIN (
		        SELECT h.agent_id,
		               count(*) FILTER (WHERE h.accion = 'CIERRE') AS cierres,
		               count(*) FILTER (WHERE h.accion = 'SEGUIMIENTO') AS seguimientos,
		               count(*) FILTER (WHERE h.accion IN ('TOMA_MANUAL', 'TOMA_AUTOMATICA', 'RETOMA')) AS tomadas
		          FROM `+histFrom+`
		         WHERE h.created_at >= $1::timestamptz
		           AND h.accion IN ('CIERRE', 'SEGUIMIENTO', 'TOMA_MANUAL', 'TOMA_AUTOMATICA', 'RETOMA')
		         GROUP BY h.agent_id) h ON h.agent_id = u.id
		  LEFT JOIN (
		        SELECT assigned_agent_id,
		               count(*) FILTER (WHERE estado_gestion = 'EN_GESTION') AS en_gestion,
		               count(*) FILTER (WHERE estado_gestion = 'RETOMAR') AS retomar
		          FROM solicitudes_cancelacion
		         WHERE estado_gestion IN ('EN_GESTION', 'RETOMAR') AND `+inScope+`
		         GROUP BY assigned_agent_id) s ON s.assigned_agent_id = u.id
		  LEFT JOIN (
		        SELECT assigned_agent_id, extract(epoch FROM avg(managed_at - assigned_at))::float8 AS promedio
		          FROM solicitudes_cancelacion
		         WHERE managed_at >= $1::timestamptz AND assigned_at IS NOT NULL AND `+inScope+`
		         GROUP BY assigned_agent_id) g ON g.assigned_agent_id = u.id
		 WHERE (u.role = 'ASESOR_CALL'
		        AND (h.agent_id IS NOT NULL OR s.assigned_agent_id IS NOT NULL
		             OR (u.is_active AND ($3::bigint IS NULL OR u.entidad_id = $3::bigint
		                                  OR (u.entidad_id IS NULL AND $5::boolean)))))
		    OR (u.role = 'ADMINISTRADOR' AND (h.agent_id IS NOT NULL OR s.assigned_agent_id IS NOT NULL))
		 ORDER BY COALESCE(h.cierres, 0) DESC, u.full_name ASC
		 LIMIT 500`, since, scope, entidad, regional, a.mixto, scopes.NoEntityLabel(a.mixto))
	if err != nil {
		return nil, fmt.Errorf("por agente: %w", err)
	}
	for rows.Next() {
		var ar agentRow
		if err := rows.Scan(&ar.AgentID, &ar.FullName, &ar.IsActive, &ar.EntidadID, &ar.Entidad,
			&ar.Cerradas, &ar.Seguimientos, &ar.Tomadas,
			&ar.EnGestion, &ar.PorRetomar, &ar.PromedioGestionSegs); err != nil {
			rows.Close()
			return nil, err
		}
		d.Agentes = append(d.Agentes, ar)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// 5. Resumen por tienda.
	rows, err = a.pool.Query(ctx, `
		SELECT t.id, t.label, r.label, COALESCE(c.creadas, 0), COALESCE(o.pendientes, 0),
		       COALESCE(o.en_gestion, 0), COALESCE(o.retomar, 0), COALESCE(g.gestionadas, 0)
		  FROM catalog_items t
		  LEFT JOIN catalog_items r ON r.id = t.parent_id
		  LEFT JOIN (SELECT tienda_id, count(*) AS creadas FROM solicitudes_cancelacion
		              WHERE created_at >= $1::timestamptz AND `+inEntity+`
		              GROUP BY tienda_id) c ON c.tienda_id = t.id
		  LEFT JOIN (SELECT tienda_id,
		                    count(*) FILTER (WHERE estado_gestion = 'PENDIENTE') AS pendientes,
		                    count(*) FILTER (WHERE estado_gestion = 'EN_GESTION') AS en_gestion,
		                    count(*) FILTER (WHERE estado_gestion = 'RETOMAR') AS retomar
		               FROM solicitudes_cancelacion
		              WHERE estado_gestion IN ('PENDIENTE', 'EN_GESTION', 'RETOMAR') AND `+inEntity+`
		              GROUP BY tienda_id) o ON o.tienda_id = t.id
		  LEFT JOIN (SELECT tienda_id, count(*) AS gestionadas FROM solicitudes_cancelacion
		              WHERE managed_at >= $1::timestamptz AND `+inEntity+`
		              GROUP BY tienda_id) g ON g.tienda_id = t.id
		 WHERE t.catalog_type = 'TIENDA' AND ($2::bigint IS NULL OR t.id = $2::bigint)
		   AND ($4::bigint IS NULL OR t.parent_id = $4::bigint)
		   AND (t.is_active OR c.creadas > 0 OR o.tienda_id IS NOT NULL)
		 ORDER BY COALESCE(c.creadas, 0) DESC, t.label ASC`, since, scope, entidad, regional)
	if err != nil {
		return nil, fmt.Errorf("por tienda: %w", err)
	}
	for rows.Next() {
		var sr storeRow
		if err := rows.Scan(&sr.TiendaID, &sr.Tienda, &sr.Regional, &sr.Creadas, &sr.Pendientes, &sr.EnGestion,
			&sr.PorRetomar, &sr.Gestionadas); err != nil {
			rows.Close()
			return nil, err
		}
		d.Tiendas = append(d.Tiendas, sr)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// 6. Solicitudes registradas por asesor de tienda.
	rows, err = a.pool.Query(ctx, `
		SELECT u.id, u.full_name, t.label, COALESCE(c.creadas, 0), COALESCE(c.gestionadas, 0)
		  FROM users u
		  LEFT JOIN catalog_items t ON t.id = u.tienda_id
		  LEFT JOIN (SELECT created_by_user_id, count(*) AS creadas,
		                    count(*) FILTER (WHERE estado_gestion = 'GESTIONADO') AS gestionadas
		               FROM solicitudes_cancelacion
		              WHERE created_at >= $1::timestamptz AND `+inScope+`
		              GROUP BY created_by_user_id) c ON c.created_by_user_id = u.id
		 WHERE ((u.role = 'ASESOR_TIENDA' AND (u.is_active OR c.creadas > 0)
		         AND ($2::bigint IS NULL OR u.tienda_id = $2::bigint)
		         AND ($4::bigint IS NULL OR t.parent_id = $4::bigint))
		     OR (u.role = 'ADMINISTRADOR' AND c.creadas > 0 AND $2::bigint IS NULL AND $4::bigint IS NULL))
		 ORDER BY COALESCE(c.creadas, 0) DESC, u.full_name ASC
		 LIMIT 500`, since, scope, entidad, regional)
	if err != nil {
		return nil, fmt.Errorf("por asesor de tienda: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var sa storeAdvisorRow
		if err := rows.Scan(&sa.UserID, &sa.FullName, &sa.Tienda, &sa.Creadas, &sa.Gestionadas); err != nil {
			return nil, err
		}
		d.AsesoresTienda = append(d.AsesoresTienda, sa)
	}
	return d, rows.Err()
}
