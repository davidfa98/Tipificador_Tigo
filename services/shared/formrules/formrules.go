// Package formrules valida y normaliza el formulario de solicitud contra las
// reglas de gobernanza y los catálogos activos de la base de datos. Lo usan
// catalog-form-service (validación previa) y leads-queue-service (registro).
package formrules

import (
	"context"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/governance"
)

// Querier es lo mínimo que se necesita de un pool o una transacción.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Input es el contrato JSON del formulario.
type Input struct {
	RegionalID      int64  `json:"regional_id"`
	TiendaID        int64  `json:"tienda_id"`
	OperacionID     int64  `json:"operacion_id"`
	ProductoID      int64  `json:"producto_id"`
	NombreCliente   string `json:"nombre_cliente"`
	TipoDocumentoID int64  `json:"tipo_documento_id"`
	NumeroDocumento string `json:"numero_documento"`
	NumeroContacto1 string `json:"numero_contacto_1"`
	NumeroContacto2 string `json:"numero_contacto_2"`
	NumeroQR        string `json:"numero_qr"`
	// Motivo de escalamiento (catálogo) y, si es «Otro motivo», cuál.
	MotivoEscalamientoID   int64  `json:"motivo_escalamiento_id"`
	MotivoEscalamientoOtro string `json:"motivo_escalamiento_otro"`
}

// Normalized es el formulario ya limpio y listo para guardar.
type Normalized struct {
	RegionalID      int64   `json:"regional_id"`
	TiendaID        int64   `json:"tienda_id"`
	OperacionID     int64   `json:"operacion_id"`
	ProductoID      int64   `json:"producto_id"`
	NombreCliente   string  `json:"nombre_cliente"`
	TipoDocumentoID int64   `json:"tipo_documento_id"`
	NumeroDocumento string  `json:"numero_documento"`
	NumeroContacto1 string  `json:"numero_contacto_1"`
	NumeroContacto2 *string `json:"numero_contacto_2"`
	NumeroQR        string  `json:"numero_qr"`
	// MotivoEscalamientoOtro solo va cuando el motivo es «Otro motivo».
	MotivoEscalamientoID   int64   `json:"motivo_escalamiento_id"`
	MotivoEscalamientoOtro *string `json:"motivo_escalamiento_otro"`
}

type catalogRow struct {
	catalogType string
	code        string
	parentID    *int64
	pattern     *string
}

// Validate normaliza y valida el formulario. userTienda es la tienda asignada
// al usuario que registra (nil si no tiene). Devuelve los errores por campo.
func Validate(ctx context.Context, q Querier, in Input, userTienda *int64) (Normalized, map[string]string, error) {
	errs := map[string]string{}
	out := Normalized{
		RegionalID:           in.RegionalID,
		TiendaID:             in.TiendaID,
		OperacionID:          in.OperacionID,
		ProductoID:           in.ProductoID,
		TipoDocumentoID:      in.TipoDocumentoID,
		MotivoEscalamientoID: in.MotivoEscalamientoID,
		NombreCliente:        governance.NormalizeName(in.NombreCliente),
		NumeroDocumento:      governance.NormalizeDocument(in.NumeroDocumento),
		NumeroContacto1:      governance.NormalizePhone(in.NumeroContacto1),
		NumeroQR:             governance.NormalizePhone(in.NumeroQR),
	}

	// Catálogos: deben existir, estar activos y ser del tipo correcto.
	ids := []int64{in.RegionalID, in.TiendaID, in.OperacionID, in.ProductoID, in.TipoDocumentoID,
		in.MotivoEscalamientoID}
	rows, err := q.Query(ctx,
		`SELECT id, catalog_type, code, parent_id, validation_pattern
		   FROM catalog_items WHERE id = ANY($1::bigint[]) AND is_active`, ids)
	if err != nil {
		return out, nil, err
	}
	found := map[int64]catalogRow{}
	for rows.Next() {
		var id int64
		var c catalogRow
		if err := rows.Scan(&id, &c.catalogType, &c.code, &c.parentID, &c.pattern); err != nil {
			rows.Close()
			return out, nil, err
		}
		found[id] = c
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, nil, err
	}
	check := func(field string, id int64, wantType string) (catalogRow, bool) {
		if id <= 0 {
			errs[field] = "Selecciona un valor."
			return catalogRow{}, false
		}
		c, ok := found[id]
		if !ok || c.catalogType != wantType {
			errs[field] = "El valor seleccionado no está en el catálogo activo."
			return catalogRow{}, false
		}
		return c, true
	}
	_, regionalOK := check("regional_id", in.RegionalID, "REGIONAL")
	tienda, tiendaOK := check("tienda_id", in.TiendaID, "TIENDA")
	check("operacion_id", in.OperacionID, "OPERACION")
	check("producto_id", in.ProductoID, "PRODUCTO")
	tipoDoc, tipoDocOK := check("tipo_documento_id", in.TipoDocumentoID, "TIPO_DOCUMENTO")

	// Motivo de escalamiento: obligatorio y del catálogo activo. «Otro motivo»
	// exige decir cuál; con cualquier otro motivo ese texto no se guarda.
	if motivo, ok := check("motivo_escalamiento_id", in.MotivoEscalamientoID, "MOTIVO_ESCALAMIENTO"); ok &&
		motivo.code == governance.EscalationOtherCode {
		otro := governance.NormalizeSentence(in.MotivoEscalamientoOtro)
		switch n := utf8.RuneCountInString(otro); {
		case n == 0:
			errs["motivo_escalamiento_otro"] = "Escribe cuál es el otro motivo."
		case n > governance.EscalationOtherMaxLen:
			errs["motivo_escalamiento_otro"] = "El motivo no puede superar 200 caracteres."
		default:
			out.MotivoEscalamientoOtro = &otro
		}
	}

	if regionalOK && tiendaOK && (tienda.parentID == nil || *tienda.parentID != in.RegionalID) {
		errs["tienda_id"] = "La tienda no pertenece a la regional seleccionada."
	}
	if tiendaOK && userTienda != nil && *userTienda != in.TiendaID {
		errs["tienda_id"] = "Solo puedes registrar solicitudes de tu tienda asignada."
	}

	// Datos del cliente.
	if !governance.ValidName(out.NombreCliente) {
		errs["nombre_cliente"] = "Escribe el nombre completo (3 a 120 letras, sin números ni símbolos)."
	}
	if out.NumeroDocumento == "" {
		errs["numero_documento"] = "Escribe el número de documento."
	} else if tipoDocOK {
		pattern := ""
		if tipoDoc.pattern != nil {
			pattern = *tipoDoc.pattern
		}
		if !governance.ValidDocument(out.NumeroDocumento, pattern) {
			errs["numero_documento"] = "El número no cumple el formato del tipo de documento."
		}
	}
	if !governance.ValidPhone(out.NumeroContacto1) {
		errs["numero_contacto_1"] = "Debe tener exactamente 10 dígitos."
	}
	if c2 := governance.NormalizePhone(in.NumeroContacto2); c2 != "" {
		if !governance.ValidPhone(c2) {
			errs["numero_contacto_2"] = "Debe tener exactamente 10 dígitos."
		} else if c2 == out.NumeroContacto1 {
			errs["numero_contacto_2"] = "Debe ser distinto al número de contacto 1."
		} else {
			out.NumeroContacto2 = &c2
		}
	}
	if !governance.ValidPhone(out.NumeroQR) {
		errs["numero_qr"] = "Debe tener exactamente 10 dígitos."
	}

	return out, errs, nil
}
