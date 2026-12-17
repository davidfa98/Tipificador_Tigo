package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/db"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/governance"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/pii"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/scope"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/solicitud"
)

func notMine(w http.ResponseWriter) {
	conflict(w, "not_in_progress", "Esta solicitud ya no está en gestión a tu nombre. Puede haberse liberado por inactividad.")
}

// observation normaliza y valida una observación. required exige el mínimo.
func observation(raw string, required bool) (string, string) {
	obs := governance.NormalizeObservation(raw)
	n := utf8.RuneCountInString(obs)
	if n > governance.ObservationMaxLen {
		return "", "La observación no puede superar 2000 caracteres."
	}
	if required && n < governance.ObservationMinLen {
		return "", "Escribe una observación clara (mínimo 5 caracteres)."
	}
	return obs, ""
}

// handleMine entrega el tablero del asesor: su gestión en curso, sus
// solicitudes por retomar, su resumen del día y la entidad que atiende. La
// gestión en curso va con los datos completos del cliente, porque el asesor
// los necesita para llamarlo; las que están por retomar van ocultas hasta que
// las retome.
//
// Las solicitudes por retomar se limitan a la entidad del asesor. La gestión
// en curso no: es la que tiene abierta en este momento y la puede terminar
// aunque le acaben de cambiar la entidad; si no, se libera sola por
// inactividad.
func (a *app) handleMine(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	ctx := r.Context()

	sc, err := a.scopeOf(r)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	f := sc.Solicitudes()
	actuales, err := solicitud.List(ctx, a.pool, a.cipher,
		" WHERE s.estado_gestion = 'EN_GESTION' AND s.assigned_agent_id = $1::bigint LIMIT 1", c.UserID)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	var actual *solicitud.Solicitud
	historial := []solicitud.HistoryEntry{}
	if len(actuales) == 1 {
		actual = &actuales[0]
		if historial, err = solicitud.History(ctx, a.pool, actual.ID); err != nil {
			httpx.Internal(w, r, err)
			return
		}
	}
	where, args := f.Where("s", 2)
	porRetomar, err := solicitud.List(ctx, a.pool, a.cipher, `
		 WHERE s.estado_gestion = 'RETOMAR' AND s.assigned_agent_id = $1::bigint`+where+`
		 ORDER BY s.created_at ASC, s.id ASC LIMIT 100`, append([]any{c.UserID}, args...)...)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	var cierres, seguimientos int64
	if err := a.pool.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE accion = 'CIERRE'), count(*) FILTER (WHERE accion = 'SEGUIMIENTO')
		  FROM gestion_historial
		 WHERE agent_id = $1::bigint AND created_at >= $2::timestamptz AND accion IN ('CIERRE', 'SEGUIMIENTO')`,
		c.UserID, a.startOfToday()).Scan(&cierres, &seguimientos); err != nil {
		httpx.Internal(w, r, err)
		return
	}
	out := map[string]any{
		"actual":      actual,
		"historial":   historial,
		"por_retomar": solicitud.MaskAll(porRetomar),
		"resumen_hoy": map[string]int64{
			"cerradas": cierres, "seguimientos": seguimientos, "por_retomar": int64(len(porRetomar)),
		},
		"abandono_minutos": int(a.abandonAfter.Minutes()),
		"entidad_id":       f.OperacionID,
		"entidad":          sc.EntityLabel(),
	}
	// Un asesor sin entidad asignada no alcanza nada: se le explica por qué.
	if msg := sc.Unassigned(); msg != "" {
		out["aviso"] = msg
	}
	// La interfaz la consulta cada 30 segundos: si nada cambió responde 304 y
	// no viajan otra vez los datos del cliente.
	httpx.JSONRevalidated(w, r, out, httpx.CacheNoStore)
}

// handleHeartbeat marca actividad en la gestión abierta para que no se libere
// mientras el asesor sigue trabajando en ella.
func (a *app) handleHeartbeat(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	tag, err := a.pool.Exec(r.Context(), `
		UPDATE solicitudes_cancelacion SET last_activity_at = now()
		 WHERE id = $1::bigint AND estado_gestion = 'EN_GESTION' AND assigned_agent_id = $2::bigint`, id, c.UserID)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if tag.RowsAffected() == 0 {
		notMine(w)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleSaveProgress guarda las observaciones sin cerrar la gestión.
func (a *app) handleSaveProgress(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	var in struct {
		Observacion string `json:"observacion"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	obs, msg := observation(in.Observacion, true)
	if msg != "" {
		httpx.FieldErrors(w, map[string]string{"observacion": msg})
		return
	}
	ctx := r.Context()
	err := db.InTx(ctx, a.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE solicitudes_cancelacion SET observaciones_gestion = $3, last_activity_at = now()
			 WHERE id = $1::bigint AND estado_gestion = 'EN_GESTION' AND assigned_agent_id = $2::bigint`,
			id, c.UserID, obs)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return pgx.ErrNoRows
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO gestion_historial (solicitud_id, agent_id, accion, estado_anterior, estado_nuevo, observacion)
			VALUES ($1::bigint, $2::bigint, 'ACTUALIZACION', 'EN_GESTION', 'EN_GESTION', $3)`, id, c.UserID, obs)
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		notMine(w)
		return
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	a.respondTaken(w, r, id)
}

