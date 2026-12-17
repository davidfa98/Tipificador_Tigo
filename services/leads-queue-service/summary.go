package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/scope"
)

// agentSummary es lo que se muestra de cada asesor. No lleva el usuario del
// asesor, que es su cédula: quien mira el resumen no la necesita.
type agentSummary struct {
	AgentID  int64  `json:"agent_id"`
	FullName string `json:"full_name"`
	// EntidadID y Entidad: la entidad que atiende el asesor.
	EntidadID    *int64 `json:"entidad_id"`
	Entidad      string `json:"entidad"`
	Cerradas     int64  `json:"cerradas_hoy"`
	Seguimientos int64  `json:"seguimientos_hoy"`
	EnGestion    int64  `json:"en_gestion"`
	PorRetomar   int64  `json:"por_retomar"`
}

// handleAgentsSummary entrega el resumen rápido de lo gestionado hoy por cada
// asesor activo, dentro del alcance de quien lo consulta: un asesor o un
// supervisor de Call Center ve a los asesores de su entidad y solo cuenta las
// gestiones sobre solicitudes de esa entidad; un rol de tienda solo cuenta las
// de su regional. Se sirve desde caché, una copia por alcance, para no cargar
// la base de datos.
func (a *app) handleAgentsSummary(w http.ResponseWriter, r *http.Request) {
	sc, err := a.scopeOf(r)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	f := sc.Solicitudes()
	if f.None {
		httpx.JSON(w, http.StatusOK, map[string]any{"agentes": []agentSummary{}, "aviso": sc.Unassigned()})
		return
	}
	enc, err := a.summaryCache.Load(r.Context(), "hoy:"+f.Key(), func(ctx context.Context) (httpx.Encoded, error) {
		out, err := a.agentsSummary(ctx, f)
		if err != nil {
			return httpx.Encoded{}, err
		}
		return httpx.Encode(map[string]any{"agentes": out})
	})
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	httpx.WriteEncoded(w, r, enc, httpx.CacheNoStore)
}

// agentsSummary consulta el resumen de hoy dentro del alcance dado.
func (a *app) agentsSummary(ctx context.Context, f scope.Filter) ([]agentSummary, error) {
	// $1 inicio del día, $2 nombre para el asesor sin entidad; desde $3, el
	// alcance. Sin límite se lee solo el historial; con límite se cruza con la
	// solicitud para contar únicamente las del alcance.
	const first = 3
	whereH, args := f.Where("sh", first)
	whereS, _ := f.Where("s", first)
	histFrom := "gestion_historial h"
	if !f.All() {
		histFrom = "gestion_historial h JOIN solicitudes_cancelacion sh ON sh.id = h.solicitud_id" + whereH
	}
	// Quiénes salen: con entidad, los asesores que la atienden (los Mixto
	// también, si Mixto está activado) y quien tenga gestiones en ella; sin
	// entidad, todos los asesores activos.
	attends := "TRUE"
	if f.OperacionID != nil {
		attends = fmt.Sprintf("u.entidad_id = $%d::bigint", first+len(args))
		if a.mixto {
			attends = "(" + attends + " OR u.entidad_id IS NULL)"
		}
		args = append(args, *f.OperacionID)
	}
	// Quien está limitado a una entidad de Call Center (un aliado) solo ve a
	// los asesores de esa entidad, sin excepción: ni siquiera a quien, siendo
	// de otra, tocó alguna vez una solicitud que hoy está a su alcance.
	sameEntity := ""
	if f.EntidadCallID != nil {
		sameEntity = fmt.Sprintf(" AND u.entidad_call_id = $%d::bigint", first+len(args))
		args = append(args, *f.EntidadCallID)
	}
	rows, err := a.pool.Query(ctx, `
		SELECT u.id, u.full_name,
		       CASE WHEN u.role = 'ASESOR_CALL' THEN u.entidad_id END,
		       CASE WHEN u.role = 'ASESOR_CALL' THEN COALESCE(e.label, $2::text) ELSE '`+scope.AllEntitiesLabel+`' END,
		       COALESCE(h.cierres, 0), COALESCE(h.seguimientos, 0),
		       COALESCE(s.en_gestion, 0), COALESCE(s.retomar, 0)
		  FROM users u
		  LEFT JOIN catalog_items e ON e.id = u.entidad_id
		  LEFT JOIN (
		        SELECT h.agent_id,
		               count(*) FILTER (WHERE h.accion = 'CIERRE') AS cierres,
		               count(*) FILTER (WHERE h.accion = 'SEGUIMIENTO') AS seguimientos
		          FROM `+histFrom+`
		         WHERE h.created_at >= $1::timestamptz AND h.accion IN ('CIERRE', 'SEGUIMIENTO')
		         GROUP BY h.agent_id) h ON h.agent_id = u.id
		  LEFT JOIN (
		        SELECT s.assigned_agent_id,
		               count(*) FILTER (WHERE s.estado_gestion = 'EN_GESTION') AS en_gestion,
		               count(*) FILTER (WHERE s.estado_gestion = 'RETOMAR') AS retomar
		          FROM solicitudes_cancelacion s
		         WHERE s.estado_gestion IN ('EN_GESTION', 'RETOMAR')`+whereS+`
		         GROUP BY s.assigned_agent_id) s ON s.assigned_agent_id = u.id
		 WHERE u.is_active`+sameEntity+`
		   AND ((u.role = 'ASESOR_CALL'
		         AND (`+attends+` OR h.agent_id IS NOT NULL OR s.assigned_agent_id IS NOT NULL))
		        OR (u.role = 'ADMINISTRADOR' AND (h.agent_id IS NOT NULL OR s.assigned_agent_id IS NOT NULL)))
		 ORDER BY COALESCE(h.cierres, 0) DESC, u.full_name ASC
		 LIMIT 500`, append([]any{a.startOfToday(), scope.NoEntityLabel(a.mixto)}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []agentSummary{}
	for rows.Next() {
		var s agentSummary
		if err := rows.Scan(&s.AgentID, &s.FullName, &s.EntidadID, &s.Entidad, &s.Cerradas, &s.Seguimientos,
			&s.EnGestion, &s.PorRetomar); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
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
