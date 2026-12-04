package diagnostics

import (
	"fmt"
	"net/http"
	"net/http/pprof"
	"path"
	"strings"

	"github.com/Fallen-Breath/pavonis/internal/config"
	"github.com/Fallen-Breath/pavonis/internal/constants"
	"github.com/Fallen-Breath/pavonis/internal/utils"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

type Server struct {
	cfg *config.DiagnosticsConfig
}

func NewServer(cfg *config.DiagnosticsConfig) *Server {
	return &Server{
		cfg: cfg,
	}
}

func (s *Server) CreateHttpServer() *http.Server {
	var metrics http.Handler
	if *s.cfg.Metrics.Enabled {
		metrics = promhttp.Handler()
	}
	return &http.Server{
		Addr: *s.cfg.Listen,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reqPath := r.URL.EscapedPath()
			if reqPath == "/" {
				fmt.Fprintf(w, "Pavonis v%s", constants.Version)
				return
			}
			if metrics != nil && reqPath == *s.cfg.Metrics.Path {
				metrics.ServeHTTP(w, r)
				return
			}
			if s.cfg.Pprof.Enabled {
				if rest, ok := utils.CutPathPrefix(reqPath, *s.cfg.Pprof.PathPrefix); ok {
					servePprof(w, r, rest)
					return
				}
			}
			http.NotFound(w, r)
		}),
	}
}

func servePprof(w http.ResponseWriter, r *http.Request, rest string) {
	switch rest {
	case "":
		target := *r.URL
		utils.SetEscapedPath(&target, "./"+path.Base(target.EscapedPath())+"/")
		w.Header().Set("Location", target.RequestURI())
		w.WriteHeader(http.StatusMovedPermanently)
	case "/":
		// Index also dispatches named profiles when the URL starts with /debug/pprof/.
		indexRequest := r.Clone(r.Context())
		indexRequest.URL.Path = "/debug/pprof/"
		indexRequest.URL.RawPath = ""
		pprof.Index(w, indexRequest)
	case "/cmdline":
		pprof.Cmdline(w, r)
	case "/profile":
		pprof.Profile(w, r)
	case "/symbol":
		pprof.Symbol(w, r)
	case "/trace":
		pprof.Trace(w, r)
	default:
		pprof.Handler(strings.TrimPrefix(rest, "/")).ServeHTTP(w, r)
	}
}
