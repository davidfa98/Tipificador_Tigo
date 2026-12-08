package main

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/db"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/formrules"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/governance"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
)

// Tipos de catálogo administrables.
var catalogTypes = []string{
	"REGIONAL", "TIENDA", "OPERACION", "PRODUCTO", "TIPO_DOCUMENTO",
	"RESULTADO_GESTION", "MOTIVO_CANCELACION",
}

type item struct {
	ID                int64   `json:"id"`
	CatalogType       string  `json:"catalog_type"`
	Code              string  `json:"code"`
	Label             string  `json:"label"`
	ParentID          *int64  `json:"parent_id"`
	ValidationPattern *string `json:"validation_pattern"`
	EstadoResultante  *string `json:"estado_resultante"`
	IsActive          bool    `json:"is_active"`
	SortOrder         int     `json:"sort_order"`
}

const itemSelect = `
SELECT id, catalog_type, code, label, parent_id, validation_pattern, estado_resultante, is_active, sort_order
  FROM catalog_items `

func scanItem(row pgx.Row) (item, error) {
	var it item
	err := row.Scan(&it.ID, &it.CatalogType, &it.Code, &it.Label, &it.ParentID, &it.ValidationPattern,
		&it.EstadoResultante, &it.IsActive, &it.SortOrder)
	return it, err
}

func (a *app) queryItems(ctx context.Context, clause string, args ...any) ([]item, error) {
	rows, err := a.pool.Query(ctx, itemSelect+clause, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []item{}
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// handleActiveCatalogs entrega todos los catálogos activos agrupados por tipo.
// Es la consulta más frecuente del sistema, por eso se sirve desde caché.
func (a *app) handleActiveCatalogs(w http.ResponseWriter, r *http.Request) {
	grouped, ok := a.cache.Get("active")
	if !ok {
		items, err := a.queryItems(r.Context(), "WHERE is_active ORDER BY catalog_type, sort_order, label")
		if err != nil {
			httpx.Internal(w, r, err)
			return
		}
		grouped = map[string][]item{}
		for _, t := range catalogTypes {
			grouped[t] = []item{}
		}
		for _, it := range items {
			grouped[it.CatalogType] = append(grouped[it.CatalogType], it)
		}
		a.cache.Set("active", grouped)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"catalogs": grouped})
}

// handleListItems lista los valores de un tipo, incluidos los inactivos.
func (a *app) handleListItems(w http.ResponseWriter, r *http.Request) {
	t := r.URL.Query().Get("type")
	if !slices.Contains(catalogTypes, t) {
		httpx.Error(w, http.StatusBadRequest, "invalid_type", "Tipo de catálogo inválido.")
		return
	}
	items, err := a.queryItems(r.Context(), "WHERE catalog_type = $1 ORDER BY is_active DESC, sort_order, label", t)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"items": items})
}

// checkTypeRules valida los atributos propios de cada tipo de catálogo.
func (a *app) checkTypeRules(ctx context.Context, it *item, errs map[string]string) error {
	if it.CatalogType == "TIENDA" {
		if it.ParentID == nil {
			errs["parent_id"] = "Selecciona la regional de la tienda."
		} else if it.IsActive {
			// Solo se exige regional activa mientras la tienda esté activa, para
			// poder desactivar una tienda cuya regional ya no está vigente.
			var ok bool
			if err := a.pool.QueryRow(ctx, `
				SELECT EXISTS (SELECT 1 FROM catalog_items
				                WHERE id = $1::bigint AND catalog_type = 'REGIONAL' AND is_active)`,
				*it.ParentID).Scan(&ok); err != nil {
				return err
			}
			if !ok {
				errs["parent_id"] = "La regional no está en el catálogo activo."
			}
		}
	} else {
		it.ParentID = nil
	}

	if it.CatalogType == "TIPO_DOCUMENTO" {
		if it.ValidationPattern != nil {
			p := strings.TrimSpace(*it.ValidationPattern)
			if p == "" {
				it.ValidationPattern = nil
			} else if !governance.ValidPattern(p) {
				errs["validation_pattern"] = "La regla de validación no es una expresión regular válida."
			} else {
				it.ValidationPattern = &p
			}
		}
	} else {
		it.ValidationPattern = nil
	}

	if it.CatalogType == "RESULTADO_GESTION" {
		if it.EstadoResultante == nil || (*it.EstadoResultante != "GESTIONADO" && *it.EstadoResultante != "RETOMAR") {
			errs["estado_resultante"] = "Indica si el resultado cierra la gestión o la deja por retomar."
		}
	} else {
		it.EstadoResultante = nil
	}
	return nil
}

func validateLabel(label string, errs map[string]string) string {
	label = governance.NormalizeLabel(label)
	if n := len([]rune(label)); n < 1 || n > governance.CatalogLabelMaxLen {
		errs["label"] = "Escribe el nombre del valor (máximo 80 caracteres)."
	}
	return label
}

