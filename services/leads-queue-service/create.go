package main

import (
	"net/http"

	"github.com/jackc/pgx/v5"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/db"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/formrules"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/solicitud"
)

const duplicateIndex = "solicitudes_duplicada_abierta_key"

// handleCreate registra una solicitud desde el formulario. Aplica las reglas de
// gobernanza, valida catálogos activos y bloquea duplicados abiertos.
func (a *app) handleCreate(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	var in formrules.Input
	if !httpx.Decode(w, r, &in) {
		return
	}
	ctx := r.Context()
	n, errs, err := formrules.Validate(ctx, a.pool, in, c.TiendaID)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if len(errs) > 0 {
		httpx.FieldErrors(w, errs)
		return
	}

	var id int64
	err = db.InTx(ctx, a.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `
			INSERT INTO solicitudes_cancelacion (
				regional_id, tienda_id, operacion_id, producto_id, nombre_cliente, tipo_documento_id,
				numero_documento, numero_contacto_1, numero_contacto_2, numero_qr, estado_gestion,
				habeas_data_notice_id, habeas_data_accepted_at, created_by_user_id)
			VALUES ($1::bigint, $2::bigint, $3::bigint, $4::bigint, $5, $6::bigint, $7, $8, $9, $10,
			        'PENDIENTE', $11::bigint, now(), $12::bigint)
			RETURNING id`,
			n.RegionalID, n.TiendaID, n.OperacionID, n.ProductoID, n.NombreCliente, n.TipoDocumentoID,
			n.NumeroDocumento, n.NumeroContacto1, n.NumeroContacto2, n.NumeroQR,
			n.HabeasDataNoticeID, c.UserID).Scan(&id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO gestion_historial (solicitud_id, agent_id, accion, estado_anterior, estado_nuevo, observacion)
			VALUES ($1::bigint, $2::bigint, 'CREACION', NULL, 'PENDIENTE', 'Solicitud registrada en tienda')`,
			id, c.UserID)
		return err
	})
	if name, dup := db.IsUniqueViolation(err); dup && name == duplicateIndex {
		var existing int64
		var estado string
		_ = a.pool.QueryRow(ctx, `
			SELECT id, estado_gestion FROM solicitudes_cancelacion
			 WHERE tipo_documento_id = $1::bigint AND numero_documento = $2
			   AND producto_id = $3::bigint AND operacion_id = $4::bigint AND estado_gestion <> 'GESTIONADO'
			 LIMIT 1`, n.TipoDocumentoID, n.NumeroDocumento, n.ProductoID, n.OperacionID).Scan(&existing, &estado)
		httpx.JSON(w, http.StatusConflict, map[string]any{"error": map[string]any{
			"code":         "duplicate_request",
			"message":      "Este cliente ya tiene una solicitud abierta para el mismo producto y operación. No se creó una nueva.",
			"solicitud_id": existing,
			"estado":       estado,
		}})
		return
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	a.queueCache.Clear()
	s, err := solicitud.Get(ctx, a.pool, id)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusCreated, map[string]any{"solicitud": s})
}
