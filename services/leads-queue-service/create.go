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
	"github.com/davidfa98/Tipificador_Tigo/services/shared/db"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/formrules"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/governance"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/solicitud"
)

// Regla de duplicados: un cliente (tipo y número de documento) solo puede
// tener una solicitud abierta a la vez, sin importar el producto, la operación
// o la tienda. Abierta es cualquier estado distinto de GESTIONADO: cuando la
// solicitud se cierra, el cliente se puede volver a registrar.
//
// La regla se revisa dentro de la transacción que abre la solicitud, con un
// candado por cliente para que dos registros simultáneos no pasen a la vez. El
// índice único solicitudes_cliente_abierta_key la respalda en la base.

// duplicateIndexes son los índices únicos cuya violación significa "el cliente
// ya tiene una solicitud abierta": el vigente y el de la versión anterior, que
// puede seguir en una base que todavía no termina de actualizarse.
var duplicateIndexes = []string{"solicitudes_cliente_abierta_key", "solicitudes_duplicada_abierta_key"}

// isDuplicateViolation indica si el error viene de uno de esos índices.
func isDuplicateViolation(err error) bool {
	name, dup := db.IsUniqueViolation(err)
	return dup && (name == duplicateIndexes[0] || name == duplicateIndexes[1])
}

// openRequest es lo que se informa de la solicitud abierta de un cliente.
type openRequest struct {
	ID        int64     `json:"id"`
	Estado    string    `json:"estado_gestion"`
	CreatedAt time.Time `json:"created_at"`
}

// errClientHasOpen indica que el cliente ya tiene una solicitud abierta.
type errClientHasOpen struct{ open openRequest }

func (e *errClientHasOpen) Error() string {
	return fmt.Sprintf("el cliente ya tiene abierta la solicitud %d", e.open.ID)
}

// lockClient hace que las operaciones que abren una solicitud del mismo
// cliente pasen de una en una. El candado se suelta al terminar la transacción.
func lockClient(ctx context.Context, tx pgx.Tx, tipoDocumentoID int64, numeroDocumento string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1::text, 0))`,
		fmt.Sprintf("solicitud-cliente:%d:%s", tipoDocumentoID, numeroDocumento))
	return err
}

// findOpen devuelve la solicitud abierta más antigua del cliente, sin contar
// exceptID, o nil si no tiene ninguna.
func findOpen(ctx context.Context, q formrules.Querier, tipoDocumentoID int64, numeroDocumento string, exceptID int64) (*openRequest, error) {
	var o openRequest
	err := q.QueryRow(ctx, `
		SELECT id, estado_gestion, created_at FROM solicitudes_cancelacion
		 WHERE tipo_documento_id = $1::bigint AND numero_documento = $2
		   AND estado_gestion <> 'GESTIONADO' AND id <> $3::bigint
		 ORDER BY created_at ASC, id ASC
		 LIMIT 1`, tipoDocumentoID, numeroDocumento, exceptID).Scan(&o.ID, &o.Estado, &o.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &o, nil
}

// createSolicitud guarda la solicitud y su primer registro de historial. Si el
// cliente ya tiene una solicitud abierta no guarda nada y devuelve
// *errClientHasOpen con los datos de esa solicitud.
func (a *app) createSolicitud(ctx context.Context, n formrules.Normalized, userID int64) (int64, error) {
	var id int64
	err := db.InTx(ctx, a.pool, func(tx pgx.Tx) error {
		if err := lockClient(ctx, tx, n.TipoDocumentoID, n.NumeroDocumento); err != nil {
			return err
		}
		open, err := findOpen(ctx, tx, n.TipoDocumentoID, n.NumeroDocumento, 0)
		if err != nil {
			return err
		}
		if open != nil {
			return &errClientHasOpen{open: *open}
		}
		if err := tx.QueryRow(ctx, `
			INSERT INTO solicitudes_cancelacion (
				regional_id, tienda_id, operacion_id, producto_id, nombre_cliente, tipo_documento_id,
				numero_documento, numero_contacto_1, numero_contacto_2, numero_qr, estado_gestion,
				created_by_user_id)
			VALUES ($1::bigint, $2::bigint, $3::bigint, $4::bigint, $5, $6::bigint, $7, $8, $9, $10,
			        'PENDIENTE', $11::bigint)
			RETURNING id`,
			n.RegionalID, n.TiendaID, n.OperacionID, n.ProductoID, n.NombreCliente, n.TipoDocumentoID,
			n.NumeroDocumento, n.NumeroContacto1, n.NumeroContacto2, n.NumeroQR, userID).Scan(&id); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO gestion_historial (solicitud_id, agent_id, accion, estado_anterior, estado_nuevo, observacion)
			VALUES ($1::bigint, $2::bigint, 'CREACION', NULL, 'PENDIENTE', 'Solicitud registrada en tienda')`,
			id, userID)
		return err
	})
	if isDuplicateViolation(err) {
		// Otro registro del mismo cliente entró sin pasar por el candado (por
		// ejemplo, desde la versión anterior durante un despliegue).
		open, findErr := findOpen(ctx, a.pool, n.TipoDocumentoID, n.NumeroDocumento, 0)
		if findErr != nil {
			return 0, findErr
		}
		if open == nil {
			return 0, err
		}
		return 0, &errClientHasOpen{open: *open}
	}
	return id, err
}

// handleCreate registra una solicitud desde el formulario. Aplica las reglas de
// gobernanza, valida catálogos activos y no deja registrar a un cliente que ya
// tiene una solicitud abierta.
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

	id, err := a.createSolicitud(ctx, n, c.UserID)
	var dup *errClientHasOpen
	if errors.As(err, &dup) {
		httpx.JSON(w, http.StatusConflict, map[string]any{"error": map[string]any{
			"code":         "duplicate_request",
			"message":      "Este cliente ya tiene una solicitud abierta. No se registró otra.",
			"solicitud_id": dup.open.ID,
			"estado":       dup.open.Estado,
			"created_at":   dup.open.CreatedAt,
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

// handleOpenRequest le dice al formulario si el cliente ya tiene una solicitud
// abierta, para avisar antes de llenar el resto de los datos. Es solo una
// ayuda: quien decide es handleCreate al guardar.
func (a *app) handleOpenRequest(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	errs := map[string]string{}
	tipo, err := strconv.ParseInt(query.Get("tipo_documento_id"), 10, 64)
	if err != nil || tipo <= 0 {
		errs["tipo_documento_id"] = "Selecciona un valor."
	}
	doc := governance.NormalizeDocument(query.Get("numero_documento"))
	if doc == "" || len(doc) > 20 {
		errs["numero_documento"] = "Escribe el número de documento."
	}
	if len(errs) > 0 {
		httpx.FieldErrors(w, errs)
		return
	}
	open, err := findOpen(r.Context(), a.pool, tipo, doc, 0)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"abierta": open})
}
