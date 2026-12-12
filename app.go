package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Config is persisted to data/config.json on the drive.
type Config struct {
	Engine        string `json:"engine"`         // preferred engine: "llamacpp" or "llamafile"
	EngineVariant string `json:"engine_variant"` // llama.cpp build: "cpu" or "vulkan"
	Threads       int    `json:"threads"`        // 0 = engine default
	CtxSize       int    `json:"ctx_size"`       // context window for new model runs
	GPULayers     int    `json:"gpu_layers"`     // 0 = CPU only; 999 = offload all (needs GPU build)
	MaxParallel   int    `json:"max_parallel_downloads"`
}

func defaultConfig() Config {
	return Config{Engine: "llamacpp", EngineVariant: "cpu", CtxSize: 8192, MaxParallel: 2}
}

type App struct {
	Root, Data string
	token      string
	port       int

	cfgMu sync.Mutex
	cfg   Config

	hf      *HFClient
	dl      *Downloader
	engines *Engines
	run     *Runner
	quit    chan struct{}
	quitOne sync.Once
}

func NewApp(root, data string) (*App, error) {
	for _, d := range []string{"models", "engines", "chats", "logs"} {
		if err := os.MkdirAll(filepath.Join(data, d), 0o755); err != nil {
			return nil, err
		}
	}
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	a := &App{Root: root, Data: data, token: hex.EncodeToString(b), quit: make(chan struct{})}
	a.cfg = defaultConfig()
	if raw, err := os.ReadFile(filepath.Join(data, "config.json")); err == nil {
		_ = json.Unmarshal(raw, &a.cfg)
	}
	if a.cfg.CtxSize <= 0 {
		a.cfg.CtxSize = 8192
	}
	if a.cfg.MaxParallel <= 0 {
		a.cfg.MaxParallel = 2
	}
	a.hf = NewHFClient()
	a.engines = NewEngines(a)
	a.dl = NewDownloader(a)
	a.run = NewRunner(a)
	return a, nil
}

func (a *App) Config() Config {
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	return a.cfg
}

func (a *App) SaveConfig(c Config) error {
	if c.Engine != "llamacpp" && c.Engine != "llamafile" {
		return errors.New("engine must be llamacpp or llamafile")
	}
	if c.EngineVariant != "cpu" && c.EngineVariant != "vulkan" {
		c.EngineVariant = "cpu"
	}
	if c.CtxSize < 512 || c.CtxSize > 262144 {
		return errors.New("context size must be between 512 and 262144")
	}
	if c.Threads < 0 || c.Threads > 256 || c.GPULayers < 0 || c.GPULayers > 999 {
		return errors.New("threads or GPU layers out of range")
	}
	if c.MaxParallel < 1 || c.MaxParallel > 6 {
		c.MaxParallel = 2
	}
	a.cfgMu.Lock()
	a.cfg = c
	a.cfgMu.Unlock()
	raw, _ := json.MarshalIndent(c, "", "  ")
	return os.WriteFile(filepath.Join(a.Data, "config.json"), raw, 0o644)
}

func (a *App) Shutdown() {
	a.dl.CancelAll()
	a.run.StopAll()
}

func (a *App) RequestQuit() { a.quitOne.Do(func() { close(a.quit) }) }

// ---------------------------------------------------------------- HTTP layer

func (a *App) routes() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(webFS, "web")
	fileServer := http.FileServer(http.FS(static))

	mux.HandleFunc("GET /{$}", a.handleIndex)
	mux.Handle("GET /static/", http.StripPrefix("/static/", fileServer))

	api := http.NewServeMux()
	api.HandleFunc("GET /api/system", a.hSystem)
	api.HandleFunc("GET /api/online", a.hOnline)
	api.HandleFunc("GET /api/config", a.hGetConfig)
	api.HandleFunc("PUT /api/config", a.hPutConfig)
	api.HandleFunc("POST /api/quit", a.hQuit)

	api.HandleFunc("GET /api/hf/search", a.hHFSearch)
	api.HandleFunc("GET /api/hf/model", a.hHFModel)

	api.HandleFunc("GET /api/downloads", a.hDownloads)
	api.HandleFunc("POST /api/downloads", a.hStartDownloads)
	api.HandleFunc("DELETE /api/downloads/{id}", a.hCancelDownload)
	api.HandleFunc("POST /api/downloads/clear", a.hClearDownloads)

	api.HandleFunc("GET /api/models", a.hModels)
	api.HandleFunc("DELETE /api/models", a.hDeleteModel)
	api.HandleFunc("POST /api/models/launcher", a.hMakeLauncher)

	api.HandleFunc("GET /api/engines", a.hEngines)
	api.HandleFunc("POST /api/engines/install", a.hInstallEngine)

	api.HandleFunc("GET /api/instances", a.hInstances)
	api.HandleFunc("POST /api/instances", a.hStartInstance)
	api.HandleFunc("DELETE /api/instances/{id}", a.hStopInstance)
	api.HandleFunc("GET /api/instances/{id}/log", a.hInstanceLog)
	api.HandleFunc("POST /api/chat/{id}", a.hChat)

	api.HandleFunc("GET /api/chats", a.hListChats)
	api.HandleFunc("GET /api/chats/{id}", a.hGetChat)
	api.HandleFunc("PUT /api/chats/{id}", a.hPutChat)
	api.HandleFunc("DELETE /api/chats/{id}", a.hDeleteChat)

	mux.Handle("/api/", a.guard(api))
	return a.hostCheck(securityHeaders(mux))
}

// hostCheck blocks DNS-rebinding: only requests addressed to our loopback origin are served.
func (a *App) hostCheck(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		if host != "127.0.0.1" && host != "localhost" {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// guard requires the per-session token that is only embedded in our own page.
// Other websites open in the same browser cannot read it, so they cannot drive the API.
func (a *App) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-AirGap-Token") != a.token {
			http.Error(w, "missing or bad session token — reload the page", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

func (a *App) handleIndex(w http.ResponseWriter, r *http.Request) {
	raw, err := webFS.ReadFile("web/index.html")
	if err != nil {
		http.Error(w, "ui missing", 500)
		return
	}
	page := strings.Replace(string(raw), "__AIRGAP_TOKEN__", a.token, 1)
	page = strings.Replace(page, "__AIRGAP_VERSION__", strings.TrimPrefix(version, "v"), -1)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(page))
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

func readJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 8<<20))
	return dec.Decode(v)
}
