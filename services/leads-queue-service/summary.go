package main

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
)

// agentSummary es lo que se muestra de cada asesor. No lleva el usuario del
// asesor, que es su cédula: quien mira el resumen no la necesita.
type agentSummary struct {
	AgentID  int64  `json:"agent_id"`
	FullName string `json:"full_name"`
	// EntidadID y Entidad: la entidad que atiende el asesor. Sin EntidadID es
	// Mixto.
	EntidadID    *int64 `json:"entidad_id"`
	Entidad      string `json:"entidad"`
	Cerradas     int64  `json:"cerradas_hoy"`
	Seguimientos int64  `json:"seguimientos_hoy"`
	EnGestion    int64  `json:"en_gestion"`
	PorRetomar   int64  `json:"por_retomar"`
}

// handleAgentsSummary entrega el resumen rápido de lo gestionado hoy por cada
// asesor activo. Se sirve desde caché para no cargar la base de datos.
func (a *app) handleAgentsSummary(w http.ResponseWriter, r *http.Request) {
	if cached, ok := a.summaryCache.Get("hoy"); ok {
		httpx.JSON(w, http.StatusOK, map[string]any{"agentes": cached})
		return
	}
	rows, err := a.pool.Query(r.Context(), `
		SELECT u.id, u.full_name, u.entidad_id, COALESCE(e.label, 'Mixto'),
		       COALESCE(h.cierres, 0), COALESCE(h.seguimientos, 0),
		       COALESCE(s.en_gestion, 0), COALESCE(s.retomar, 0)
		  FROM users u
		  LEFT JOIN catalog_items e ON e.id = u.entidad_id
		  LEFT JOIN (
		        SELECT agent_id,
		               count(*) FILTER (WHERE accion = 'CIERRE') AS cierres,
		               count(*) FILTER (WHERE accion = 'SEGUIMIENTO') AS seguimientos
		          FROM gestion_historial
		         WHERE created_at >= $1::timestamptz AND accion IN ('CIERRE', 'SEGUIMIENTO')
		         GROUP BY agent_id) h ON h.agent_id = u.id
		  LEFT JOIN (
		        SELECT assigned_agent_id,
		               count(*) FILTER (WHERE estado_gestion = 'EN_GESTION') AS en_gestion,
		               count(*) FILTER (WHERE estado_gestion = 'RETOMAR') AS retomar
		          FROM solicitudes_cancelacion
		         WHERE estado_gestion IN ('EN_GESTION', 'RETOMAR')
		         GROUP BY assigned_agent_id) s ON s.assigned_agent_id = u.id
		 WHERE u.is_active
		   AND (u.role = 'ASESOR_CALL'
		        OR (u.role = 'ADMINISTRADOR' AND (h.agent_id IS NOT NULL OR s.assigned_agent_id IS NOT NULL)))
		 ORDER BY COALESCE(h.cierres, 0) DESC, u.full_name ASC
		 LIMIT 500`, a.startOfToday())
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	defer rows.Close()
	out := []agentSummary{}
	for rows.Next() {
		var s agentSummary
		if err := rows.Scan(&s.AgentID, &s.FullName, &s.EntidadID, &s.Entidad, &s.Cerradas, &s.Seguimientos,
			&s.EnGestion, &s.PorRetomar); err != nil {
			httpx.Internal(w, r, err)
			return
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		httpx.Internal(w, r, err)
		return
	}
	a.summaryCache.Set("hoy", out)
	httpx.JSON(w, http.StatusOK, map[string]any{"agentes": out})
}

// releaseAbandoned libera las solicitudes EN_GESTION sin actividad. Una tomada
// desde la cola vuelve a PENDIENTE sin asesor y conserva su created_at, por lo
// que recupera su lugar original en la cola FIFO. Una retomada vuelve a RETOMAR
// con el mismo asesor. Es segura con varias instancias del servicio.
func (a *app) releaseAbandoned(ctx context.Context) (int64, error) {
	tag, err := a.pool.Exec(ctx, `
		WITH abandonadas AS (
			SELECT id, assigned_agent_id, COALESCE(prev_estado, 'PENDIENTE') AS destino
			  FROM solicitudes_cancelacion
			 WHERE estado_gestion = 'EN_GESTION'
			   AND COALESCE(last_activity_at, assigned_at) < now() - make_interval(secs => $1::int)
			 FOR UPDATE SKIP LOCKED),
		liberadas AS (
			UPDATE solicitudes_cancelacion s
			   SET estado_gestion = ab.destino,
			       prev_estado = NULL,
			       assigned_agent_id = CASE WHEN ab.destino = 'RETOMAR' THEN s.assigned_agent_id END,
			       assigned_at = CASE WHEN ab.destino = 'RETOMAR' THEN s.assigned_at END
			  FROM abandonadas ab
			 WHERE s.id = ab.id
			RETURNING s.id)
		INSERT INTO gestion_historial (solicitud_id, agent_id, accion, estado_anterior, estado_nuevo, observacion)
		SELECT ab.id, ab.assigned_agent_id, 'LIBERACION_AUTOMATICA', 'EN_GESTION', ab.destino,
		       'Liberada automáticamente por inactividad'
		  FROM abandonadas ab JOIN liberadas l ON l.id = ab.id`, int(a.abandonAfter.Seconds()))
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func (a *app) releaseAbandonedLoop(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		runCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		n, err := a.releaseAbandoned(runCtx)
		cancel()
		if err != nil {
			slog.Error("liberación de solicitudes abandonadas", "err", err)
		} else if n > 0 {
			slog.Info("solicitudes liberadas por inactividad", "cantidad", n)
			a.summaryCache.Clear()
			a.queueCache.Clear()
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
