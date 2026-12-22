package main

import (
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/governance"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/pii"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/ratelimit"
)

// Mesa de ayuda del ingreso.
//
// Quien no puede entrar (olvidó la contraseña, tiene el usuario bloqueado) no
// tiene sesión con la que pedir ayuda. La
// pantalla de ingreso le ofrece un formulario corto que guarda un caso en
// mesa_ayuda_casos, para que el flujo interno de gestión lo atienda.
//
// Es una ruta pública, así que no puede abrir un hueco en el ingreso:
//
//   - No dice nada sobre las cuentas: la respuesta es la misma, con una
//     cédula que existe y con una que no. Tampoco entrega un número de caso
//     ni avisa si ya había uno. La misma sentencia que guarda el caso le copia
//     el correo registrado del usuario de esa cédula, si tiene, para avisarle;
//     si no hay usuario o no tiene correo, el caso se guarda igual.
//   - No cambia nada de ninguna cuenta. Solo guarda el caso. Los datos los
//     escribe cualquiera, sin verificar: quien lo atienda debe confirmar la
//     identidad de la persona antes de restablecerle algo.
//   - Límite de envíos por dirección IP y por hora (HELPDESK_RATE_PER_HOUR).
//   - Tope de casos nuevos al día entre todas las direcciones
//     (HELPDESK_MAX_PER_DAY), para que un ataque repartido no llene la tabla.
//   - Un solo caso abierto por cédula y motivo: insistir no crea otro ni
//     reemplaza los datos de contacto del primero, solo suma un reintento.
//   - Los avisos del caso (mesa_ayuda_correo.go), con su número, van solo al
//     correo registrado del usuario: quien llena el formulario no puede
//     hacerlos llegar a otra dirección. Así, si alguien pide ayuda con una
//     cédula ajena, el dueño se entera. El celular se guarda cifrado.
//   - La misma verificación anti-bot del ingreso (Turnstile), si está activa.
//   - Solo acepta la petición de la propia interfaz (cabecera X-TT-Client):
//     otro sitio no puede hacer que el navegador de un visitante envíe casos.
//   - Los textos se validan y se limpian, y el cuerpo tiene tamaño máximo.
const (
	helpDeskDetailMin    = 10
	helpDeskDetailMax    = 500
	helpDeskNameMin      = 3
	helpDeskNameMax      = 80
	helpDeskUserAgentMax = 300
	helpDeskIPMax        = 64
)

// helpDeskReason es una causa por la que alguien pide soporte.
type helpDeskReason struct {
	Code  string `json:"code"`
	Label string `json:"label"`
	// Ayuda es un consejo que puede resolver el problema sin enviar el caso.
	Ayuda string `json:"ayuda,omitempty"`
	// DetalleObligatorio: la causa no se entiende sin una descripción.
	DetalleObligatorio bool `json:"detalle_obligatorio"`
}

// helpDesk reúne los límites de la mesa de ayuda.
type helpDesk struct {
	// perIP cuenta los envíos de cada dirección IP en la última hora.
	perIP *ratelimit.Limiter
	// maxPerDay es el tope de casos nuevos en 24 horas. Con 0 no hay tope.
	maxPerDay int
}

func newHelpDesk(perHour, maxPerDay int) *helpDesk {
	return &helpDesk{perIP: ratelimit.New(perHour, time.Hour), maxPerDay: maxPerDay}
}

// helpDeskReasons es la lista de causas, en el orden en que se muestran. Es la
// única fuente: la interfaz la pide aquí y la base solo exige el formato del
// código, así que agregar una causa es agregar una línea.
func (a *app) helpDeskReasons() []helpDeskReason {
	lock := max(1, int(math.Ceil(a.cfg.lockDuration.Minutes())))
	return []helpDeskReason{
		{Code: "OLVIDE_CONTRASENA", Label: "Olvidé mi contraseña"},
		{Code: "USUARIO_BLOQUEADO", Label: "Mi usuario está bloqueado",
			Ayuda: fmt.Sprintf("El bloqueo por intentos fallidos se quita solo a los %d minutos. Si ya esperaste y sigues sin poder entrar, envía el caso.", lock)},
		{Code: "ERROR_APLICACION", Label: "La aplicación muestra un error", DetalleObligatorio: true,
			Ayuda: "Cuéntanos qué estabas haciendo y qué mensaje apareció."},
		{Code: "OTRO", Label: "Otro motivo", DetalleObligatorio: true},
	}
}

// helpDeskRetiredReasons son motivos que el formulario ya no ofrece pero que
// pueden tener casos guardados: la bandeja y los avisos siguen mostrando su
// texto. La verificación en dos pasos se retiró de la plataforma.
var helpDeskRetiredReasons = map[string]string{
	"CODIGO_DOS_PASOS": "Problema con el código de dos pasos (motivo retirado)",
}

