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
	"github.com/davidfa98/Tipificador_Tigo/services/shared/governance"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
)

// Tipos de catálogo administrables.
var catalogTypes = []string{
	"REGIONAL", "TIENDA", "OPERACION", "PRODUCTO", "TIPO_DOCUMENTO",
	"RESULTADO_GESTION", "MOTIVO_CANCELACION", "MOTIVO_ESCALAMIENTO", "ENTIDAD",
}

// typeEntidad es el catálogo de entidades de Call Center (ABAI, Emtelco,
// Tigo). De él depende qué ve cada usuario de Call Center, así que solo el
// Administrador lo crea o lo cambia; los demás roles con el módulo Catálogos
// lo pueden consultar.
const typeEntidad = "ENTIDAD"

// adminOnly responde 403 si el catálogo es de entidades y quien lo intenta
// cambiar no es el Administrador. Indica si respondió.
func adminOnly(w http.ResponseWriter, c *auth.Claims, catalogType string) bool {
	if catalogType != typeEntidad || c.Role == auth.RoleAdministrador {
		return false
	}
	httpx.Error(w, http.StatusForbidden, "forbidden", "Solo el Administrador puede crear o cambiar entidades.")
	return true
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
	// AlcanceGeneral (solo ENTIDAD): la entidad ve a todas las demás (Tigo).
	// Las otras son aliados y solo ven lo suyo.
	AlcanceGeneral bool `json:"alcance_general"`
}

const itemSelect = `
SELECT id, catalog_type, code, label, parent_id, validation_pattern, estado_resultante, is_active, sort_order,
       alcance_general
  FROM catalog_items `

func scanItem(row pgx.Row) (item, error) {
	var it item
	err := row.Scan(&it.ID, &it.CatalogType, &it.Code, &it.Label, &it.ParentID, &it.ValidationPattern,
		&it.EstadoResultante, &it.IsActive, &it.SortOrder, &it.AlcanceGeneral)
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
// Es la consulta más frecuente del sistema: se sirve desde caché, ya
// serializada, y con ETag. Los catálogos casi nunca cambian, así que el
// navegador que ya los tiene recibe un 304 sin cuerpo.
func (a *app) handleActiveCatalogs(w http.ResponseWriter, r *http.Request) {
	enc, err := a.cache.Load(r.Context(), "active", func(ctx context.Context) (httpx.Encoded, error) {
		items, err := a.queryItems(ctx, "WHERE is_active ORDER BY catalog_type, sort_order, label")
		if err != nil {
			return httpx.Encoded{}, err
		}
		return encodeCatalogs(items)
	})
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	httpx.WriteEncoded(w, r, enc, httpx.CacheRevalidate)
}

// encodeCatalogs agrupa los valores por tipo y serializa la respuesta.
func encodeCatalogs(items []item) (httpx.Encoded, error) {
	grouped := map[string][]item{}
	for _, t := range catalogTypes {
		grouped[t] = []item{}
	}
	for _, it := range items {
		grouped[it.CatalogType] = append(grouped[it.CatalogType], it)
	}
	return httpx.Encode(map[string]any{"catalogs": grouped})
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
			p := strings.TrimSpace(governance.Clean(*it.ValidationPattern))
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

	if it.CatalogType != typeEntidad {
		it.AlcanceGeneral = false
	} else if !it.IsActive && it.ID != 0 {
		// Una entidad con usuarios activos no se desactiva: quedarían sin
		// alcance. Primero se pasan a otra entidad.
		var inUse bool
		if err := a.pool.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM users WHERE entidad_call_id = $1::bigint AND is_active)`,
			it.ID).Scan(&inUse); err != nil {
			return err
		}
		if inUse {
			errs["is_active"] = "La entidad tiene usuarios activos. Pásalos a otra entidad antes de desactivarla."
		}
	}
	return nil
}

// validateLabel normaliza el nombre según el catálogo: los motivos de
// escalamiento son frases (solo la primera letra en mayúscula), las entidades
// conservan sus mayúsculas (ABAI) y el resto va con cada palabra capitalizada.
func validateLabel(catalogType, label string, errs map[string]string) string {
	switch catalogType {
	case "MOTIVO_ESCALAMIENTO":
		label = governance.NormalizeSentence(label)
	case typeEntidad:
		label = governance.CollapseSpaces(label)
	default:
		label = governance.NormalizeLabel(label)
	}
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
		AlcanceGeneral    bool    `json:"alcance_general"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	if !slices.Contains(catalogTypes, in.CatalogType) {
		httpx.Error(w, http.StatusBadRequest, "invalid_type", "Tipo de catálogo inválido.")
		return
	}
	if adminOnly(w, c, in.CatalogType) {
		return
	}
	errs := map[string]string{}
	it := item{
		CatalogType: in.CatalogType, ParentID: in.ParentID, IsActive: true,
		ValidationPattern: in.ValidationPattern, EstadoResultante: in.EstadoResultante,
		AlcanceGeneral: in.AlcanceGeneral,
	}
	it.Label = validateLabel(in.CatalogType, in.Label, errs)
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
		                           estado_resultante, sort_order, created_by_user_id, alcance_general)
		VALUES ($1, $2, $3, $4::bigint, $5, $6,
		        COALESCE($7::int, (SELECT COALESCE(MAX(sort_order), 0) + 10 FROM catalog_items WHERE catalog_type = $1)),
		        $8::bigint, $9::boolean)
		RETURNING id, catalog_type, code, label, parent_id, validation_pattern, estado_resultante, is_active, sort_order,
		          alcance_general`,
		it.CatalogType, it.Code, it.Label, it.ParentID, it.ValidationPattern, it.EstadoResultante, in.SortOrder,
		c.UserID, it.AlcanceGeneral))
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
		AlcanceGeneral    *bool   `json:"alcance_general"`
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
	if adminOnly(w, auth.From(r.Context()), it.CatalogType) {
		return
	}
	errs := map[string]string{}
	// El código no cambia al renombrar: es la llave estable del valor.
	if in.Label != nil {
		it.Label = validateLabel(it.CatalogType, *in.Label, errs)
	}
	if in.AlcanceGeneral != nil {
		it.AlcanceGeneral = *in.AlcanceGeneral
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
		       sort_order = $6::int, is_active = $7::boolean, alcance_general = $8::boolean
		 WHERE id = $1::bigint
		RETURNING id, catalog_type, code, label, parent_id, validation_pattern, estado_resultante, is_active, sort_order,
		          alcance_general`,
		it.ID, it.Label, it.ParentID, it.ValidationPattern, it.EstadoResultante, it.SortOrder, it.IsActive,
		it.AlcanceGeneral))
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	a.cache.Clear()
	httpx.JSON(w, http.StatusOK, map[string]any{"item": updated})
}

// handleFormRules publica las reglas de gobernanza para que el frontend valide
// con exactamente los mismos criterios que el backend.
func (a *app) handleFormRules(w http.ResponseWriter, r *http.Request) {
	httpx.JSONRevalidated(w, r, map[string]any{
		"phone_digits":                governance.PhoneDigits,
		"name_min_length":             governance.NameMinLen,
		"name_max_length":             governance.NameMaxLen,
		"default_document_pattern":    governance.DefaultDocPattern,
		"observation_min_length":      governance.ObservationMinLen,
		"observation_max_length":      governance.ObservationMaxLen,
		"escalation_other_max_length": governance.EscalationOtherMaxLen,
		"escalation_other_code":       governance.EscalationOtherCode,
	}, httpx.CacheRevalidate)
}
