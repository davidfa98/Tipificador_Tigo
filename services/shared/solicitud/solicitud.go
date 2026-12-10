// Package solicitud define la representación de lectura de una solicitud de
// cancelación (con las etiquetas de catálogo resueltas) y su historial. La
// comparten leads-queue-service y search-reporting-service.
//
// El documento y los teléfonos del cliente están cifrados en la base: aquí se
// descifran al leer. Quien entrega una solicitud a un usuario que no la tiene
// tomada debe pasarla antes por Masked.
package solicitud

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/pii"
)

// Estados de gestión.
const (
	EstadoPendiente  = "PENDIENTE"
	EstadoEnGestion  = "EN_GESTION"
	EstadoGestionado = "GESTIONADO"
	EstadoRetomar    = "RETOMAR"
)

// Querier es lo mínimo que se necesita de un pool o una transacción.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Solicitud es la vista de lectura de un lead.
type Solicitud struct {
	ID                  int64   `json:"id"`
	RegionalID          int64   `json:"regional_id"`
	Regional            string  `json:"regional"`
	TiendaID            int64   `json:"tienda_id"`
	Tienda              string  `json:"tienda"`
	OperacionID         int64   `json:"operacion_id"`
	Operacion           string  `json:"operacion"`
	ProductoID          int64   `json:"producto_id"`
	Producto            string  `json:"producto"`
	NombreCliente       string  `json:"nombre_cliente"`
	TipoDocumentoID     int64   `json:"tipo_documento_id"`
	TipoDocumento       string  `json:"tipo_documento"`
	NumeroDocumento     string  `json:"numero_documento"`
	NumeroContacto1     string  `json:"numero_contacto_1"`
	NumeroContacto2     *string `json:"numero_contacto_2"`
	NumeroQR            string  `json:"numero_qr"`
	EstadoGestion       string  `json:"estado_gestion"`
	AssignedAgentID     *int64  `json:"assigned_agent_id"`
	AssignedAgent       *string `json:"assigned_agent"`
	AssignedAgentActive *bool   `json:"assigned_agent_active"`
	// AssignedAgentRole y AssignedAgentEntidadID: el rol y la entidad de quien
	// la tiene asignada. Con ellos la interfaz sabe si ese asesor todavía
	// atiende la entidad de la solicitud o si otro la puede asumir.
	AssignedAgentRole      *string    `json:"assigned_agent_role"`
	AssignedAgentEntidadID *int64     `json:"assigned_agent_entidad_id"`
	AssignedAt             *time.Time `json:"assigned_at"`
	ManagedAt              *time.Time `json:"managed_at"`
	ResultadoID            *int64     `json:"resultado_id"`
	Resultado              *string    `json:"resultado"`
	MotivoID               *int64     `json:"motivo_id"`
	Motivo                 *string    `json:"motivo"`
	ObservacionesGestion   *string    `json:"observaciones_gestion"`
	CreatedByUserID        int64      `json:"created_by_user_id"`
	CreatedBy              string     `json:"created_by"`
	CreatedAt              time.Time  `json:"created_at"`
	UpdatedAt              time.Time  `json:"updated_at"`
	// DatosOcultos es true cuando el nombre, el documento y los teléfonos van
	// ocultos (ver Masked): la interfaz no los ofrece para llamar.
	DatosOcultos bool `json:"datos_ocultos"`
}

// Masked devuelve la solicitud con los datos del cliente ocultos: del
// documento y los teléfonos solo se ven los últimos 3 caracteres (******789) y
// el nombre queda parcial. El estado, el resultado y las observaciones de la
// gestión van completos. Se aplica en el servidor: el dato completo no viaja
// al navegador de quien no lo necesita.
func (s Solicitud) Masked() Solicitud {
	s.NombreCliente = pii.MaskName(s.NombreCliente)
	s.NumeroDocumento = pii.MaskTail(s.NumeroDocumento)
	s.NumeroContacto1 = pii.MaskTail(s.NumeroContacto1)
	s.NumeroContacto2 = pii.MaskTailPtr(s.NumeroContacto2)
	s.NumeroQR = pii.MaskTail(s.NumeroQR)
	s.DatosOcultos = true
	return s
}

// MaskAll oculta los datos del cliente en todas las solicitudes de la lista.
func MaskAll(items []Solicitud) []Solicitud {
	out := make([]Solicitud, len(items))
	for i, s := range items {
		out[i] = s.Masked()
	}
	return out
}

// selectSQL resuelve las etiquetas con JOIN a tablas pequeñas (catálogos y usuarios).
const selectSQL = `
SELECT s.id, s.regional_id, cr.label, s.tienda_id, ct.label, s.operacion_id, co.label,
       s.producto_id, cp.label, s.nombre_cliente, s.tipo_documento_id, cd.label,
       s.numero_documento, s.numero_contacto_1, s.numero_contacto_2, s.numero_qr,
       s.estado_gestion, s.assigned_agent_id, ua.full_name, ua.is_active, ua.role, ua.entidad_id, s.assigned_at,
       s.managed_at, s.resultado_id, cres.label, s.motivo_id, cmot.label,
       s.observaciones_gestion, s.created_by_user_id, uc.full_name, s.created_at, s.updated_at
  FROM solicitudes_cancelacion s
  JOIN catalog_items cr ON cr.id = s.regional_id
  JOIN catalog_items ct ON ct.id = s.tienda_id
  JOIN catalog_items co ON co.id = s.operacion_id
  JOIN catalog_items cp ON cp.id = s.producto_id
  JOIN catalog_items cd ON cd.id = s.tipo_documento_id
  JOIN users uc ON uc.id = s.created_by_user_id
  LEFT JOIN users ua ON ua.id = s.assigned_agent_id
  LEFT JOIN catalog_items cres ON cres.id = s.resultado_id
  LEFT JOIN catalog_items cmot ON cmot.id = s.motivo_id
`

