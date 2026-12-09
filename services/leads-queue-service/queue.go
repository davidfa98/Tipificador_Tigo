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
	// EntidadID y Entidad dicen de qué entidad es la cola que se muestra:
	// la del asesor. Sin EntidadID es Mixto: la cola de todas las operaciones.
	EntidadID *int64 `json:"entidad_id"`
	Entidad   string `json:"entidad"`
}

// handleQueue lista la cola de pendientes en orden FIFO estricto: primero la
// solicitud más antigua. Cada asesor ve solo las solicitudes de su entidad; un
// asesor Mixto las ve todas. Los datos del cliente van ocultos: el asesor los
// ve completos cuando toma la solicitud.
//
// Todos los asesores consultan la cola cada pocos segundos, así que se
// comparte una copia en caché de vida muy corta por entidad.
func (a *app) handleQueue(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	ctx := r.Context()
	e, err := a.entityOf(ctx, c.UserID)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	cacheKey := "cola:" + e.key()
	if snap, ok := a.queueCache.Get(cacheKey); ok {
		httpx.JSON(w, http.StatusOK, snap)
		return
	}
	items, err := solicitud.List(ctx, a.pool, a.cipher, `
		 WHERE s.estado_gestion = 'PENDIENTE' AND ($2::bigint IS NULL OR s.operacion_id = $2::bigint)
		 ORDER BY s.created_at ASC, s.id ASC LIMIT $1::int`, a.queueMaxItems, e.id)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	snap := queueSnapshot{Items: solicitud.MaskAll(items), EntidadID: e.id, Entidad: e.name()}
	if err := a.pool.QueryRow(ctx, `
		SELECT count(*) FROM solicitudes_cancelacion
		 WHERE estado_gestion = 'PENDIENTE' AND ($1::bigint IS NULL OR operacion_id = $1::bigint)`,
		e.id).Scan(&snap.Total); err != nil {
		httpx.Internal(w, r, err)
		return
	}
	a.queueCache.Set(cacheKey, snap)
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

// visibleTo devuelve la solicitud como la puede ver el usuario: completa solo
// si la tiene en gestión en este momento; en cualquier otro caso, con los
// datos del cliente ocultos.
func visibleTo(s solicitud.Solicitud, userID int64) solicitud.Solicitud {
	if s.EstadoGestion == solicitud.EstadoEnGestion && s.AssignedAgentID != nil && *s.AssignedAgentID == userID {
		return s
	}
	return s.Masked()
}

// respondTaken entrega la solicitud con su historial después de una acción de
// gestión. Mientras el asesor la tiene tomada la recibe completa; cuando la
// cierra o la deja por retomar, vuelve con los datos ocultos.
func (a *app) respondTaken(w http.ResponseWriter, r *http.Request, id int64) {
	s, err := solicitud.Get(r.Context(), a.pool, a.cipher, id)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	hist, err := solicitud.History(r.Context(), a.pool, id)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"solicitud": visibleTo(s, auth.From(r.Context()).UserID), "historial": hist,
	})
}

