package main

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Instance is one running model server (llama-server or llamafile) on 127.0.0.1.
type Instance struct {
	ID        string    `json:"id"`
	ModelID   string    `json:"model_id"`
	ModelName string    `json:"model_name"`
	Engine    string    `json:"engine"`
	Port      int       `json:"port"`
	Ctx       int       `json:"ctx"`
	Status    string    `json:"status"` // loading | ready | stopped | error
	Error     string    `json:"error,omitempty"`
	Started   time.Time `json:"started"`
	LoadSecs  float64   `json:"load_secs"`
	Warning   string    `json:"warning,omitempty"`

	apiKey string
	cmd    *exec.Cmd
	mu     *sync.Mutex
	log    []string
	exited chan struct{}
}

func (in *Instance) appendLog(line string) {
	in.mu.Lock()
	in.log = append(in.log, line)
	if len(in.log) > 400 {
		in.log = in.log[len(in.log)-400:]
	}
	in.mu.Unlock()
}

type Runner struct {
	app  *App
	mu   sync.Mutex
	inst map[string]*Instance
	seq  int
}

func NewRunner(a *App) *Runner { return &Runner{app: a, inst: map[string]*Instance{}} }

func freePort(start int) int {
	for p := start; p < start+200; p++ {
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p))
		if err == nil {
			ln.Close()
			return p
		}
	}
	return 0
}

func randomKey() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (r *Runner) Start(modelID string, ctxSize int) (*Instance, error) {
	m, err := r.app.findModel(modelID)
	if err != nil {
		return nil, err
	}
	cfg := r.app.Config()
	eng, err := r.app.engines.Pick(cfg)
	if err != nil {
		return nil, err
	}
	if ctxSize <= 0 {
		ctxSize = cfg.CtxSize
	}
	r.mu.Lock()
	for _, in := range r.inst {
		if in.ModelID == modelID && (in.Status == "loading" || in.Status == "ready") {
			r.mu.Unlock()
			return in, nil // already running: reuse
		}
	}
	r.seq++
	id := "m" + strconv.Itoa(r.seq)
	port := 0
	used := map[int]bool{}
	for _, in := range r.inst {
		used[in.Port] = true
	}
	for p := 8800; port == 0 && p < 9000; p++ {
		if !used[p] && freePort(p) == p {
			port = p
		}
	}
	r.mu.Unlock()
	if port == 0 {
		return nil, errors.New("no free local port for the model server")
	}

	in := &Instance{ID: id, ModelID: m.ID, ModelName: m.Name, Engine: eng.Kind + " " + eng.Version,
		Port: port, Ctx: ctxSize, Status: "loading", Started: time.Now(), exited: make(chan struct{}), mu: new(sync.Mutex)}
	total, free := memoryInfo()
	if free > 0 && uint64(m.RAMNeed) > free {
		in.Warning = fmt.Sprintf("This model needs about %.1f GB but only %.1f GB of RAM is free right now (of %.0f GB). It may be slow or fail; stop other models or close apps.",
			gb(m.RAMNeed), float64(free)/gib, float64(total)/gib)
	}

	args := []string{"-m", m.mainFile, "--host", "127.0.0.1", "--port", strconv.Itoa(port), "-c", strconv.Itoa(ctxSize)}
	isLF := eng.Kind == "llamafile"
	oldLF := isLF && llamafileIsLegacy(eng.Version)
	if isLF {
		args = append([]string{"--server"}, args...)
		if oldLF {
			args = append(args, "--nobrowser") // 0.9.x opens a browser tab unless told not to
		}
	}
	if !oldLF {
		// Only our proxy knows the key, so other local programs/websites cannot use the model server.
		// (llama.cpp and llamafile 0.10+ support --api-key; llamafile 0.9.x does not.)
		in.apiKey = randomKey()
		args = append(args, "--api-key", in.apiKey)
	}
	if cfg.Threads > 0 {
		args = append(args, "-t", strconv.Itoa(cfg.Threads))
	}
	args = append(args, gpuArgs(cfg, isLF, detectGPU().Best != nil)...)
	cmd := engineCommand(eng.Path, isLF, args)
	cmd.Dir = filepath.Dir(eng.Path)
	cmd.Env = os.Environ()
	configureCmd(cmd)
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	in.cmd = cmd
	line := strings.Join(args, " ")
	if in.apiKey != "" { // never print the key (and never "replace" an empty one)
		line = strings.ReplaceAll(line, in.apiKey, "<key>")
	}
	in.appendLog("$ " + eng.Path + " " + line)
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("could not start engine: %w", err)
	}
	afterStart(cmd)

	r.mu.Lock()
	r.inst[id] = in
	r.mu.Unlock()

	go func() {
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64*1024), 1<<20)
		for sc.Scan() {
			in.appendLog(sc.Text())
		}
	}()
	go func() {
		err := cmd.Wait()
		pw.Close()
		in.mu.Lock()
		if in.Status != "stopped" {
			in.Status = "error"
			in.Error = "engine exited"
			if err != nil {
				in.Error += ": " + err.Error()
			}
			in.Error += " — see the log for details (often: not enough RAM, or a model architecture this engine does not support)."
		}
		in.mu.Unlock()
		close(in.exited)
	}()
	go r.waitReady(in)
	return in, nil
}

