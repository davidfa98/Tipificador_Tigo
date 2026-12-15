package httpx

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
)

// Políticas de caché de una respuesta con ETag.
const (
	// CacheNoStore: el navegador no guarda la respuesta. Es la política de
	// todo lo que lleva datos de clientes o de la operación. La interfaz
	// conserva la última copia en memoria y la revalida con If-None-Match.
	CacheNoStore = "no-store"
	// CacheRevalidate: el navegador puede guardar la respuesta, solo para este
	// usuario, y debe revalidarla siempre antes de usarla. Para datos de
	// configuración sin información personal, como los catálogos.
	CacheRevalidate = "private, no-cache"
)

// Encoded es una respuesta JSON ya serializada, con la huella de su contenido.
// Las cachés la guardan así para no volver a serializar en cada petición.
type Encoded struct {
	Body []byte
	ETag string
}

// Encode serializa v una sola vez y calcula su ETag.
//
// El ETag es débil (W/"…"): identifica el contenido, no los bytes exactos, y
// así sigue siendo válido cuando el borde de la plataforma comprime la
// respuesta.
func Encode(v any) (Encoded, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return Encoded{}, err
	}
	b = append(b, '\n')
	sum := sha256.Sum256(b)
	return Encoded{Body: b, ETag: `W/"` + base64.RawURLEncoding.EncodeToString(sum[:12]) + `"`}, nil
}

// etagMatches indica si la cabecera If-None-Match incluye el ETag dado. La
// comparación es débil, como pide el estándar para If-None-Match.
func etagMatches(header, etag string) bool {
	if header == "" || etag == "" {
		return false
	}
	want := strings.TrimPrefix(etag, "W/")
	for _, candidate := range strings.Split(header, ",") {
		candidate = strings.TrimSpace(candidate)
		if candidate == "*" || strings.TrimPrefix(candidate, "W/") == want {
			return true
		}
	}
	return false
}

// WriteEncoded entrega una respuesta ya serializada. Si el cliente ya tiene
// esa versión (If-None-Match) responde 304 sin cuerpo: no se vuelve a enviar
// ni a procesar lo que no cambió.
func WriteEncoded(w http.ResponseWriter, r *http.Request, e Encoded, cacheControl string) {
	h := w.Header()
	h.Set("Cache-Control", cacheControl)
	h.Set("ETag", e.ETag)
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) && etagMatches(r.Header.Get("If-None-Match"), e.ETag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(e.Body)
	}
}

// JSONRevalidated serializa v y lo entrega con ETag. Es el equivalente de JSON
// para lecturas que la interfaz consulta una y otra vez.
func JSONRevalidated(w http.ResponseWriter, r *http.Request, v any, cacheControl string) {
	e, err := Encode(v)
	if err != nil {
		Internal(w, r, err)
		return
	}
	WriteEncoded(w, r, e, cacheControl)
}