// takeNext es la toma automática: asigna de forma atómica la solicitud
// pendiente más antigua de la entidad del asesor (o de todas, si es Mixto).
// FOR UPDATE SKIP LOCKED evita que dos asesores reciban la misma solicitud y
// que uno espere al otro: cada uno obtiene la siguiente más antigua disponible.
//
// Las solicitudes que el mismo asesor acaba de devolver a la cola se saltan
// durante un rato, para que al devolver una reciba otra distinta y la devuelta
// le llegue a otro asesor. Si no queda ninguna otra pendiente, se le asigna
// igual: la cola nunca se queda con una solicitud sin atender por esta regla.
func (a *app) takeNext(ctx context.Context, agentID int64, e entity) (int64, error) {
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
			   AND ($3::bigint IS NULL OR p.operacion_id = $3::bigint)
			   AND NOT EXISTS (
			         SELECT 1 FROM gestion_historial h
			          WHERE h.solicitud_id = p.id AND h.agent_id = $1::bigint AND h.accion = 'DEVOLUCION'
			            AND h.created_at > now() - make_interval(secs => $2::int))
			 ORDER BY p.created_at ASC, p.id ASC
			 FOR UPDATE OF p SKIP LOCKED
			 LIMIT 1)`+tomar, agentID, int(a.returnSkip.Seconds()), e.id)
	if !errors.Is(err, pgx.ErrNoRows) {
		return id, err
	}
	return a.take(ctx, agentID, "TOMA_AUTOMATICA", solicitud.EstadoPendiente, `
		WITH siguiente AS (
			SELECT id FROM solicitudes_cancelacion
			 WHERE estado_gestion = 'PENDIENTE'
			   AND ($2::bigint IS NULL OR operacion_id = $2::bigint)
			 ORDER BY created_at ASC, id ASC
			 FOR UPDATE SKIP LOCKED
			 LIMIT 1)`+tomar, agentID, e.id)
}

func (a *app) handleTakeNext(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	e, err := a.entityOf(r.Context(), c.UserID)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	id, err := a.takeNext(r.Context(), c.UserID, e)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		msg := "No hay solicitudes pendientes en la cola."
		if e.id != nil {
			msg = "No hay solicitudes pendientes de " + e.name() + " en la cola."
		}
		httpx.Error(w, http.StatusNotFound, "queue_empty", msg)
	case isOneActiveViolation(err):
		busy(w)
	case err != nil:
		httpx.Internal(w, r, err)
	default:
		a.respondTaken(w, r, id)
	}
}

// isOtherEntity indica si la solicitud está en el estado dado pero es de una
// operación que la entidad del asesor no atiende. Sirve para explicar por qué
// una toma no encontró la solicitud.
func (a *app) isOtherEntity(ctx context.Context, id int64, estado string, e entity) (bool, error) {
	if e.id == nil {
		return false, nil
	}
	var operacionID int64
	err := a.pool.QueryRow(ctx, `
		SELECT operacion_id FROM solicitudes_cancelacion
		 WHERE id = $1::bigint AND estado_gestion = $2`, id, estado).Scan(&operacionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return !e.covers(operacionID), nil
}

// handleTakeManual es la toma manual: el asesor elige una solicitud de la cola
// de su entidad. La condición estado_gestion = 'PENDIENTE' en el UPDATE la
// hace atómica, y la de la operación impide tomar una solicitud de otra
// entidad aunque se pida por su número.
func (a *app) handleTakeManual(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	ctx := r.Context()
	e, err := a.entityOf(ctx, c.UserID)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	_, err = a.take(ctx, c.UserID, "TOMA_MANUAL", solicitud.EstadoPendiente, `
		UPDATE solicitudes_cancelacion
		   SET estado_gestion = 'EN_GESTION', prev_estado = 'PENDIENTE', assigned_agent_id = $1::bigint,
		       assigned_at = now(), last_activity_at = now()
		 WHERE id = $2::bigint AND estado_gestion = 'PENDIENTE'
		   AND ($3::bigint IS NULL OR operacion_id = $3::bigint)
		RETURNING id`, c.UserID, id, e.id)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		other, checkErr := a.isOtherEntity(ctx, id, solicitud.EstadoPendiente, e)
		switch {
		case checkErr != nil:
			httpx.Internal(w, r, checkErr)
		case other:
			otherEntity(w, e)
		default:
			conflict(w, "not_available", "La solicitud ya no está disponible: otro asesor la tomó.")
		}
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
// asesor de esa entidad (o Mixto) puede asumirla para que no quede huérfana.
//
// Las solicitudes que el asesor ya tiene a su nombre las puede retomar aunque
// después le hayan cambiado la entidad: son gestiones suyas ya empezadas y
// nadie más las podría terminar.
func (a *app) handleRetomar(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	ctx := r.Context()
	e, err := a.entityOf(ctx, c.UserID)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	_, err = a.take(ctx, c.UserID, "RETOMA", solicitud.EstadoRetomar, `
		UPDATE solicitudes_cancelacion s
		   SET estado_gestion = 'EN_GESTION', prev_estado = 'RETOMAR', assigned_agent_id = $1::bigint,
		       assigned_at = now(), last_activity_at = now()
		 WHERE s.id = $2::bigint AND s.estado_gestion = 'RETOMAR'
		   AND (s.assigned_agent_id = $1::bigint
		        OR (($3::bigint IS NULL OR s.operacion_id = $3::bigint)
		            AND (s.assigned_agent_id IS NULL
		                 OR NOT EXISTS (SELECT 1 FROM users u WHERE u.id = s.assigned_agent_id AND u.is_active))))
		RETURNING s.id`, c.UserID, id, e.id)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		other, checkErr := a.isOtherEntity(ctx, id, solicitud.EstadoRetomar, e)
		switch {
		case checkErr != nil:
			httpx.Internal(w, r, checkErr)
		case other:
			otherEntity(w, e)
		default:
			conflict(w, "not_available", "No puedes retomar esta solicitud: no está por retomar o está asignada a otro asesor.")
		}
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