func scan(row pgx.Row, c *pii.Cipher) (Solicitud, error) {
	var s Solicitud
	err := row.Scan(&s.ID, &s.RegionalID, &s.Regional, &s.TiendaID, &s.Tienda, &s.OperacionID, &s.Operacion,
		&s.ProductoID, &s.Producto, &s.NombreCliente, &s.TipoDocumentoID, &s.TipoDocumento,
		&s.NumeroDocumento, &s.NumeroContacto1, &s.NumeroContacto2, &s.NumeroQR,
		&s.EstadoGestion, &s.AssignedAgentID, &s.AssignedAgent, &s.AssignedAgentActive,
		&s.AssignedAgentRole, &s.AssignedAgentEntidadID, &s.AssignedAt,
		&s.ManagedAt, &s.ResultadoID, &s.Resultado, &s.MotivoID, &s.Motivo,
		&s.ObservacionesGestion, &s.CreatedByUserID, &s.CreatedBy, &s.CreatedAt, &s.UpdatedAt)
	if err != nil {
		return s, err
	}
	if err := decrypt(&s, c); err != nil {
		return s, fmt.Errorf("solicitud %d: %w", s.ID, err)
	}
	return s, nil
}

// decrypt deja en claro el documento y los teléfonos de la solicitud.
func decrypt(s *Solicitud, c *pii.Cipher) error {
	var err error
	if s.NumeroDocumento, err = c.Decrypt(pii.Document, s.NumeroDocumento); err != nil {
		return err
	}
	if s.NumeroContacto1, err = c.Decrypt(pii.Phone, s.NumeroContacto1); err != nil {
		return err
	}
	if s.NumeroContacto2, err = c.DecryptPtr(pii.Phone, s.NumeroContacto2); err != nil {
		return err
	}
	s.NumeroQR, err = c.Decrypt(pii.Phone, s.NumeroQR)
	return err
}

// List ejecuta la consulta base con la cláusula indicada (WHERE/ORDER/LIMIT) y
// devuelve las solicitudes con los datos del cliente descifrados. La cláusula
// debe usar el alias "s" y parámetros posicionales.
func List(ctx context.Context, q Querier, c *pii.Cipher, clause string, args ...any) ([]Solicitud, error) {
	rows, err := q.Query(ctx, selectSQL+clause, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Solicitud{}
	for rows.Next() {
		s, err := scan(rows, c)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// Get devuelve una solicitud por id, con los datos del cliente descifrados;
// pgx.ErrNoRows si no existe.
func Get(ctx context.Context, q Querier, c *pii.Cipher, id int64) (Solicitud, error) {
	return scan(q.QueryRow(ctx, selectSQL+" WHERE s.id = $1::bigint", id), c)
}

// HistoryEntry es un registro de auditoría de la gestión.
type HistoryEntry struct {
	ID             int64     `json:"id"`
	AgentID        *int64    `json:"agent_id"`
	Agent          *string   `json:"agent"`
	Accion         string    `json:"accion"`
	EstadoAnterior *string   `json:"estado_anterior"`
	EstadoNuevo    string    `json:"estado_nuevo"`
	Resultado      *string   `json:"resultado"`
	Motivo         *string   `json:"motivo"`
	Observacion    *string   `json:"observacion"`
	CreatedAt      time.Time `json:"created_at"`
}

// History devuelve el historial de una solicitud, del más reciente al más antiguo.
func History(ctx context.Context, q Querier, solicitudID int64) ([]HistoryEntry, error) {
	rows, err := q.Query(ctx, `
		SELECT h.id, h.agent_id, u.full_name, h.accion, h.estado_anterior, h.estado_nuevo,
		       cres.label, cmot.label, h.observacion, h.created_at
		  FROM gestion_historial h
		  LEFT JOIN users u ON u.id = h.agent_id
		  LEFT JOIN catalog_items cres ON cres.id = h.resultado_id
		  LEFT JOIN catalog_items cmot ON cmot.id = h.motivo_id
		 WHERE h.solicitud_id = $1::bigint
		 ORDER BY h.created_at DESC, h.id DESC
		 LIMIT 200`, solicitudID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []HistoryEntry{}
	for rows.Next() {
		var h HistoryEntry
		if err := rows.Scan(&h.ID, &h.AgentID, &h.Agent, &h.Accion, &h.EstadoAnterior, &h.EstadoNuevo,
			&h.Resultado, &h.Motivo, &h.Observacion, &h.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}
