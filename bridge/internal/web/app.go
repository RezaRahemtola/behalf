package web

import (
	"embed"
	"encoding/json"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
)

// appFS is the Vite build of web/ (make web). Without a build only .gitkeep
// is present and /app/ serves a notice; "all:" keeps the directory embeddable
// then.
//
//go:embed all:appdist
var appFS embed.FS

// App enables the web app at /app/ and its /api endpoints.
type App struct {
	// RPCPublic is the node RPC URL the browser wallet signs against.
	RPCPublic string
	// Lookback is how many blocks of history the app searches; default 100000.
	Lookback int64
	// MaxStreams and MaxStreamsPerIP cap open event streams; defaults 256
	// and 4.
	MaxStreams      int
	MaxStreamsPerIP int
}

const (
	appCSP = "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self' data:; font-src 'self'; " +
		"base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
	notBuilt = "web app not built: make web\n"
)

func (a *App) defaults() {
	if a.Lookback == 0 {
		a.Lookback = 100000
	}
	if a.MaxStreams == 0 {
		a.MaxStreams = 256
	}
	if a.MaxStreamsPerIP == 0 {
		a.MaxStreamsPerIP = 4
	}
}

func (s *Server) registerApp(mux *http.ServeMux) {
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/app/", http.StatusFound)
	})
	mux.Handle("GET /app/{path...}", http.HandlerFunc(s.serveApp))
	mux.Handle("GET /api/config", s.limited(http.HandlerFunc(s.apiConfig)))
	s.registerAPI(mux)
}

// serveApp serves a built file, or index.html for any other path outside
// assets/ so client-side routes survive a reload.
func (s *Server) serveApp(w http.ResponseWriter, r *http.Request) {
	s.securityHeaders(w, appCSP)
	name := path.Clean("/" + r.PathValue("path"))[1:]
	if name == "" {
		name = "index.html"
	}
	assets := name == "assets" || strings.HasPrefix(name, "assets/")
	bz, err := fs.ReadFile(s.appFS, name)
	if err != nil || name == ".gitkeep" {
		if assets || (path.Ext(name) != "" && name != "index.html") {
			http.NotFound(w, r)
			return
		}
		name = "index.html"
		if bz, err = fs.ReadFile(s.appFS, name); err != nil {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusServiceUnavailable)
			w.Write([]byte(notBuilt))
			return
		}
	}
	h := w.Header()
	h.Set("Content-Type", contentType(name))
	if assets {
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		h.Set("Cache-Control", "no-cache")
	}
	w.Write(bz)
}

func contentType(name string) string {
	switch path.Ext(name) {
	case ".js":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".html":
		return "text/html; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".woff2":
		return "font/woff2"
	}
	if t := mime.TypeByExtension(path.Ext(name)); t != "" {
		return t
	}
	return "application/octet-stream"
}

type apiConfig struct {
	ChainID     string              `json:"chainId"`
	RPCPublic   string              `json:"rpcPublic"`
	Gnoweb      string              `json:"gnoweb"`
	Escrow      string              `json:"escrow"`
	AgentsRealm string              `json:"agentsRealm"`
	Namespace   string              `json:"namespace"`
	Gas         map[string]GasEntry `json:"gas"`
}

func (s *Server) apiConfig(w http.ResponseWriter, r *http.Request) {
	bz, err := json.Marshal(apiConfig{
		ChainID: s.cfg.ChainID, RPCPublic: s.cfg.App.RPCPublic, Gnoweb: s.gnoweb,
		Escrow: s.cfg.Escrow, AgentsRealm: s.cfg.AgentsRealm, Namespace: s.cfg.Namespace,
		Gas: GasTable(),
	})
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.Write(bz)
}
