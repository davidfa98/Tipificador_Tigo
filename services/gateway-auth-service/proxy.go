package main

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"time"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/config"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
)

// route asocia un prefijo público con el microservicio interno que lo atiende.
type route struct {
	prefix string
	envVar string
	defURL string
}

var routes = []route{
	{"/api/catalogs", "CATALOG_SERVICE_URL", "http://localhost:8082"},
	{"/api/form", "CATALOG_SERVICE_URL", "http://localhost:8082"},
	{"/api/solicitudes", "LEADS_SERVICE_URL", "http://localhost:8083"},
	{"/api/queue", "LEADS_SERVICE_URL", "http://localhost:8083"},
	{"/api/gestion", "LEADS_SERVICE_URL", "http://localhost:8083"},
	{"/api/search", "SEARCH_SERVICE_URL", "http://localhost:8084"},
	{"/api/reports", "SEARCH_SERVICE_URL", "http://localhost:8084"},
}

// registerProxies publica los microservicios internos detrás del gateway.
// El gateway rechaza en el borde cualquier solicitud sin token válido; cada
// microservicio vuelve a validar el token y aplica sus propios permisos.
func registerProxies(mux *http.ServeMux, guard *auth.Guard) error {
	transport := &http.Transport{
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   20,
		IdleConnTimeout:       90 * time.Second,
		ResponseHeaderTimeout: 25 * time.Second,
	}
	proxies := map[string]*httputil.ReverseProxy{}
	for _, rt := range routes {
		raw := config.Get(rt.envVar, rt.defURL)
		proxy, ok := proxies[raw]
		if !ok {
			target, err := url.Parse(raw)
			if err != nil || target.Host == "" {
				return fmt.Errorf("%s inválida: %q", rt.envVar, raw)
			}
			proxy = &httputil.ReverseProxy{
				Transport: transport,
				Rewrite: func(pr *httputil.ProxyRequest) {
					pr.SetURL(target)
					pr.SetXForwarded()
					pr.Out.Header.Set("X-Request-Id", pr.In.Header.Get("X-Request-Id"))
				},
				// El gateway ya puso sus cabeceras de seguridad y el
				// identificador de la solicitud. Las mismas cabeceras del
				// microservicio se quitan para que no salgan repetidas
				// ("DENY, DENY"), que algunos navegadores leen como inválidas.
				ModifyResponse: func(res *http.Response) error {
					for _, h := range httpx.SecurityHeaders {
						res.Header.Del(h)
					}
					res.Header.Del("X-Request-Id")
					return nil
				},
				ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
					slog.Error("microservicio no disponible", "err", err, "path", r.URL.Path)
					httpx.Error(w, http.StatusBadGateway, "service_unavailable",
						"El servicio no está disponible en este momento. Intenta de nuevo.")
				},
			}
			proxies[raw] = proxy
		}
		p := proxy
		h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, err := guard.Authenticate(r); err != nil {
				httpx.Error(w, http.StatusUnauthorized, "unauthorized", "Sesión inválida o vencida. Inicia sesión de nuevo.")
				return
			}
			p.ServeHTTP(w, r)
		})
		// El prefijo exacto y todo su subárbol.
		mux.Handle(rt.prefix, h)
		mux.Handle(rt.prefix+"/", h)
	}
	return nil
}