// routesHelpDesk registra las rutas de la mesa de ayuda. Son públicas: las usa
// la pantalla de ingreso, antes de que exista una sesión.
func (a *app) routesHelpDesk(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/mesa-ayuda/motivos", a.handleHelpDeskReasons)
	mux.HandleFunc("POST /api/mesa-ayuda/casos", a.handleHelpDeskCase)
}

// handleHelpDeskReasons entrega las causas que ofrece el formulario y sus
// límites de texto. No expone nada secreto.
func (a *app) handleHelpDeskReasons(w http.ResponseWriter, _ *http.Request) {
	httpx.JSON(w, http.StatusOK, map[string]any{
		"motivos":     a.helpDeskReasons(),
		"detalle_min": helpDeskDetailMin,
		"detalle_max": helpDeskDetailMax,
	})
}

// handleHelpDeskCase guarda un caso. Responde lo mismo si el caso es nuevo o
// si ya había uno abierto de esa cédula y motivo.
func (a *app) handleHelpDeskCase(w http.ResponseWriter, r *http.Request) {
	// Un formulario o un guion de otro sitio no puede añadir esta cabecera sin
	// que el navegador pida permiso antes, y la API no se lo da (no hay CORS).
	if r.Header.Get(clientHeader) == "" {
		httpx.Error(w, http.StatusBadRequest, "invalid_request", "Solicitud inválida.")
		return
	}
	ip := httpx.ClientIP(r)
	if !a.helpdesk.perIP.Allow(ip) {
		_, wait := a.helpdesk.perIP.Blocked(ip)
		mins := max(1, int(math.Ceil(wait.Minutes())))
		w.Header().Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(wait.Seconds())))))
		httpx.Error(w, http.StatusTooManyRequests, "too_many_requests",
			fmt.Sprintf("Ya se enviaron varias solicitudes desde esta red. Intenta de nuevo en %d min o avisa a tu supervisor.", mins))
		return
	}
	var in struct {
		Motivo         string `json:"motivo"`
		Cedula         string `json:"cedula"`
		Nombre         string `json:"nombre"`
		Telefono       string `json:"telefono"`
		Detalle        string `json:"detalle"`
		TurnstileToken string `json:"turnstile_token"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	ctx := r.Context()
	if a.turnstile.enabled() {
		ok, err := a.turnstile.verify(ctx, in.TurnstileToken, ip)
		if err != nil {
			slog.Error("no se pudo verificar turnstile", "err", err)
			httpx.Error(w, http.StatusServiceUnavailable, "bot_check_unavailable",
				"No se pudo completar la verificación de seguridad. Intenta de nuevo en un momento.")
			return
		}
		if !ok {
			httpx.Error(w, http.StatusForbidden, "bot_check_failed",
				"No pudimos verificar que eres una persona. Completa la verificación e intenta de nuevo.")
			return
		}
	}

	errs := map[string]string{}
	var reason *helpDeskReason
	for _, m := range a.helpDeskReasons() {
		if m.Code == in.Motivo {
			reason = &m
			break
		}
	}
	if reason == nil {
		errs["motivo"] = "Selecciona un motivo de la lista."
	}
	// Cada texto se limpia antes de validarlo: lo que no es texto se quita y
	// lo que queda debe cumplir la regla del campo.
	cedula := governance.NormalizeUsername(helpDeskClean(in.Cedula))
	if !governance.ValidCedula(cedula) {
		errs["cedula"] = governance.CedulaRuleMessage
	}
	// El nombre se guarda como el de los usuarios (Ana María Pérez). Se exige
	// además que solo tenga letras, porque aquí lo escribe cualquiera.
	nombre := governance.NormalizeLabel(helpDeskClean(in.Nombre))
	if n := utf8.RuneCountInString(nombre); n < helpDeskNameMin || n > helpDeskNameMax ||
		!governance.ValidName(governance.NormalizeName(nombre)) {
		errs["nombre"] = fmt.Sprintf("Escribe tu nombre completo (%d a %d letras, sin números ni símbolos).",
			helpDeskNameMin, helpDeskNameMax)
	}
	telefono := governance.NormalizePhone(helpDeskClean(in.Telefono))
	if !governance.ValidPhone(telefono) {
		errs["telefono"] = "Debe tener exactamente 10 dígitos."
	}
	detalle := cleanHelpDeskText(in.Detalle)
	switch n := utf8.RuneCountInString(detalle); {
	case n > helpDeskDetailMax:
		errs["detalle"] = fmt.Sprintf("El detalle no puede superar %d caracteres.", helpDeskDetailMax)
	case reason != nil && reason.DetalleObligatorio && n < helpDeskDetailMin:
		errs["detalle"] = fmt.Sprintf("Cuéntanos qué pasó (mínimo %d caracteres).", helpDeskDetailMin)
	}
	if len(errs) > 0 {
		httpx.FieldErrors(w, errs)
		return
	}

	var detalleArg *string
	if detalle != "" {
		detalleArg = &detalle
	}
	maxPerDay := a.helpdesk.maxPerDay
	if maxPerDay <= 0 {
		maxPerDay = math.MaxInt32
	}
	perAddress := a.mailCfg.perAddress
	if perAddress <= 0 {
		perAddress = math.MaxInt32
	}
	telefonoCifrado, err := a.cipher.Encrypt(pii.Phone, telefono)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	// Una sola sentencia: cuenta los casos de las últimas 24 horas y, si aún
	// caben, inserta el caso. Si la persona ya tiene uno abierto con ese
	// motivo no crea otro: le suma un reintento y deja intactos sus datos.
	// El caso nuevo se queda con el correo registrado del usuario de esa
	// cédula (cifrado y con su huella, tal como está en users) y, si lo hay,
	// deja en la cola el aviso de recibido. El aviso no se envía si esa
	// dirección ya llegó al tope del día.
	var full bool
	var created *bool
	var aviso *string
	err = a.pool.QueryRow(ctx, `
		WITH recientes AS (
			SELECT count(*) AS n FROM mesa_ayuda_casos
			 WHERE created_at > now() - interval '24 hours'),
		usuario AS (
			SELECT email, email_hash FROM users WHERE username = $2::text AND email IS NOT NULL),
		mismo_correo AS (
			SELECT count(*) AS n FROM mesa_ayuda_casos
			 WHERE correo_hash = (SELECT email_hash FROM usuario)
			   AND created_at > now() - interval '24 hours'),
		caso AS (
			INSERT INTO mesa_ayuda_casos (motivo, cedula, nombre, telefono_contacto, detalle, ip, user_agent,
			                              correo, correo_hash)
			SELECT $1::text, $2::text, $3::text, $4::text, $5::text, $6::text, $7::text,
			       (SELECT email FROM usuario), (SELECT email_hash FROM usuario)
			  FROM recientes WHERE n < $8::bigint
			ON CONFLICT (cedula, motivo) WHERE estado IN ('ABIERTO', 'EN_PROCESO')
			DO UPDATE SET reintentos = mesa_ayuda_casos.reintentos + 1, ultimo_intento_at = now()
			RETURNING id, reintentos = 0 AS nuevo, correo IS NOT NULL AS con_correo),
		aviso AS (
			INSERT INTO mesa_ayuda_correos (caso_id, tipo, estado, error)
			SELECT caso.id, 'RECIBIDO',
			       CASE WHEN m.n >= $9::bigint THEN 'OMITIDO' ELSE 'PENDIENTE' END,
			       CASE WHEN m.n >= $9::bigint THEN 'Tope de avisos a esta dirección en 24 horas.' END
			  FROM caso, mismo_correo m WHERE caso.nuevo AND caso.con_correo
			RETURNING estado)
		SELECT (SELECT n FROM recientes) >= $8::bigint, (SELECT nuevo FROM caso), (SELECT estado FROM aviso)`,
		reason.Code, cedula, nombre, telefonoCifrado, detalleArg, cleanHelpDeskMeta(ip, helpDeskIPMax),
		cleanHelpDeskMeta(r.UserAgent(), helpDeskUserAgentMax), maxPerDay, perAddress).Scan(&full, &created, &aviso)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if aviso != nil && *aviso == mailPendiente {
		a.mailer.notify()
	}
	if created == nil && full {
		slog.Warn("mesa de ayuda: se alcanzó el tope de casos en 24 horas", "tope", maxPerDay)
		w.Header().Set("Retry-After", "3600")
		httpx.Error(w, http.StatusServiceUnavailable, "helpdesk_unavailable",
			"La mesa de ayuda recibió demasiadas solicitudes hoy. Avisa a tu supervisor o intenta más tarde.")
		return
	}
	// Sin datos de la persona en el registro: ni la cédula ni el teléfono.
	slog.Info("mesa de ayuda: caso recibido", "motivo", reason.Code, "nuevo", created != nil && *created)
	httpx.JSON(w, http.StatusCreated, map[string]bool{"recibido": true})
}

// helpDeskClean quita de lo que escribe la persona lo que no es texto: bytes
// que no son UTF-8 y caracteres de control, entre ellos el byte nulo, que la
// base no admite. Conserva los espacios y los saltos de línea.
func helpDeskClean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && !unicode.IsSpace(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
}

// cleanHelpDeskText prepara el detalle: lo limpia, une los espacios repetidos
// de cada línea y recorta los extremos. Conserva los saltos de línea.
func cleanHelpDeskText(s string) string {
	return governance.NormalizeObservation(helpDeskClean(s))
}

// cleanHelpDeskMeta deja en una línea de texto válido, de máximo n caracteres,
// un dato que llega en una cabecera (el navegador o la dirección IP). Vacío
// se guarda como NULL.
func cleanHelpDeskMeta(s string, n int) *string {
	s = governance.CollapseSpaces(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, "")))
	if r := []rune(s); len(r) > n {
		s = strings.TrimSpace(string(r[:n]))
	}
	if s == "" {
		return nil
	}
	return &s
}