// handleReturn devuelve de inmediato la gestión en curso, sin esperar la
// liberación por inactividad. Hace lo mismo que esa liberación: una solicitud
// tomada de la cola vuelve a PENDIENTE sin asesor y conserva su created_at,
// así que recupera su lugar en la cola FIFO y cualquier asesor puede tomarla;
// una que se había retomado vuelve a RETOMAR a nombre del mismo asesor. El
// motivo es obligatorio y queda en el historial.
func (a *app) handleReturn(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	var in struct {
		Observacion string `json:"observacion"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	obs, msg := observation(in.Observacion, true)
	if msg != "" {
		httpx.FieldErrors(w, map[string]string{"observacion": msg})
		return
	}
	destino, err := a.returnToQueue(r.Context(), c.UserID, id, obs)
	if errors.Is(err, pgx.ErrNoRows) {
		notMine(w)
		return
	}
	if db.IsCheckViolation(err) {
		// La base todavía no acepta la acción DEVOLUCION (esquema anterior).
		httpx.Error(w, http.StatusServiceUnavailable, "schema_outdated",
			"Falta actualizar la base de datos para devolver solicitudes. Avisa al administrador: debe ejecutar database/schema.sql.")
		return
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"id": id, "estado_gestion": destino})
}

// returnToQueue ejecuta la devolución y deja el rastro en el historial.
// Devuelve el estado en el que quedó la solicitud, o pgx.ErrNoRows si no está
// en gestión a nombre del asesor.
func (a *app) returnToQueue(ctx context.Context, agentID, id int64, obs string) (string, error) {
	var destino string
	err := db.InTx(ctx, a.pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			UPDATE solicitudes_cancelacion s
			   SET estado_gestion = COALESCE(s.prev_estado, 'PENDIENTE'),
			       prev_estado = NULL,
			       assigned_agent_id = CASE WHEN s.prev_estado = 'RETOMAR' THEN s.assigned_agent_id END,
			       assigned_at = CASE WHEN s.prev_estado = 'RETOMAR' THEN s.assigned_at END,
			       last_activity_at = now()
			 WHERE s.id = $1::bigint AND s.estado_gestion = 'EN_GESTION' AND s.assigned_agent_id = $2::bigint
			RETURNING s.estado_gestion`, id, agentID).Scan(&destino)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO gestion_historial (solicitud_id, agent_id, accion, estado_anterior, estado_nuevo, observacion)
			VALUES ($1::bigint, $2::bigint, 'DEVOLUCION', 'EN_GESTION', $3, $4)`, id, agentID, destino, obs)
		return err
	})
	if err == nil {
		a.queueCache.Clear()
		a.summaryCache.Clear()
	}
	return destino, err
}

// handleClose registra el resultado de la gestión. El resultado elegido define
// si la solicitud queda GESTIONADO (cierre) o RETOMAR (requiere otra gestión).
func (a *app) handleClose(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	var in struct {
		ResultadoID int64  `json:"resultado_id"`
		MotivoID    *int64 `json:"motivo_id"`
		Observacion string `json:"observacion"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	ctx := r.Context()
	errs := map[string]string{}
	obs, msg := observation(in.Observacion, true)
	if msg != "" {
		errs["observacion"] = msg
	}

	var estadoNuevo *string
	err := a.pool.QueryRow(ctx, `
		SELECT estado_resultante FROM catalog_items
		 WHERE id = $1::bigint AND catalog_type = 'RESULTADO_GESTION' AND is_active`, in.ResultadoID).Scan(&estadoNuevo)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		errs["resultado_id"] = "Selecciona un resultado del catálogo activo."
	case err != nil:
		httpx.Internal(w, r, err)
		return
	case estadoNuevo == nil:
		errs["resultado_id"] = "El resultado no tiene un estado configurado. Avisa a tu supervisor."
	}
	if in.MotivoID != nil {
		var okMotivo bool
		if err := a.pool.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM catalog_items
			                WHERE id = $1::bigint AND catalog_type = 'MOTIVO_CANCELACION' AND is_active)`,
			*in.MotivoID).Scan(&okMotivo); err != nil {
			httpx.Internal(w, r, err)
			return
		}
		if !okMotivo {
			errs["motivo_id"] = "Selecciona un motivo del catálogo activo."
		}
	}
	if len(errs) > 0 {
		httpx.FieldErrors(w, errs)
		return
	}

	accion := "CIERRE"
	if *estadoNuevo == solicitud.EstadoRetomar {
		accion = "SEGUIMIENTO"
	}
	err = db.InTx(ctx, a.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE solicitudes_cancelacion
			   SET estado_gestion = $3, prev_estado = NULL, resultado_id = $4::bigint, motivo_id = $5::bigint,
			       observaciones_gestion = $6, last_activity_at = now(),
			       managed_at = CASE WHEN $3 = 'GESTIONADO' THEN now() ELSE NULL END
			 WHERE id = $1::bigint AND estado_gestion = 'EN_GESTION' AND assigned_agent_id = $2::bigint`,
			id, c.UserID, *estadoNuevo, in.ResultadoID, in.MotivoID, obs)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return pgx.ErrNoRows
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO gestion_historial (solicitud_id, agent_id, accion, estado_anterior, estado_nuevo,
			                               resultado_id, motivo_id, observacion)
			VALUES ($1::bigint, $2::bigint, $3, 'EN_GESTION', $4, $5::bigint, $6::bigint, $7)`,
			id, c.UserID, accion, *estadoNuevo, in.ResultadoID, in.MotivoID, obs)
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		notMine(w)
		return
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	a.summaryCache.Clear()
	a.respondTaken(w, r, id)
}

// errNotVisible indica que la solicitud no existe o está fuera del alcance del
// asesor (es de otra entidad). Para él las dos cosas son lo mismo.
var errNotVisible = errors.New("la solicitud no existe o está fuera del alcance")

// handleReopen reabre una solicitud GESTIONADO para una gestión adicional
// (por ejemplo, si algo quedó mal en la gestión). Queda en RETOMAR a nombre
// del asesor que la reabre, con observación obligatoria. El asesor solo reabre
// solicitudes de su entidad: una de otra se responde como no encontrada.
func (a *app) handleReopen(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	var in struct {
		Observacion string `json:"observacion"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	obs, msg := observation(in.Observacion, true)
	if msg != "" {
		httpx.FieldErrors(w, map[string]string{"observacion": msg})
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
	err = a.reopen(r.Context(), c.UserID, sc.Solicitudes(), id, obs)
	var dup *errClientHasOpen
	switch {
	case errors.Is(err, errNotVisible):
		notFound(w)
	case errors.Is(err, pgx.ErrNoRows):
		conflict(w, "not_reopenable", "Solo se pueden reabrir solicitudes en estado Gestionado.")
	case errors.As(err, &dup):
		conflict(w, "duplicate_request", fmt.Sprintf(
			"El cliente ya tiene otra solicitud abierta, la #%d. Gestiona esa en lugar de reabrir esta.", dup.open.ID))
	case isDuplicateViolation(err):
		conflict(w, "duplicate_request", "El cliente ya tiene otra solicitud abierta. Gestiona esa en lugar de reabrir esta.")
	case err != nil:
		httpx.Internal(w, r, err)
	default:
		a.summaryCache.Clear()
		a.respondTaken(w, r, id)
	}
}

