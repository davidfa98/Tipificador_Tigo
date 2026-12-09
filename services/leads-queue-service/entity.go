package main

import (
	"context"
	"net/http"
	"strconv"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
)

// Entidad por usuario. Cada usuario tiene una entidad: una operación del
// catálogo (Tigo, Coltel...) o ninguna, que es Mixto. De cara a la gestión, a
// un asesor solo le llegan solicitudes de su entidad: la cola, la toma manual
// y la toma automática. Un asesor Mixto atiende todas, siempre en orden FIFO.
//
// La entidad se lee de la base en cada petición y no del token: así, cuando un
// supervisor pasa a un asesor a Mixto para apoyar una cola represada, el
// cambio aplica de inmediato, sin que el asesor vuelva a iniciar sesión.

// entity es la entidad de un usuario. id nil es Mixto.
type entity struct {
	id    *int64
	label *string
}

// covers indica si la entidad atiende solicitudes de la operación dada.
func (e entity) covers(operacionID int64) bool {
	return e.id == nil || *e.id == operacionID
}

// name devuelve el nombre de la entidad para los mensajes.
func (e entity) name() string {
	if e.label == nil {
		return "Mixto"
	}
	return *e.label
}

// key identifica la entidad en la caché de la cola.
func (e entity) key() string {
	if e.id == nil {
		return "todas"
	}
	return strconv.FormatInt(*e.id, 10)
}

// entityOf devuelve la entidad vigente del usuario.
func (a *app) entityOf(ctx context.Context, userID int64) (entity, error) {
	var e entity
	err := a.pool.QueryRow(ctx, `
		SELECT u.entidad_id, o.label
		  FROM users u LEFT JOIN catalog_items o ON o.id = u.entidad_id
		 WHERE u.id = $1::bigint`, userID).Scan(&e.id, &e.label)
	return e, err
}

// otherEntity responde que la solicitud es de una entidad que el asesor no
// atiende.
func otherEntity(w http.ResponseWriter, e entity) {
	httpx.Error(w, http.StatusForbidden, "other_entity",
		"Esta solicitud es de otra entidad. Tu usuario solo atiende solicitudes de "+e.name()+".")
}
