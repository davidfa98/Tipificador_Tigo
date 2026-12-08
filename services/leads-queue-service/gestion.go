package main

import (
	"errors"
	"net/http"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/db"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/governance"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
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
// solicitudes por retomar y su resumen del día.
func (a *app) handleMine(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	ctx := r.Context()

	actuales, err := solicitud.List(ctx, a.pool,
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
	porRetomar, err := solicitud.List(ctx, a.pool, `
		 WHERE s.estado_gestion = 'RETOMAR' AND s.assigned_agent_id = $1::bigint
		 ORDER BY s.created_at ASC, s.id ASC LIMIT 100`, c.UserID)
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
	httpx.JSON(w, http.StatusOK, map[string]any{
		"actual":      actual,
		"historial":   historial,
		"por_retomar": porRetomar,
		"resumen_hoy": map[string]int64{
			"cerradas": cierres, "seguimientos": seguimientos, "por_retomar": int64(len(porRetomar)),
		},
		"abandono_minutos": int(a.abandonAfter.Minutes()),
	})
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

// handleReopen reabre una solicitud GESTIONADO para una gestión adicional
// (por ejemplo, si algo quedó mal en la gestión). Queda en RETOMAR a nombre
// del asesor que la reabre, con observación obligatoria.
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
	ctx := r.Context()
	err := db.InTx(ctx, a.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE solicitudes_cancelacion
			   SET estado_gestion = 'RETOMAR', prev_estado = NULL, assigned_agent_id = $2::bigint,
			       assigned_at = now(), managed_at = NULL
			 WHERE id = $1::bigint AND estado_gestion = 'GESTIONADO'`, id, c.UserID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return pgx.ErrNoRows
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO gestion_historial (solicitud_id, agent_id, accion, estado_anterior, estado_nuevo, observacion)
			VALUES ($1::bigint, $2::bigint, 'REAPERTURA', 'GESTIONADO', 'RETOMAR', $3)`, id, c.UserID, obs)
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		conflict(w, "not_reopenable", "Solo se pueden reabrir solicitudes en estado Gestionado.")
		return
	}
	if name, dup := db.IsUniqueViolation(err); dup && name == duplicateIndex {
		conflict(w, "duplicate_request", "El cliente ya tiene otra solicitud abierta para el mismo producto y operación. Gestiona esa solicitud.")
		return
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	a.summaryCache.Clear()
	a.respondTaken(w, r, id)
}
