package main

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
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
	AgentID             int64    `json:"agent_id"`
	FullName            string   `json:"full_name"`
	IsActive            bool     `json:"is_active"`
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

type dashboard struct {
	Range          string            `json:"range"`
	Desde          time.Time         `json:"desde"`
	GeneradoEn     time.Time         `json:"generado_en"`
	TiendaScopeID  *int64            `json:"tienda_scope_id"`
	General        overview          `json:"general"`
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

// handleDashboard entrega el panel de supervisión. Todas las consultas están
// acotadas por rango de fechas o por estados abiertos (conjuntos pequeños) y el
// resultado se guarda en caché para no cargar la base de datos.
func (a *app) handleDashboard(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	rng := r.URL.Query().Get("range")
	if rng == "" {
		rng = "today"
	}
	since, ok := a.rangeStart(rng)
	if !ok {
		httpx.Error(w, http.StatusBadRequest, "invalid_range", "Rango inválido. Usa today, 7d o 30d.")
		return
	}
	var scope *int64
	if c.Role == auth.RoleSupervisorTienda && a.supervisorTiendaOwnStore {
		scope = c.TiendaID
	}
	key := rng + "|all"
	if scope != nil {
		key = rng + "|" + strconv.FormatInt(*scope, 10)
	}
	if cached, ok := a.cache.Get(key); ok {
		httpx.JSON(w, http.StatusOK, cached)
		return
	}
	d, err := a.buildDashboard(r.Context(), rng, since, scope)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	a.cache.Set(key, d)
	httpx.JSON(w, http.StatusOK, d)
}

func (a *app) buildDashboard(ctx context.Context, rng string, since time.Time, scope *int64) (*dashboard, error) {
	d := &dashboard{Range: rng, Desde: since, GeneradoEn: time.Now().UTC(), TiendaScopeID: scope,
		PorResultado: []resultCount{}, Agentes: []agentRow{}, Tiendas: []storeRow{}, AsesoresTienda: []storeAdvisorRow{}}
	const inScope = `($2::bigint IS NULL OR tienda_id = $2::bigint)`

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
		since, scope).Scan(&d.General.Pendientes, &d.General.EnGestion, &d.General.PorRetomar,
		&d.General.PendienteMasAntigua, &d.General.CreadasEnRango, &d.General.GestionadasEnRango,
		&d.General.PromedioCierreSegs)
	if err != nil {
		return nil, fmt.Errorf("panel general: %w", err)
	}

	// 2. Cierres por resultado.
	rows, err := a.pool.Query(ctx, `
		SELECT c.label, count(*)
		  FROM solicitudes_cancelacion s JOIN catalog_items c ON c.id = s.resultado_id
		 WHERE s.managed_at >= $1::timestamptz AND ($2::bigint IS NULL OR s.tienda_id = $2::bigint)
		 GROUP BY c.label ORDER BY count(*) DESC, c.label`, since, scope)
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

	// 3. Gestiones por agente. El JOIN con solicitudes solo se usa cuando hay
	// que filtrar por tienda; sin filtro se lee únicamente el historial.
	histFrom := `gestion_historial h`
	if scope != nil {
		histFrom = `gestion_historial h JOIN solicitudes_cancelacion sh
		            ON sh.id = h.solicitud_id AND sh.tienda_id = $2::bigint`
	}
	rows, err = a.pool.Query(ctx, `
		SELECT u.id, u.full_name, u.is_active,
		       COALESCE(h.cierres, 0), COALESCE(h.seguimientos, 0), COALESCE(h.tomadas, 0),
		       COALESCE(s.en_gestion, 0), COALESCE(s.retomar, 0), g.promedio
		  FROM users u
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
		 WHERE (u.role = 'ASESOR_CALL' AND (u.is_active OR h.agent_id IS NOT NULL))
		    OR (u.role = 'ADMINISTRADOR' AND (h.agent_id IS NOT NULL OR s.assigned_agent_id IS NOT NULL))
		 ORDER BY COALESCE(h.cierres, 0) DESC, u.full_name ASC
		 LIMIT 500`, since, scope)
	if err != nil {
		return nil, fmt.Errorf("por agente: %w", err)
	}
	for rows.Next() {
		var ar agentRow
		if err := rows.Scan(&ar.AgentID, &ar.FullName, &ar.IsActive, &ar.Cerradas, &ar.Seguimientos, &ar.Tomadas,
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

	// 4. Resumen por tienda.
	rows, err = a.pool.Query(ctx, `
		SELECT t.id, t.label, r.label, COALESCE(c.creadas, 0), COALESCE(o.pendientes, 0),
		       COALESCE(o.en_gestion, 0), COALESCE(o.retomar, 0), COALESCE(g.gestionadas, 0)
		  FROM catalog_items t
		  LEFT JOIN catalog_items r ON r.id = t.parent_id
		  LEFT JOIN (SELECT tienda_id, count(*) AS creadas FROM solicitudes_cancelacion
		              WHERE created_at >= $1::timestamptz GROUP BY tienda_id) c ON c.tienda_id = t.id
		  LEFT JOIN (SELECT tienda_id,
		                    count(*) FILTER (WHERE estado_gestion = 'PENDIENTE') AS pendientes,
		                    count(*) FILTER (WHERE estado_gestion = 'EN_GESTION') AS en_gestion,
		                    count(*) FILTER (WHERE estado_gestion = 'RETOMAR') AS retomar
		               FROM solicitudes_cancelacion
		              WHERE estado_gestion IN ('PENDIENTE', 'EN_GESTION', 'RETOMAR')
		              GROUP BY tienda_id) o ON o.tienda_id = t.id
		  LEFT JOIN (SELECT tienda_id, count(*) AS gestionadas FROM solicitudes_cancelacion
		              WHERE managed_at >= $1::timestamptz GROUP BY tienda_id) g ON g.tienda_id = t.id
		 WHERE t.catalog_type = 'TIENDA' AND ($2::bigint IS NULL OR t.id = $2::bigint)
		   AND (t.is_active OR c.creadas > 0 OR o.tienda_id IS NOT NULL)
		 ORDER BY COALESCE(c.creadas, 0) DESC, t.label ASC`, since, scope)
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

	// 5. Solicitudes registradas por asesor de tienda.
	rows, err = a.pool.Query(ctx, `
		SELECT u.id, u.full_name, t.label, COALESCE(c.creadas, 0), COALESCE(c.gestionadas, 0)
		  FROM users u
		  LEFT JOIN catalog_items t ON t.id = u.tienda_id
		  LEFT JOIN (SELECT created_by_user_id, count(*) AS creadas,
		                    count(*) FILTER (WHERE estado_gestion = 'GESTIONADO') AS gestionadas
		               FROM solicitudes_cancelacion
		              WHERE created_at >= $1::timestamptz
		              GROUP BY created_by_user_id) c ON c.created_by_user_id = u.id
		 WHERE ((u.role = 'ASESOR_TIENDA' AND (u.is_active OR c.creadas > 0)
		         AND ($2::bigint IS NULL OR u.tienda_id = $2::bigint))
		     OR (u.role = 'ADMINISTRADOR' AND c.creadas > 0 AND $2::bigint IS NULL))
		 ORDER BY COALESCE(c.creadas, 0) DESC, u.full_name ASC
		 LIMIT 500`, since, scope)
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
