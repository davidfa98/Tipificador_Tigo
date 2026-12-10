package main

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
)

// Verificar una contraseña con bcrypt ocupa el procesador cerca de un cuarto
// de segundo, a propósito: es lo que la hace difícil de adivinar por fuerza
// bruta. Este servicio es además la puerta por la que pasan todas las
// peticiones de la plataforma. Si al empezar un turno muchas personas ingresan
// a la vez y todas las verificaciones corren juntas, se reparten el procesador
// con el tráfico de quienes ya están trabajando y la plataforma entera se pone
// lenta durante ese rato.
//
// passwordGate hace que las contraseñas se verifiquen por turnos: pocas a la
// vez (LOGIN_CONCURRENCY, una por defecto) y las demás en fila, en orden de
// llegada. Así un pico de ingresos solo alarga unos segundos el ingreso mismo,
// sin frenar a nadie más. Quien no alcanza turno en passwordGateWait recibe un
// aviso para intentar de nuevo, en lugar de quedarse esperando sin respuesta.
type passwordGate struct {
	slots chan struct{}
	wait  time.Duration
}

// passwordGateWait es lo máximo que un ingreso espera su turno.
const passwordGateWait = 12 * time.Second

func newPasswordGate(concurrency int, wait time.Duration) *passwordGate {
	return &passwordGate{slots: make(chan struct{}, max(1, concurrency)), wait: wait}
}

// enter espera un turno. Devuelve false si no llegó a tiempo o si quien hizo
// la petición ya se fue. Cada enter que devuelve true exige un leave.
func (g *passwordGate) enter(ctx context.Context) bool {
	select {
	case g.slots <- struct{}{}:
		return true
	default:
	}
	timer := time.NewTimer(g.wait)
	defer timer.Stop()
	select {
	case g.slots <- struct{}{}:
		return true
	case <-timer.C:
		return false
	case <-ctx.Done():
		return false
	}
}

func (g *passwordGate) leave() { <-g.slots }

// matches dice si la contraseña corresponde al hash. busy indica que no hubo
// turno y la contraseña no se llegó a verificar.
func (g *passwordGate) matches(ctx context.Context, hash []byte, password string) (ok, busy bool) {
	if !g.enter(ctx) {
		return false, true
	}
	defer g.leave()
	return bcrypt.CompareHashAndPassword(hash, []byte(password)) == nil, false
}

// hash calcula el hash de una contraseña nueva, también por turnos.
func (g *passwordGate) hash(ctx context.Context, password string) (hash []byte, busy bool, err error) {
	if !g.enter(ctx) {
		return nil, true, nil
	}
	defer g.leave()
	hash, err = bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	return hash, false, err
}

// loginBusy responde que hay demasiados ingresos en curso. No cuenta como
// intento fallido: la contraseña no se llegó a mirar.
func loginBusy(w http.ResponseWriter) {
	w.Header().Set("Retry-After", strconv.Itoa(5))
	httpx.Error(w, http.StatusServiceUnavailable, "login_busy",
		"Hay muchas personas ingresando en este momento. Espera unos segundos e intenta de nuevo.")
}
