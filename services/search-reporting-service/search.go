package main

import (
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/governance"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/pii"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/scope"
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

// El documento y los teléfonos están cifrados en la base, así que no se pueden
// comparar con lo que escribe el usuario. Se busca por su huella: la búsqueda
// por documento o teléfono exige el número completo. Las filas que todavía no
// se han cifrado (numero_documento_hash IS NULL: son pocas y por poco tiempo)
// se comparan con el dato en claro.
const (
	byDocument = `(s.numero_documento_hash = $1 OR (s.numero_documento_hash IS NULL AND s.numero_documento = $2))`
	byPhone    = `(s.numero_contacto_1_hash = $1 OR s.numero_contacto_2_hash = $1 OR s.numero_qr_hash = $1
	               OR (s.numero_documento_hash IS NULL
	                   AND (s.numero_contacto_1 = $2 OR s.numero_contacto_2 = $2 OR s.numero_qr = $2)))`
	byAnyNumber = `(s.numero_documento_hash = $1
	               OR s.numero_contacto_1_hash = $2 OR s.numero_contacto_2_hash = $2 OR s.numero_qr_hash = $2
	               OR s.id = $3::bigint
	               OR (s.numero_documento_hash IS NULL
	                   AND (s.numero_documento = $4 OR s.numero_contacto_1 = $4 OR s.numero_contacto_2 = $4
	                        OR s.numero_qr = $4)))`
	byNameOrDocument = `(s.nombre_cliente LIKE $1 ESCAPE '\'
	               OR s.numero_documento_hash = $2 OR (s.numero_documento_hash IS NULL AND s.numero_documento = $3))`
)

// searchOrder ordena los resultados del más reciente al más antiguo y los
// limita a searchLimit.
const searchOrder = " ORDER BY s.created_at DESC, s.id DESC LIMIT 50"

// buildSearch traduce el texto y el criterio en una condición que aprovecha
// los índices de las huellas de documento y teléfonos, el del nombre y el id.
// Devuelve solo la condición (entre paréntesis cuando lleva OR), para que
// quien la use le añada el alcance del usuario con AND.
func buildSearch(c *pii.Cipher, q, by string) (cond string, args []any, msg string) {
	doc := governance.NormalizeDocument(q)
	phone := governance.NormalizePhone(q)
	name := governance.NormalizeName(q)

	switch by {
	case "id":
		id, err := strconv.ParseInt(strings.TrimSpace(q), 10, 64)
		if err != nil || id <= 0 {
			return "", nil, "El ID de solicitud debe ser un número."
		}
		return "s.id = $1::bigint", []any{id}, ""
	case "documento":
		if len(doc) < 4 || len(doc) > 20 {
			return "", nil, "Escribe el número de documento completo."
		}
		return byDocument, []any{c.Index(pii.Document, doc), doc}, ""
	case "telefono":
		if !governance.ValidPhone(phone) {
			return "", nil, "El teléfono debe tener exactamente 10 dígitos."
		}
		return byPhone, []any{c.Index(pii.Phone, phone), phone}, ""
	case "nombre":
		if utf8.RuneCountInString(name) < 3 {
			return "", nil, "Escribe al menos 3 letras del nombre."
		}
		return `s.nombre_cliente LIKE $1 ESCAPE '\'`, []any{likeContains(name)}, ""
	case "", "auto":
		// Solo dígitos: puede ser documento, teléfono o ID de solicitud.
		if isDigits(doc) {
			if len(doc) > 18 {
				return "", nil, "El número es demasiado largo."
			}
			id, _ := strconv.ParseInt(doc, 10, 64)
			return byAnyNumber, []any{c.Index(pii.Document, doc), c.Index(pii.Phone, doc), id, doc}, ""
		}
		if utf8.RuneCountInString(name) < 3 {
			return "", nil, "Escribe al menos 3 caracteres para buscar."
		}
		// Texto: nombre del cliente o documento alfanumérico.
		return byNameOrDocument, []any{likeContains(name), c.Index(pii.Document, doc), doc}, ""
	}
	return "", nil, "Criterio de búsqueda inválido."
}

// tooFast responde 429 cuando un usuario supera su límite por minuto.
func tooFast(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "60")
	httpx.Error(w, http.StatusTooManyRequests, "too_many_requests",
		"Demasiadas búsquedas seguidas. Espera un minuto e intenta de nuevo.")
}

