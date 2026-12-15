// Package httpx reúne utilidades HTTP comunes a todos los microservicios:
// respuestas JSON, errores con formato único, middlewares y arranque del servidor.
package httpx

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/config"
)

// ErrorBody es el contrato de error de todas las APIs.
type ErrorBody struct {
	Error ErrorDetail `json:"error"`
}

// ErrorDetail describe el error; Fields trae mensajes por campo del formulario.
type ErrorDetail struct {
	Code    string            `json:"code"`
	Message string            `json:"message"`
	Fields  map[string]string `json:"fields,omitempty"`
}

// JSON escribe una respuesta JSON.
func JSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if v != nil {
		_ = json.NewEncoder(w).Encode(v)
	}
}

// Error escribe un error con el contrato común.
func Error(w http.ResponseWriter, status int, code, message string) {
	JSON(w, status, ErrorBody{Error: ErrorDetail{Code: code, Message: message}})
}

// FieldErrors escribe un 422 con errores por campo.
func FieldErrors(w http.ResponseWriter, fields map[string]string) {
	JSON(w, http.StatusUnprocessableEntity, ErrorBody{Error: ErrorDetail{
		Code: "validation_error", Message: "Revisa los campos marcados.", Fields: fields,
	}})
}

// Internal registra el error real y responde un 500 genérico.
func Internal(w http.ResponseWriter, r *http.Request, err error) {
	slog.Error("error interno", "err", err, "path", r.URL.Path, "request_id", r.Header.Get("X-Request-Id"))
	Error(w, http.StatusInternalServerError, "internal_error", "Ocurrió un error interno. Intenta de nuevo.")
}

// Decode lee el cuerpo JSON (máximo 1 MB) y rechaza campos desconocidos.
func Decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		Error(w, http.StatusBadRequest, "invalid_json", "El cuerpo de la solicitud no es un JSON válido.")
		return false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		Error(w, http.StatusBadRequest, "invalid_json", "El cuerpo de la solicitud no es un JSON válido.")
		return false
	}
	return true
}

// PathID lee un identificador numérico positivo de la ruta.
func PathID(w http.ResponseWriter, r *http.Request, name string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil || id <= 0 {
		Error(w, http.StatusBadRequest, "invalid_id", "Identificador inválido.")
		return 0, false
	}
	return id, true
}

// clientIPHeader es la cabecera en la que el borde de la plataforma entrega la
// IP real del cliente (en DigitalOcean App Platform, do-connecting-ip).
var clientIPHeader = config.Get("CLIENT_IP_HEADER", "")

// ClientIP obtiene la IP del cliente detrás del balanceador. De ella dependen
// los límites contra bots, así que no puede tomarse de un dato que el cliente
// controle:
//
//  1. Si CLIENT_IP_HEADER está definida se usa esa cabecera, que escribe el
//     borde de la plataforma.
//  2. Si no, la última dirección de X-Forwarded-For, que es la que agrega el
//     proxy más cercano (nginx en docker compose). Las anteriores las pudo
//     escribir el propio cliente para saltarse el límite.
//  3. Sin proxy, la dirección de la conexión.
func ClientIP(r *http.Request) string {
	if clientIPHeader != "" {
		if ip := strings.TrimSpace(r.Header.Get(clientIPHeader)); ip != "" {
			return ip
		}
	}
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		parts := strings.Split(xff, ",")
		if ip := strings.TrimSpace(parts[len(parts)-1]); ip != "" {
			return ip
		}
	}
	host := r.RemoteAddr
	if i := strings.LastIndex(host, ":"); i > 0 {
		host = host[:i]
	}
	return host
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (s *statusWriter) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusWriter) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// LivenessPath es la ruta de la comprobación de vida, disponible en todos los
// servicios. Responde mientras el proceso atienda peticiones y, a diferencia
// de /healthz, no consulta la base de datos: si la base se cae unos minutos,
// la plataforma no debe reiniciar los servicios, que se recuperan solos en
// cuanto la base vuelve.
const LivenessPath = "/livez"

// SecurityHeaders son las cabeceras de seguridad que lleva toda respuesta.
var SecurityHeaders = []string{
	"X-Content-Type-Options", "X-Frame-Options", "Referrer-Policy",
	"Content-Security-Policy", "Cross-Origin-Resource-Policy",
}

// setSecurityHeaders pone las cabeceras de seguridad de una API que solo
// entrega JSON: nada de lo que responde se puede interpretar como una página,
// incrustar en otra, ni leer desde otro sitio.
func setSecurityHeaders(h http.Header) {
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
}

// requestTimeout es el tiempo máximo de una petición (REQUEST_TIMEOUT_SECONDS).
// Queda por debajo del tiempo de escritura del servidor (30 s).
var requestTimeout = config.Seconds("REQUEST_TIMEOUT_SECONDS", 25)

// Wrap aplica los middlewares comunes: comprobación de vida, recuperación de
// pánicos, identificador de solicitud, cabeceras de seguridad y registro de
// acceso.
func Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == LivenessPath && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			JSON(w, http.StatusOK, map[string]string{"status": "ok"})
			return
		}
		start := time.Now()
		reqID := r.Header.Get("X-Request-Id")
		if reqID == "" {
			b := make([]byte, 8)
			_, _ = rand.Read(b)
			reqID = hex.EncodeToString(b)
			r.Header.Set("X-Request-Id", reqID)
		}
		w.Header().Set("X-Request-Id", reqID)
		setSecurityHeaders(w.Header())

		// Ninguna petición ocupa una conexión de la base más de este tiempo:
		// al vencer se cancela su consulta. Evita que una consulta atascada
		// (un bloqueo, una red lenta) retenga conexiones del pool, que es
		// pequeño, y deje esperando a los demás.
		if requestTimeout > 0 {
			ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
			defer cancel()
			r = r.WithContext(ctx)
		}

		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		defer func() {
			if rec := recover(); rec != nil {
				slog.Error("pánico recuperado", "panic", rec, "path", r.URL.Path, "request_id", reqID)
				Error(sw, http.StatusInternalServerError, "internal_error", "Ocurrió un error interno. Intenta de nuevo.")
			}
			if r.URL.Path != "/healthz" {
				slog.Info("http", "method", r.Method, "path", r.URL.Path, "status", sw.status,
					"ms", time.Since(start).Milliseconds(), "request_id", reqID)
			}
		}()
		next.ServeHTTP(sw, r)
	})
}

// Health responde el estado del servicio y de la base de datos. Es la
// comprobación de disponibilidad: mientras falle, la plataforma no le envía
// tráfico a esta copia del servicio.
func Health(service string, pool *pgxpool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		if pool != nil {
			if err := pool.Ping(ctx); err != nil {
				JSON(w, http.StatusServiceUnavailable, map[string]string{"service": service, "status": "db_down"})
				return
			}
		}
		JSON(w, http.StatusOK, map[string]string{"service": service, "status": "ok"})
	}
}

// SetupLogger configura el registro estructurado en JSON.
func SetupLogger(service string) {
	h := slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})
	slog.SetDefault(slog.New(h).With("service", service))
}

// Run arranca el servidor y lo detiene de forma ordenada ante SIGINT/SIGTERM.
func Run(service string, defaultPort int, handler http.Handler) error {
	addr := ":" + config.Get("PORT", strconv.Itoa(defaultPort))
	srv := &http.Server{
		Addr:              addr,
		Handler:           Wrap(handler),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       90 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		slog.Info("servicio iniciado", "addr", addr)
		errCh <- srv.ListenAndServe()
	}()
	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		slog.Info("deteniendo servicio")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	}
}
