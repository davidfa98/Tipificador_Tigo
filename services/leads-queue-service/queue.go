package main

import (
	"context"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/db"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/solicitud"
)

const oneActiveIndex = "solicitudes_una_en_gestion_key"

func conflict(w http.ResponseWriter, code, msg string) {
	httpx.Error(w, http.StatusConflict, code, msg)
}

func busy(w http.ResponseWriter) {
	conflict(w, "already_managing", "Ya tienes una gestión en curso. Ciérrala o guárdala antes de tomar otra.")
}

type queueSnapshot struct {
	Total int64                 `json:"total_pendientes"`
	Items []solicitud.Solicitud `json:"items"`
}

// handleQueue lista la cola de pendientes en orden FIFO estricto: primero la
// solicitud más antigua. Todos los asesores consultan la misma cola cada pocos
// segundos, así que se comparte una copia en caché de vida muy corta.
func (a *app) handleQueue(w http.ResponseWriter, r *http.Request) {
	if snap, ok := a.queueCache.Get("cola"); ok {
		httpx.JSON(w, http.StatusOK, snap)
		return
	}
	ctx := r.Context()
	items, err := solicitud.List(ctx, a.pool,
		" WHERE s.estado_gestion = 'PENDIENTE' ORDER BY s.created_at ASC, s.id ASC LIMIT $1::int", a.queueMaxItems)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	snap := queueSnapshot{Items: items}
	if err := a.pool.QueryRow(ctx,
		`SELECT count(*) FROM solicitudes_cancelacion WHERE estado_gestion = 'PENDIENTE'`).Scan(&snap.Total); err != nil {
		httpx.Internal(w, r, err)
		return
	}
	a.queueCache.Set("cola", snap)
	httpx.JSON(w, http.StatusOK, snap)
}

