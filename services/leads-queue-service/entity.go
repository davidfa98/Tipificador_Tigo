package main

import (
	"context"
	"net/http"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/scope"
)

// Alcance por entidad. Un asesor de Call Center solo alcanza las solicitudes
// de su entidad, que es una operación del catálogo (Tigo, Coltel...): en la
// cola, en la toma manual, en la toma automática, al retomar y al reabrir. El
// Administrador las alcanza todas. Las reglas son las del paquete scope, las
// mismas que aplican la búsqueda y los informes.
//
// El alcance se lee de la base en cada petición y no del token: así, cuando
// el Coordinador pasa a un asesor de una entidad a otra, el cambio aplica de
// inmediato, sin que el asesor vuelva a iniciar sesión.
//
// Una solicitud fuera del alcance se responde igual que una que no existe: así
// no se puede averiguar, probando números, qué solicitudes hay en otra entidad.

// scopeOf lee el alcance vigente de quien hace la petición.
func (a *app) scopeOf(r *http.Request) (scope.Scope, error) {
	return scope.Load(r.Context(), a.pool, auth.From(r.Context()), a.mixto)
}

// notFound es la respuesta para una solicitud que no existe o que está fuera
// del alcance del usuario.
func notFound(w http.ResponseWriter) {
	httpx.Error(w, http.StatusNotFound, "not_found", "La solicitud no existe.")
}

// unassigned responde 403 cuando el usuario no tiene alcance (un asesor sin
// entidad asignada) e indica si respondió.
func unassigned(w http.ResponseWriter, sc scope.Scope) bool {
	msg := sc.Unassigned()
	if msg == "" {
		return false
	}
	httpx.Error(w, http.StatusForbidden, "scope_unassigned", msg)
	return true
}

// visible indica si la solicitud existe y está dentro del filtro. Sirve para
// distinguir, cuando una acción no encontró la solicitud, entre "no existe
// para ti" (404) y "existe pero ya no está disponible" (409).
func (a *app) visible(ctx context.Context, id int64, f scope.Filter) (bool, error) {
	where, args := f.Where("s", 2)
	var ok bool
	err := a.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM solicitudes_cancelacion s WHERE s.id = $1::bigint`+where+`)`,
		append([]any{id}, args...)...).Scan(&ok)
	return ok, err
}