// scopeOf lee el alcance vigente de quien hace la petición.
func (a *app) scopeOf(r *http.Request) (scope.Scope, error) {
	return scope.Load(r.Context(), a.pool, auth.From(r.Context()), a.mixto)
}

// unassigned responde 403 cuando el usuario no tiene alcance (un usuario de
// Call Center sin entidad asignada) e indica si respondió.
func unassigned(w http.ResponseWriter, sc scope.Scope) bool {
	msg := sc.Unassigned()
	if msg == "" {
		return false
	}
	httpx.Error(w, http.StatusForbidden, "scope_unassigned", msg)
	return true
}

// handleSearch busca solicitudes dentro del alcance de quien busca: un usuario
// de Call Center solo encuentra las de su entidad y uno de tienda las de su
// regional, sea cual sea el criterio (documento, teléfono, nombre o ID). El
// filtro va en la consulta: lo que está fuera del alcance ni siquiera sale de
// la base.
//
// Los resultados salen con los datos del cliente ocultos para todos los
// roles: del documento y los teléfonos solo se ven los últimos 3 dígitos y el
// nombre queda parcial. El estado y las observaciones de la gestión van
// completos.
func (a *app) handleSearch(w http.ResponseWriter, r *http.Request) {
	if !a.searchLimiter.Allow(strconv.FormatInt(auth.From(r.Context()).UserID, 10)) {
		tooFast(w)
		return
	}
	q := strings.TrimSpace(governance.Clean(r.URL.Query().Get("q")))
	if q == "" || utf8.RuneCountInString(q) > 120 {
		httpx.Error(w, http.StatusBadRequest, "invalid_query", "Escribe un documento, teléfono, nombre o ID de solicitud.")
		return
	}
	cond, args, msg := buildSearch(a.cipher, q, r.URL.Query().Get("by"))
	if msg != "" {
		httpx.Error(w, http.StatusBadRequest, "invalid_query", msg)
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
	f := sc.Solicitudes()
	// Filtro opcional por entidad de Call Center: las gestiones que tiene o
	// cerró esa entidad. Quien está limitado a una no puede pedir otra.
	entidadCallID, _, _, msg, err := a.catalogFilter(r.Context(), r.URL.Query().Get("entidad_call"), "ENTIDAD", "La entidad de Call Center")
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if msg != "" {
		httpx.Error(w, http.StatusBadRequest, "invalid_filter", msg)
		return
	}
	if entidadCallID != nil {
		if f.EntidadCallID != nil && *f.EntidadCallID != *entidadCallID {
			httpx.Error(w, http.StatusForbidden, "forbidden_scope", "Solo puedes buscar en tu entidad.")
			return
		}
		args = append(args, *entidadCallID)
		cond = "(" + cond + ") AND s.entidad_call_id = $" + strconv.Itoa(len(args)) + "::bigint"
	}
	where, scopeArgs := f.Where("s", len(args)+1)
	items, err := solicitud.List(r.Context(), a.pool, a.cipher,
		" WHERE "+cond+where+searchOrder, append(args, scopeArgs...)...)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"items": solicitud.MaskAll(items), "limit": searchLimit, "truncated": len(items) == searchLimit,
	})
}

// handleDetail entrega una solicitud con su historial, si está dentro del
// alcance de quien la pide. Una solicitud de otra entidad o de otra regional
// se responde igual que una que no existe, y su historial no se consulta: así
// no se puede averiguar, probando números, qué hay fuera del alcance.
//
// Igual que en los resultados, los datos del cliente van ocultos para todos
// los roles: quien necesita los datos completos es el asesor que la tiene
// tomada, y los ve en el Módulo Gestión.
func (a *app) handleDetail(w http.ResponseWriter, r *http.Request) {
	if !a.detailLimiter.Allow(strconv.FormatInt(auth.From(r.Context()).UserID, 10)) {
		tooFast(w)
		return
	}
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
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
	where, scopeArgs := sc.Solicitudes().Where("s", 2)
	found, err := solicitud.List(r.Context(), a.pool, a.cipher,
		" WHERE s.id = $1::bigint"+where, append([]any{id}, scopeArgs...)...)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if len(found) == 0 {
		httpx.Error(w, http.StatusNotFound, "not_found", "La solicitud no existe.")
		return
	}
	hist, err := solicitud.History(r.Context(), a.pool, id)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"solicitud": found[0].Masked(), "historial": hist})
}