// reopen pasa una solicitud GESTIONADO a RETOMAR a nombre del asesor. Devuelve
// errNotVisible si la solicitud no existe o está fuera del alcance f (es de
// otra entidad), pgx.ErrNoRows si no está cerrada y *errClientHasOpen si el
// cliente ya tiene otra solicitud abierta: reabrir vuelve a dejar la solicitud
// abierta, así que aplica la misma regla del registro.
func (a *app) reopen(ctx context.Context, agentID int64, f scope.Filter, id int64, obs string) error {
	return db.InTx(ctx, a.pool, func(tx pgx.Tx) error {
		var tipoDocumentoID, operacionID, regionalID, tiendaID int64
		var guardado, estado string
		var entidadCallID *int64
		err := tx.QueryRow(ctx, `
			SELECT tipo_documento_id, numero_documento, operacion_id, regional_id, tienda_id, estado_gestion,
			       entidad_call_id
			  FROM solicitudes_cancelacion WHERE id = $1::bigint`, id).
			Scan(&tipoDocumentoID, &guardado, &operacionID, &regionalID, &tiendaID, &estado, &entidadCallID)
		if errors.Is(err, pgx.ErrNoRows) ||
			(err == nil && !f.Covers(operacionID, regionalID, tiendaID, entidadCallID)) {
			return errNotVisible
		}
		if err != nil {
			return err
		}
		if estado != solicitud.EstadoGestionado {
			return pgx.ErrNoRows
		}
		documento, err := a.cipher.Decrypt(pii.Document, guardado)
		if err != nil {
			return err
		}
		cl := a.clientOf(tipoDocumentoID, documento)
		if err := lockClient(ctx, tx, cl); err != nil {
			return err
		}
		other, err := findOpen(ctx, tx, cl, id)
		if err != nil {
			return err
		}
		if other != nil {
			return &errClientHasOpen{open: *other}
		}
		// Si la solicitud todavía no tenía huella de documento (una fila
		// anterior al cifrado), se le pone ahora: al reabrirla vuelve a contar
		// para la regla de duplicados.
		tag, err := tx.Exec(ctx, `
			UPDATE solicitudes_cancelacion
			   SET estado_gestion = 'RETOMAR', prev_estado = NULL, assigned_agent_id = $2::bigint,
			       assigned_at = now(), managed_at = NULL,
			       numero_documento_hash = COALESCE(numero_documento_hash, $3)
			 WHERE id = $1::bigint AND estado_gestion = 'GESTIONADO'`, id, agentID, cl.hash)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return pgx.ErrNoRows
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO gestion_historial (solicitud_id, agent_id, accion, estado_anterior, estado_nuevo, observacion)
			VALUES ($1::bigint, $2::bigint, 'REAPERTURA', 'GESTIONADO', 'RETOMAR', $3)`, id, agentID, obs)
		return err
	})
}