// gpuArgs: in "auto" mode llama.cpp offloads as many layers as fit in free VRAM by itself
// (its -ngl default is "auto" with --fit on), so nothing is passed. llamafile stays on the CPU
// unless the user sets a layer count, because its GPU support is less predictable.
func gpuArgs(cfg Config, isLlamafile, hasGPU bool) []string {
	switch cfg.GPUMode {
	case "cpu":
		if isLlamafile {
			// "--gpu disable" also skips llamafile's GPU probing, which can abort on machines
			// without a working Vulkan/CUDA driver.
			return []string{"--gpu", "disable", "-ngl", "0"}
		}
		return []string{"-ngl", "0"}
	case "manual":
		return []string{"-ngl", strconv.Itoa(cfg.GPULayers)}
	}
	if isLlamafile && !hasGPU {
		return []string{"--gpu", "disable"}
	}
	return nil
}

// llamafileIsLegacy reports llamafile 0.9.x and older (and a llamafile.exe copied to the stick
// by hand, which is almost always the 0.9.x file from the classic USB method). Those need
// --nobrowser and do not understand --api-key; 0.10+ is built on modern llama.cpp.
func llamafileIsLegacy(version string) bool {
	var major, minor int
	if _, err := fmt.Sscanf(version, "%d.%d", &major, &minor); err != nil {
		return true
	}
	return major == 0 && minor < 10
}

func (r *Runner) waitReady(in *Instance) {
	client := &http.Client{Timeout: 3 * time.Second}
	for {
		select {
		case <-in.exited:
			return
		case <-time.After(700 * time.Millisecond):
		}
		resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/health", in.Port))
		if err != nil {
			continue
		}
		resp.Body.Close()
		if resp.StatusCode == 200 {
			in.mu.Lock()
			if in.Status == "loading" {
				in.Status = "ready"
				in.LoadSecs = time.Since(in.Started).Seconds()
			}
			in.mu.Unlock()
			return
		}
	}
}

func (r *Runner) Stop(id string) error {
	r.mu.Lock()
	in, ok := r.inst[id]
	r.mu.Unlock()
	if !ok {
		return errors.New("no such running model")
	}
	in.mu.Lock()
	in.Status = "stopped"
	in.mu.Unlock()
	killProcess(in.cmd)
	select {
	case <-in.exited:
	case <-time.After(5 * time.Second):
	}
	r.mu.Lock()
	delete(r.inst, id)
	r.mu.Unlock()
	return nil
}

func (r *Runner) StopAll() {
	r.mu.Lock()
	ids := make([]string, 0, len(r.inst))
	for id := range r.inst {
		ids = append(ids, id)
	}
	r.mu.Unlock()
	for _, id := range ids {
		_ = r.Stop(id)
	}
}

func (r *Runner) List() []Instance {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []Instance{}
	for _, in := range r.inst {
		in.mu.Lock()
		out = append(out, Instance{ID: in.ID, ModelID: in.ModelID, ModelName: in.ModelName, Engine: in.Engine, Port: in.Port,
			Ctx: in.Ctx, Status: in.Status, Error: in.Error, Started: in.Started, LoadSecs: in.LoadSecs, Warning: in.Warning})
		in.mu.Unlock()
	}
	return out
}

func (r *Runner) IsModelRunning(modelID string) bool {
	for _, in := range r.List() {
		if in.ModelID == modelID && (in.Status == "loading" || in.Status == "ready") {
			return true
		}
	}
	return false
}

func (r *Runner) get(id string) *Instance {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.inst[id]
}

// ------------------------------------------------------------------ HTTP

func (a *App) hInstances(w http.ResponseWriter, r *http.Request) { writeJSON(w, a.run.List()) }

func (a *App) hStartInstance(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ModelID string `json:"model_id"`
		Ctx     int    `json:"ctx"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, 400, err)
		return
	}
	in, err := a.run.Start(req.ModelID, req.Ctx)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	writeJSON(w, map[string]string{"id": in.ID, "warning": in.Warning})
}

func (a *App) hStopInstance(w http.ResponseWriter, r *http.Request) {
	if err := a.run.Stop(r.PathValue("id")); err != nil {
		writeErr(w, 404, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (a *App) hInstanceLog(w http.ResponseWriter, r *http.Request) {
	in := a.run.get(r.PathValue("id"))
	if in == nil {
		writeErr(w, 404, errors.New("no such running model"))
		return
	}
	in.mu.Lock()
	lines := append([]string(nil), in.log...)
	in.mu.Unlock()
	writeJSON(w, lines)
}

// hChat proxies an OpenAI-style streaming chat request to the model's local server.
func (a *App) hChat(w http.ResponseWriter, r *http.Request) {
	in := a.run.get(r.PathValue("id"))
	if in == nil {
		writeErr(w, 404, errors.New("this model is not running — start it from the Library"))
		return
	}
	in.mu.Lock()
	st := in.Status
	in.mu.Unlock()
	if st != "ready" {
		writeErr(w, 409, errors.New("model is still loading"))
		return
	}
	target, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", in.Port))
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.URL.Path = "/v1/chat/completions"
			pr.Out.Header.Del("X-AirGap-Token")
			pr.Out.Header.Del("Cookie")
			pr.Out.Header.Del("Origin")
			if in.apiKey != "" {
				pr.Out.Header.Set("Authorization", "Bearer "+in.apiKey)
			}
		},
		FlushInterval: -1,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			writeErr(w, 502, fmt.Errorf("model server error: %w", err))
		},
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<20)
	proxy.ServeHTTP(w, r)
}
