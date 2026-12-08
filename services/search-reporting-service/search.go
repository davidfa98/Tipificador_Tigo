package main

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/governance"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/solicitud"
)

const searchLimit = 50

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// likeContains arma el patrón LIKE escapando los comodines del texto buscado.
func likeContains(s string) string {
	s = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
	return "%" + s + "%"
}

// buildSearch traduce el texto y el criterio en una cláusula que aprovecha los
// índices de documento, teléfonos, nombre e id.
func buildSearch(q, by string) (clause string, args []any, msg string) {
	const order = " ORDER BY s.created_at DESC, s.id DESC LIMIT " + "50"
	doc := governance.NormalizeDocument(q)
	phone := governance.NormalizePhone(q)
	name := governance.NormalizeName(q)

	switch by {
	case "id":
		id, err := strconv.ParseInt(strings.TrimSpace(q), 10, 64)
		if err != nil || id <= 0 {
			return "", nil, "El ID de solicitud debe ser un número."
		}
		return " WHERE s.id = $1::bigint" + order, []any{id}, ""
	case "documento":
		if len(doc) < 4 {
			return "", nil, "Escribe el número de documento completo."
		}
		return " WHERE s.numero_documento = $1" + order, []any{doc}, ""
	case "telefono":
		if !governance.ValidPhone(phone) {
			return "", nil, "El teléfono debe tener exactamente 10 dígitos."
		}
		return " WHERE (s.numero_contacto_1 = $1 OR s.numero_contacto_2 = $1 OR s.numero_qr = $1)" + order,
			[]any{phone}, ""
	case "nombre":
		if utf8.RuneCountInString(name) < 3 {
			return "", nil, "Escribe al menos 3 letras del nombre."
		}
		return ` WHERE s.nombre_cliente LIKE $1 ESCAPE '\'` + order, []any{likeContains(name)}, ""
	case "", "auto":
		// Solo dígitos: puede ser documento, teléfono o ID de solicitud.
		if isDigits(doc) {
			if len(doc) > 18 {
				return "", nil, "El número es demasiado largo."
			}
			id, _ := strconv.ParseInt(doc, 10, 64)
			return ` WHERE (s.numero_documento = $1 OR s.numero_contacto_1 = $1 OR s.numero_contacto_2 = $1
			            OR s.numero_qr = $1 OR s.id = $2::bigint)` + order, []any{doc, id}, ""
		}
		if utf8.RuneCountInString(name) < 3 {
			return "", nil, "Escribe al menos 3 caracteres para buscar."
		}
		// Texto: nombre del cliente o documento alfanumérico.
		return ` WHERE (s.nombre_cliente LIKE $1 ESCAPE '\' OR s.numero_documento = $2)` + order,
			[]any{likeContains(name), doc}, ""
	}
	return "", nil, "Criterio de búsqueda inválido."
}

func (a *app) handleSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" || utf8.RuneCountInString(q) > 120 {
		httpx.Error(w, http.StatusBadRequest, "invalid_query", "Escribe un documento, teléfono, nombre o ID de solicitud.")
		return
	}
	clause, args, msg := buildSearch(q, r.URL.Query().Get("by"))
	if msg != "" {
		httpx.Error(w, http.StatusBadRequest, "invalid_query", msg)
		return
	}
	items, err := solicitud.List(r.Context(), a.pool, clause, args...)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"items": items, "limit": searchLimit, "truncated": len(items) == searchLimit,
	})
}

func (a *app) handleDetail(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	s, err := solicitud.Get(r.Context(), a.pool, id)
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.Error(w, http.StatusNotFound, "not_found", "La solicitud no existe.")
		return
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	hist, err := solicitud.History(r.Context(), a.pool, id)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"solicitud": s, "historial": hist})
}