func (a *app) handleCreateItem(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	var in struct {
		CatalogType       string  `json:"catalog_type"`
		Label             string  `json:"label"`
		ParentID          *int64  `json:"parent_id"`
		ValidationPattern *string `json:"validation_pattern"`
		EstadoResultante  *string `json:"estado_resultante"`
		SortOrder         *int    `json:"sort_order"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	if !slices.Contains(catalogTypes, in.CatalogType) {
		httpx.Error(w, http.StatusBadRequest, "invalid_type", "Tipo de catálogo inválido.")
		return
	}
	errs := map[string]string{}
	it := item{
		CatalogType: in.CatalogType, ParentID: in.ParentID, IsActive: true,
		ValidationPattern: in.ValidationPattern, EstadoResultante: in.EstadoResultante,
	}
	it.Label = validateLabel(in.Label, errs)
	it.Code = governance.CodeFromLabel(it.Label)
	if _, bad := errs["label"]; !bad && !governance.ValidCode(it.Code) {
		errs["label"] = "El nombre debe incluir letras o números."
	}
	if err := a.checkTypeRules(r.Context(), &it, errs); err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if len(errs) > 0 {
		httpx.FieldErrors(w, errs)
		return
	}
	// Sin orden explícito, el valor queda al final de su catálogo.
	created, err := scanItem(a.pool.QueryRow(r.Context(), `
		INSERT INTO catalog_items (catalog_type, code, label, parent_id, validation_pattern,
		                           estado_resultante, sort_order, created_by_user_id)
		VALUES ($1, $2, $3, $4::bigint, $5, $6,
		        COALESCE($7::int, (SELECT COALESCE(MAX(sort_order), 0) + 10 FROM catalog_items WHERE catalog_type = $1)),
		        $8::bigint)
		RETURNING id, catalog_type, code, label, parent_id, validation_pattern, estado_resultante, is_active, sort_order`,
		it.CatalogType, it.Code, it.Label, it.ParentID, it.ValidationPattern, it.EstadoResultante, in.SortOrder, c.UserID))
	if _, dup := db.IsUniqueViolation(err); dup {
		httpx.FieldErrors(w, map[string]string{"label": "Ya existe un valor con ese nombre en este catálogo."})
		return
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	a.cache.Clear()
	httpx.JSON(w, http.StatusCreated, map[string]any{"item": created})
}

func (a *app) handleUpdateItem(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	var in struct {
		Label             *string `json:"label"`
		ParentID          *int64  `json:"parent_id"`
		ValidationPattern *string `json:"validation_pattern"`
		EstadoResultante  *string `json:"estado_resultante"`
		SortOrder         *int    `json:"sort_order"`
		IsActive          *bool   `json:"is_active"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	it, err := scanItem(a.pool.QueryRow(r.Context(), itemSelect+"WHERE id = $1::bigint", id))
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.Error(w, http.StatusNotFound, "not_found", "El valor de catálogo no existe.")
		return
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	errs := map[string]string{}
	// El código no cambia al renombrar: es la llave estable del valor.
	if in.Label != nil {
		it.Label = validateLabel(*in.Label, errs)
	}
	if in.ParentID != nil {
		it.ParentID = in.ParentID
	}
	if in.ValidationPattern != nil {
		it.ValidationPattern = in.ValidationPattern
	}
	if in.EstadoResultante != nil {
		it.EstadoResultante = in.EstadoResultante
	}
	if in.SortOrder != nil {
		it.SortOrder = *in.SortOrder
	}
	if in.IsActive != nil {
		it.IsActive = *in.IsActive
	}
	if err := a.checkTypeRules(r.Context(), &it, errs); err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if len(errs) > 0 {
		httpx.FieldErrors(w, errs)
		return
	}
	updated, err := scanItem(a.pool.QueryRow(r.Context(), `
		UPDATE catalog_items
		   SET label = $2, parent_id = $3::bigint, validation_pattern = $4, estado_resultante = $5,
		       sort_order = $6::int, is_active = $7::boolean
		 WHERE id = $1::bigint
		RETURNING id, catalog_type, code, label, parent_id, validation_pattern, estado_resultante, is_active, sort_order`,
		it.ID, it.Label, it.ParentID, it.ValidationPattern, it.EstadoResultante, it.SortOrder, it.IsActive))
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	a.cache.Clear()
	httpx.JSON(w, http.StatusOK, map[string]any{"item": updated})
}

type notice struct {
	ID      int64  `json:"id"`
	Version string `json:"version"`
	Title   string `json:"title"`
	Body    string `json:"body"`
}

// handleFormRules publica las reglas de gobernanza para que el frontend valide
// con exactamente los mismos criterios que el backend.
func (a *app) handleFormRules(w http.ResponseWriter, r *http.Request) {
	var n *notice
	var row notice
	err := a.pool.QueryRow(r.Context(), `
		SELECT id, version, title, body FROM legal_notices WHERE code = 'HABEAS_DATA' AND is_active`).
		Scan(&row.ID, &row.Version, &row.Title, &row.Body)
	switch {
	case err == nil:
		n = &row
	case !errors.Is(err, pgx.ErrNoRows):
		httpx.Internal(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"phone_digits":             governance.PhoneDigits,
		"name_min_length":          governance.NameMinLen,
		"name_max_length":          governance.NameMaxLen,
		"default_document_pattern": governance.DefaultDocPattern,
		"observation_min_length":   governance.ObservationMinLen,
		"observation_max_length":   governance.ObservationMaxLen,
		"habeas_data":              n,
	})
}

// handleValidateForm valida y normaliza el formulario sin guardarlo.
func (a *app) handleValidateForm(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	var in formrules.Input
	if !httpx.Decode(w, r, &in) {
		return
	}
	norm, errs, err := formrules.Validate(r.Context(), a.pool, in, c.TiendaID)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if len(errs) > 0 {
		httpx.FieldErrors(w, errs)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"valid": true, "normalized": norm})
}