// take ejecuta la toma dentro de una transacción y deja el rastro en el historial.
func (a *app) take(ctx context.Context, agentID int64, accion, estadoAnterior, updateSQL string, args ...any) (int64, error) {
	var id int64
	err := db.InTx(ctx, a.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, updateSQL, args...).Scan(&id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO gestion_historial (solicitud_id, agent_id, accion, estado_anterior, estado_nuevo)
			VALUES ($1::bigint, $2::bigint, $3, $4, 'EN_GESTION')`, id, agentID, accion, estadoAnterior)
		return err
	})
	if err == nil {
		a.queueCache.Clear()
	}
	return id, err
}

func (a *app) respondTaken(w http.ResponseWriter, r *http.Request, id int64) {
	s, err := solicitud.Get(r.Context(), a.pool, id)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	hist, err := solicitud.History(r.Context(), a.pool, id)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"solicitud": s, "historial": hist})
}

// takeNext es la toma automática: asigna de forma atómica la solicitud
// pendiente más antigua. FOR UPDATE SKIP LOCKED evita que dos asesores reciban
// la misma solicitud y que uno espere al otro: cada uno obtiene la siguiente
// más antigua disponible.
//
// Las solicitudes que el mismo asesor acaba de devolver a la cola se saltan
// durante un rato, para que al devolver una reciba otra distinta y la devuelta
// le llegue a otro asesor. Si no queda ninguna otra pendiente, se le asigna
// igual: la cola nunca se queda con una solicitud sin atender por esta regla.
func (a *app) takeNext(ctx context.Context, agentID int64) (int64, error) {
	const tomar = `
		UPDATE solicitudes_cancelacion s
		   SET estado_gestion = 'EN_GESTION', prev_estado = 'PENDIENTE', assigned_agent_id = $1::bigint,
		       assigned_at = now(), last_activity_at = now()
		  FROM siguiente
		 WHERE s.id = siguiente.id
		RETURNING s.id`
	id, err := a.take(ctx, agentID, "TOMA_AUTOMATICA", solicitud.EstadoPendiente, `
		WITH siguiente AS (
			SELECT p.id FROM solicitudes_cancelacion p
			 WHERE p.estado_gestion = 'PENDIENTE'
			   AND NOT EXISTS (
			         SELECT 1 FROM gestion_historial h
			          WHERE h.solicitud_id = p.id AND h.agent_id = $1::bigint AND h.accion = 'DEVOLUCION'
			            AND h.created_at > now() - make_interval(secs => $2::int))
			 ORDER BY p.created_at ASC, p.id ASC
			 FOR UPDATE OF p SKIP LOCKED
			 LIMIT 1)`+tomar, agentID, int(a.returnSkip.Seconds()))
	if !errors.Is(err, pgx.ErrNoRows) {
		return id, err
	}
	return a.take(ctx, agentID, "TOMA_AUTOMATICA", solicitud.EstadoPendiente, `
		WITH siguiente AS (
			SELECT id FROM solicitudes_cancelacion
			 WHERE estado_gestion = 'PENDIENTE'
			 ORDER BY created_at ASC, id ASC
			 FOR UPDATE SKIP LOCKED
			 LIMIT 1)`+tomar, agentID)
}

func (a *app) handleTakeNext(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	id, err := a.takeNext(r.Context(), c.UserID)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		httpx.Error(w, http.StatusNotFound, "queue_empty", "No hay solicitudes pendientes en la cola.")
	case isOneActiveViolation(err):
		busy(w)
	case err != nil:
		httpx.Internal(w, r, err)
	default:
		a.respondTaken(w, r, id)
	}
}

// handleTakeManual es la toma manual: el asesor elige una solicitud de la cola.
// La condición estado_gestion = 'PENDIENTE' en el UPDATE la hace atómica.
func (a *app) handleTakeManual(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	_, err := a.take(r.Context(), c.UserID, "TOMA_MANUAL", solicitud.EstadoPendiente, `
		UPDATE solicitudes_cancelacion
		   SET estado_gestion = 'EN_GESTION', prev_estado = 'PENDIENTE', assigned_agent_id = $1::bigint,
		       assigned_at = now(), last_activity_at = now()
		 WHERE id = $2::bigint AND estado_gestion = 'PENDIENTE'
		RETURNING id`, c.UserID, id)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		conflict(w, "not_available", "La solicitud ya no está disponible: otro asesor la tomó.")
	case isOneActiveViolation(err):
		busy(w)
	case err != nil:
		httpx.Internal(w, r, err)
	default:
		a.respondTaken(w, r, id)
	}
}

// handleRetomar pasa a EN_GESTION una solicitud en RETOMAR. Solo puede hacerlo
// el asesor asignado; si ese asesor está inactivo o no hay asignado, cualquier
// Asesor Call puede asumirla para que no quede huérfana.
func (a *app) handleRetomar(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	_, err := a.take(r.Context(), c.UserID, "RETOMA", solicitud.EstadoRetomar, `
		UPDATE solicitudes_cancelacion s
		   SET estado_gestion = 'EN_GESTION', prev_estado = 'RETOMAR', assigned_agent_id = $1::bigint,
		       assigned_at = now(), last_activity_at = now()
		 WHERE s.id = $2::bigint AND s.estado_gestion = 'RETOMAR'
		   AND (s.assigned_agent_id = $1::bigint
		        OR s.assigned_agent_id IS NULL
		        OR NOT EXISTS (SELECT 1 FROM users u WHERE u.id = s.assigned_agent_id AND u.is_active))
		RETURNING s.id`, c.UserID, id)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		conflict(w, "not_available", "No puedes retomar esta solicitud: no está por retomar o está asignada a otro asesor.")
	case isOneActiveViolation(err):
		busy(w)
	case err != nil:
		httpx.Internal(w, r, err)
	default:
		a.respondTaken(w, r, id)
	}
}

func isOneActiveViolation(err error) bool {
	name, dup := db.IsUniqueViolation(err)
	return dup && name == oneActiveIndex
}
