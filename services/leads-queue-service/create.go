package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/db"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/formrules"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/governance"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/pii"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/solicitud"
)

// Regla de duplicados: un cliente (tipo y número de documento) solo puede
// tener una solicitud abierta a la vez, sin importar el producto, la operación
// o la tienda. Abierta es cualquier estado distinto de GESTIONADO: cuando la
// solicitud se cierra, el cliente se puede volver a registrar.
//
// La regla se revisa dentro de la transacción que abre la solicitud, con un
// candado por cliente para que dos registros simultáneos no pasen a la vez. El
// documento se guarda cifrado, así que el cliente se identifica por la huella
// del documento: el índice único solicitudes_cliente_abierta_hash_key respalda
// la regla en la base.

// duplicateIndexes son los índices únicos cuya violación significa "el cliente
// ya tiene una solicitud abierta": el de la huella y los de versiones
// anteriores, que comparan el dato tal como está guardado y siguen cubriendo
// las filas que todavía no se han cifrado.
var duplicateIndexes = []string{
	"solicitudes_cliente_abierta_hash_key",
	"solicitudes_cliente_abierta_key",
	"solicitudes_duplicada_abierta_key",
}

// isDuplicateViolation indica si el error viene de uno de esos índices.
func isDuplicateViolation(err error) bool {
	name, dup := db.IsUniqueViolation(err)
	return dup && slices.Contains(duplicateIndexes, name)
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

// client identifica a un cliente para la regla de duplicados.
type client struct {
	tipoDocumentoID int64
	// documento es el número en claro; hash, su huella.
	documento string
	hash      string
}

func (a *app) clientOf(tipoDocumentoID int64, documento string) client {
	return client{tipoDocumentoID: tipoDocumentoID, documento: documento, hash: a.cipher.Index(pii.Document, documento)}
}

// lockClient hace que las operaciones que abren una solicitud del mismo
// cliente pasen de una en una. El candado se suelta al terminar la transacción.
func lockClient(ctx context.Context, tx pgx.Tx, cl client) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1::text, 0))`,
		fmt.Sprintf("solicitud-cliente:%d:%s", cl.tipoDocumentoID, cl.hash))
	return err
}

// findOpen devuelve la solicitud abierta más antigua del cliente, sin contar
// exceptID, o nil si no tiene ninguna. Busca por la huella del documento y,
// para las filas que todavía no se han cifrado, por el documento en claro.
func findOpen(ctx context.Context, q formrules.Querier, cl client, exceptID int64) (*openRequest, error) {
	var o openRequest
	err := q.QueryRow(ctx, `
		SELECT id, estado_gestion, created_at FROM solicitudes_cancelacion
		 WHERE tipo_documento_id = $1::bigint
		   AND (numero_documento_hash = $2
		        OR (numero_documento_hash IS NULL AND numero_documento = $3))
		   AND estado_gestion <> 'GESTIONADO' AND id <> $4::bigint
		 ORDER BY created_at ASC, id ASC
		 LIMIT 1`, cl.tipoDocumentoID, cl.hash, cl.documento, exceptID).Scan(&o.ID, &o.Estado, &o.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &o, nil
}

// protected son el documento y los teléfonos listos para guardar: cifrados y
// con su huella.
type protected struct {
	documento, documentoHash string
	contacto1, contacto1Hash string
	contacto2, contacto2Hash *string
	qr, qrHash               string
}

// protect cifra los datos del cliente y calcula sus huellas.
func (a *app) protect(documento, contacto1 string, contacto2 *string, qr string) (protected, error) {
	var p protected
	var err error
	if p.documento, err = a.cipher.Encrypt(pii.Document, documento); err != nil {
		return p, err
	}
	if p.contacto1, err = a.cipher.Encrypt(pii.Phone, contacto1); err != nil {
		return p, err
	}
	if p.contacto2, err = a.cipher.EncryptPtr(pii.Phone, contacto2); err != nil {
		return p, err
	}
	if p.qr, err = a.cipher.Encrypt(pii.Phone, qr); err != nil {
		return p, err
	}
	p.documentoHash = a.cipher.Index(pii.Document, documento)
	p.contacto1Hash = a.cipher.Index(pii.Phone, contacto1)
	p.contacto2Hash = a.cipher.IndexPtr(pii.Phone, contacto2)
	p.qrHash = a.cipher.Index(pii.Phone, qr)
	return p, nil
}

// createSolicitud guarda la solicitud y su primer registro de historial, con
// el documento y los teléfonos cifrados. Si el cliente ya tiene una solicitud
// abierta no guarda nada y devuelve *errClientHasOpen con los datos de esa
// solicitud.
func (a *app) createSolicitud(ctx context.Context, n formrules.Normalized, userID int64) (int64, error) {
	cl := a.clientOf(n.TipoDocumentoID, n.NumeroDocumento)
	data, err := a.protect(n.NumeroDocumento, n.NumeroContacto1, n.NumeroContacto2, n.NumeroQR)
	if err != nil {
		return 0, err
	}
	var id int64
	err = db.InTx(ctx, a.pool, func(tx pgx.Tx) error {
		if err := lockClient(ctx, tx, cl); err != nil {
			return err
		}
		open, err := findOpen(ctx, tx, cl, 0)
		if err != nil {
			return err
		}
		if open != nil {
			return &errClientHasOpen{open: *open}
		}
		if err := tx.QueryRow(ctx, `
			INSERT INTO solicitudes_cancelacion (
				regional_id, tienda_id, operacion_id, producto_id, nombre_cliente, tipo_documento_id,
				numero_documento, numero_documento_hash, numero_contacto_1, numero_contacto_1_hash,
				numero_contacto_2, numero_contacto_2_hash, numero_qr, numero_qr_hash, estado_gestion,
				created_by_user_id, motivo_escalamiento_id, motivo_escalamiento_otro)
			VALUES ($1::bigint, $2::bigint, $3::bigint, $4::bigint, $5, $6::bigint,
			        $7, $8, $9, $10, $11, $12, $13, $14, 'PENDIENTE', $15::bigint, $16::bigint, $17)
			RETURNING id`,
			n.RegionalID, n.TiendaID, n.OperacionID, n.ProductoID, n.NombreCliente, n.TipoDocumentoID,
			data.documento, data.documentoHash, data.contacto1, data.contacto1Hash,
			data.contacto2, data.contacto2Hash, data.qr, data.qrHash, userID,
			n.MotivoEscalamientoID, n.MotivoEscalamientoOtro).Scan(&id); err != nil {
			return err
		}
		// El motivo queda también en el historial, con el texto que tenía el
		// catálogo ese día.
		_, err = tx.Exec(ctx, `
			INSERT INTO gestion_historial (solicitud_id, agent_id, accion, estado_anterior, estado_nuevo, observacion)
			SELECT $1::bigint, $2::bigint, 'CREACION', NULL, 'PENDIENTE',
			       'Solicitud registrada en tienda. Motivo de escalamiento: ' || c.label
			       || COALESCE(' (' || $4::text || ')', '')
			  FROM catalog_items c WHERE c.id = $3::bigint`,
			id, userID, n.MotivoEscalamientoID, n.MotivoEscalamientoOtro)
		return err
	})
	if isDuplicateViolation(err) {
		// Otro registro del mismo cliente entró sin pasar por el candado (por
		// ejemplo, desde la versión anterior durante un despliegue).
		open, findErr := findOpen(ctx, a.pool, cl, 0)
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

// tooFast responde 429 cuando un usuario supera su límite por minuto.
func tooFast(w http.ResponseWriter, msg string) {
	w.Header().Set("Retry-After", "60")
	httpx.Error(w, http.StatusTooManyRequests, "too_many_requests", msg)
}

// handleCreate registra una solicitud desde el formulario. Aplica las reglas de
// gobernanza, valida catálogos activos y no deja registrar a un cliente que ya
// tiene una solicitud abierta. Cualquier asesor registra solicitudes de
// cualquier operación: la entidad del usuario solo cuenta para gestionar.
func (a *app) handleCreate(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	// Límite de envíos por usuario y por minuto: una persona no registra tan
	// rápido; un automatismo sí.
	if !a.formLimiter.Allow(strconv.FormatInt(c.UserID, 10)) {
		tooFast(w, "Estás registrando demasiado rápido. Espera un minuto e intenta de nuevo.")
		return
	}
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
	s, err := solicitud.Get(ctx, a.pool, a.cipher, id)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	// La confirmación vuelve con los datos ocultos: quien registra ya los
	// digitó y no necesita que viajen de regreso a su navegador.
	httpx.JSON(w, http.StatusCreated, map[string]any{"solicitud": s.Masked()})
}

// handleOpenRequest le dice al formulario si el cliente ya tiene una solicitud
// abierta, para avisar antes de llenar el resto de los datos. Es solo una
// ayuda: quien decide es handleCreate al guardar. Tiene su propio límite por
// usuario, para que no sirva para averiguar en masa quién es cliente.
func (a *app) handleOpenRequest(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	if !a.lookupLimiter.Allow(strconv.FormatInt(c.UserID, 10)) {
		tooFast(w, "Demasiadas consultas seguidas. Espera un minuto e intenta de nuevo.")
		return
	}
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
	open, err := findOpen(r.Context(), a.pool, a.clientOf(tipo, doc), 0)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"abierta": open})
}
