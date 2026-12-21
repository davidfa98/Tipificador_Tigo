package main

import (
	"context"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/db"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/scope"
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
	// EntidadID y Entidad dicen de qué entidad es la cola que se muestra: la
	// del asesor. Sin EntidadID la cola es la de todas las operaciones, que es
	// la que ve el Administrador.
	EntidadID *int64 `json:"entidad_id"`
	Entidad   string `json:"entidad"`
	// Aviso explica por qué la cola sale vacía cuando el usuario no tiene
	// alcance: un asesor al que todavía no le han asignado entidad.
	Aviso string `json:"aviso,omitempty"`
}

// handleQueue lista la cola de pendientes en orden FIFO estricto: primero la
// solicitud más antigua. Cada asesor ve solo las solicitudes de su entidad.
// Los datos del cliente van ocultos: el asesor los ve completos cuando toma la
// solicitud.
//
// Todos los asesores consultan la cola cada pocos segundos, así que se
// comparte una copia en caché de vida muy corta por alcance, ya serializada.
// Si varios la piden a la vez cuando no está, la base recibe una sola
// consulta. Y a quien ya tiene esa misma versión (If-None-Match) se le
// responde 304 sin cuerpo.
func (a *app) handleQueue(w http.ResponseWriter, r *http.Request) {
	sc, err := a.scopeOf(r)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	f := sc.Solicitudes()
	snap := queueSnapshot{Items: []solicitud.Solicitud{}, EntidadID: f.OperacionID, Entidad: sc.EntityLabel()}
	if f.None {
		// Sin alcance no se consulta nada: la cola sale vacía, con el motivo.
		snap.Aviso = sc.Unassigned()
		httpx.JSON(w, http.StatusOK, snap)
		return
	}
	enc, err := a.queueCache.Load(r.Context(), "cola:"+f.Key(), func(ctx context.Context) (httpx.Encoded, error) {
		where, args := f.Where("s", 2)
		items, err := solicitud.List(ctx, a.pool, a.cipher,
			" WHERE s.estado_gestion = 'PENDIENTE'"+where+" ORDER BY s.created_at ASC, s.id ASC LIMIT $1::int",
			append([]any{a.queueMaxItems}, args...)...)
		if err != nil {
			return httpx.Encoded{}, err
		}
		snap.Items = solicitud.MaskAll(items)
		// Si la página no se llenó, ya se tienen todas las pendientes: el
		// total es lo que llegó y no hace falta contarlas en la base. Solo con
		// la página llena puede haber más, y entonces se cuentan (con el
		// índice de pendientes, sin visitar la tabla).
		if len(items) < a.queueMaxItems {
			snap.Total = int64(len(items))
			return httpx.Encode(snap)
		}
		where, args = f.Where("s", 1)
		if err := a.pool.QueryRow(ctx,
			"SELECT count(*) FROM solicitudes_cancelacion s WHERE s.estado_gestion = 'PENDIENTE'"+where,
			args...).Scan(&snap.Total); err != nil {
			return httpx.Encoded{}, err
		}
		return httpx.Encode(snap)
	})
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	httpx.WriteEncoded(w, r, enc, httpx.CacheNoStore)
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

// nextPendingSQL arma la consulta que elige, y bloquea, la solicitud pendiente
// más antigua dentro del alcance. El filtro añade solo las condiciones que
// aplican: con entidad la resuelve el índice solicitudes_cola_entidad_idx y
// sin ella solicitudes_cola_fifo_idx, los dos ya ordenados por antigüedad, así
// que no hay que ordenar la cola para sacar la primera. extra son condiciones
// adicionales; los parámetros del filtro empiezan en first.
func nextPendingSQL(f scope.Filter, extra string, first int) (string, []any) {
	where, args := f.Where("p", first)
	return `
		SELECT p.id FROM solicitudes_cancelacion p
		 WHERE p.estado_gestion = 'PENDIENTE'` + where + extra + `
		 ORDER BY p.created_at ASC, p.id ASC
		 FOR UPDATE OF p SKIP LOCKED
		 LIMIT 1`, args
}

// takeNext es la toma automática: asigna de forma atómica la solicitud
// pendiente más antigua dentro del alcance del asesor (su entidad). FOR UPDATE
// SKIP LOCKED evita que dos asesores reciban la misma solicitud y que uno
// espere al otro: cada uno obtiene la siguiente más antigua disponible.
//
// Las solicitudes que el mismo asesor acaba de devolver a la cola se saltan
// durante un rato, para que al devolver una reciba otra distinta y la devuelta
// le llegue a otro asesor. Si no queda ninguna otra pendiente, se le asigna
// igual: la cola nunca se queda con una solicitud sin atender por esta regla.
func (a *app) takeNext(ctx context.Context, agentID int64, f scope.Filter) (int64, error) {
	if f.None {
		return 0, pgx.ErrNoRows
	}
	const tomar = `
		UPDATE solicitudes_cancelacion s
		   SET estado_gestion = 'EN_GESTION', prev_estado = 'PENDIENTE', assigned_agent_id = $1::bigint,
		       assigned_at = now(), last_activity_at = now()
		  FROM siguiente
		 WHERE s.id = siguiente.id
		RETURNING s.id`
	siguiente, args := nextPendingSQL(f, `
		   AND NOT EXISTS (
		         SELECT 1 FROM gestion_historial h
		          WHERE h.solicitud_id = p.id AND h.agent_id = $1::bigint AND h.accion = 'DEVOLUCION'
		            AND h.created_at > now() - make_interval(secs => $2::int))`, 3)
	id, err := a.take(ctx, agentID, "TOMA_AUTOMATICA", solicitud.EstadoPendiente,
		"WITH siguiente AS ("+siguiente+")"+tomar,
		append([]any{agentID, int(a.returnSkip.Seconds())}, args...)...)
	if !errors.Is(err, pgx.ErrNoRows) {
		return id, err
	}
	siguiente, args = nextPendingSQL(f, "", 2)
	return a.take(ctx, agentID, "TOMA_AUTOMATICA", solicitud.EstadoPendiente,
		"WITH siguiente AS ("+siguiente+")"+tomar, append([]any{agentID}, args...)...)
}

func (a *app) handleTakeNext(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	sc, err := a.scopeOf(r)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if unassigned(w, sc) {
		return
	}
	f := sc.Solicitudes()
	id, err := a.takeNext(r.Context(), c.UserID, f)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		msg := "No hay solicitudes pendientes en la cola."
		if f.OperacionID != nil {
			msg = "No hay solicitudes pendientes de " + sc.EntityLabel() + " en la cola."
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

// handleTakeManual es la toma manual: el asesor elige una solicitud de la cola
// de su entidad. La condición estado_gestion = 'PENDIENTE' en el UPDATE la
// hace atómica, y el filtro de alcance impide tomar una solicitud de otra
// entidad aunque se pida por su número: se responde como si no existiera.
func (a *app) handleTakeManual(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	ctx := r.Context()
	sc, err := a.scopeOf(r)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if unassigned(w, sc) {
		return
	}
	f := sc.Solicitudes()
	where, args := f.Where("s", 3)
	_, err = a.take(ctx, c.UserID, "TOMA_MANUAL", solicitud.EstadoPendiente, `
		UPDATE solicitudes_cancelacion s
		   SET estado_gestion = 'EN_GESTION', prev_estado = 'PENDIENTE', assigned_agent_id = $1::bigint,
		       assigned_at = now(), last_activity_at = now()
		 WHERE s.id = $2::bigint AND s.estado_gestion = 'PENDIENTE'`+where+`
		RETURNING s.id`, append([]any{c.UserID, id}, args...)...)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		a.notTaken(w, r, id, f, "La solicitud ya no está disponible: otro asesor la tomó.")
	case isOneActiveViolation(err):
		busy(w)
	case err != nil:
		httpx.Internal(w, r, err)
	default:
		a.respondTaken(w, r, id)
	}
}

// notTaken responde cuando una toma no encontró la solicitud: 404 si no existe
// o está fuera del alcance del asesor, y 409 con el motivo si existe pero no
// está disponible.
func (a *app) notTaken(w http.ResponseWriter, r *http.Request, id int64, f scope.Filter, unavailable string) {
	ok, err := a.visible(r.Context(), id, f)
	switch {
	case err != nil:
		httpx.Internal(w, r, err)
	case !ok:
		notFound(w)
	default:
		conflict(w, "not_available", unavailable)
	}
}

// handleRetomar pasa a EN_GESTION una solicitud en RETOMAR de la entidad del
// asesor. La retoma el asesor asignado. Cualquier otro asesor de esa entidad
// puede asumirla, para que no quede huérfana, si no tiene asignado o si quien
// la tenía ya no puede terminarla: está inactivo o ya no atiende esa entidad
// (lo pasaron a otra).
//
// El filtro de alcance aplica también a las que el asesor tiene a su nombre:
// si lo pasan de Coltel a Tigo deja de ver las de Coltel, y las asume otro
// asesor de Coltel.
func (a *app) handleRetomar(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	ctx := r.Context()
	sc, err := a.scopeOf(r)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if unassigned(w, sc) {
		return
	}
	f := sc.Solicitudes()
	where, args := f.Where("s", 5)
	_, err = a.take(ctx, c.UserID, "RETOMA", solicitud.EstadoRetomar, `
		UPDATE solicitudes_cancelacion s
		   SET estado_gestion = 'EN_GESTION', prev_estado = 'RETOMAR', assigned_agent_id = $1::bigint,
		       assigned_at = now(), last_activity_at = now()
		 WHERE s.id = $2::bigint AND s.estado_gestion = 'RETOMAR'`+where+`
		   AND (s.assigned_agent_id = $1::bigint
		        OR s.assigned_agent_id IS NULL
		        OR NOT EXISTS (
		             SELECT 1 FROM users u
		              WHERE u.id = s.assigned_agent_id AND u.is_active
		                AND (NOT (u.role = ANY($3::text[]))
		                     OR u.entidad_id = s.operacion_id
		                     OR (u.entidad_id IS NULL AND $4::boolean))))
		RETURNING s.id`, append([]any{c.UserID, id, auth.RolesWithEntidad, a.mixto}, args...)...)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		a.notTaken(w, r, id, f, "No puedes retomar esta solicitud: no está por retomar o está asignada a otro asesor.")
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
