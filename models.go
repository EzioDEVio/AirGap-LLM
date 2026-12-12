package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// Per-repository metadata written next to downloaded files: data/models/<owner>__<repo>/airgap-meta.json
type repoMeta struct {
	Repo     string                 `json:"repo"`
	Variants map[string]variantMeta `json:"variants"`
}

type variantMeta struct {
	Quant      string    `json:"quant"`
	Files      []VFile   `json:"files"`
	Verified   bool      `json:"sha256_verified"`
	Downloaded time.Time `json:"downloaded"`
	ParamsB    float64   `json:"params_b,omitempty"`
	ActiveB    float64   `json:"active_b,omitempty"`
	MoE        bool      `json:"moe,omitempty"`
	Arch       string    `json:"arch,omitempty"`
}

var metaMu sync.Mutex

func repoDirName(repo string) string { return strings.ReplaceAll(repo, "/", "__") }

func (a *App) repoDir(repo string) string { return filepath.Join(a.Data, "models", repoDirName(repo)) }

func (a *App) readMeta(repo string) repoMeta {
	m := repoMeta{Repo: repo, Variants: map[string]variantMeta{}}
	raw, err := os.ReadFile(filepath.Join(a.repoDir(repo), "airgap-meta.json"))
	if err == nil {
		_ = json.Unmarshal(raw, &m)
		if m.Variants == nil {
			m.Variants = map[string]variantMeta{}
		}
	}
	return m
}

func (a *App) updateMeta(repo string, fn func(*repoMeta)) error {
	metaMu.Lock()
	defer metaMu.Unlock()
	m := a.readMeta(repo)
	fn(&m)
	raw, _ := json.MarshalIndent(m, "", "  ")
	return os.WriteFile(filepath.Join(a.repoDir(repo), "airgap-meta.json"), raw, 0o644)
}

// installedVariantNames reports which variants of a repo are fully present on the drive.
func (a *App) installedVariantNames(repo string) map[string]bool {
	out := map[string]bool{}
	for name, v := range a.readMeta(repo).Variants {
		ok := len(v.Files) > 0
		for _, f := range v.Files {
			if st, err := os.Stat(filepath.Join(a.repoDir(repo), filepath.Base(f.Path))); err != nil || st.Size() != f.Size {
				ok = false
			}
		}
		out[name] = ok
	}
	return out
}

// InstalledModel is one runnable model on the drive (split GGUFs count once).
type InstalledModel struct {
	ID       string   `json:"id"` // path relative to the stick root, forward slashes
	Name     string   `json:"name"`
	Repo     string   `json:"repo"`
	Quant    string   `json:"quant"`
	Size     int64    `json:"size"`
	Parts    int      `json:"parts"`
	Verified bool     `json:"verified"`
	Source   string   `json:"source"` // "airgap" | "imported"
	ParamsB  float64  `json:"params_b"`
	ActiveB  float64  `json:"active_b"`
	MoE      bool     `json:"moe"`
	Arch     string   `json:"arch"`
	TokS     float64  `json:"tok_s"`
	RAMNeed  int64    `json:"ram_needed"`
	Fit      string   `json:"fit"`
	GPUFit   string   `json:"gpu_fit"`
	GPUPct   int      `json:"gpu_pct"`
	GPUTokS  float64  `json:"gpu_tok_s"`
	files    []string // absolute paths of every part
	mainFile string
}

// modelID names a model file by its place on the drive: "data/<path under the data folder>" or
// "root/<file>" for GGUFs copied next to the program. It never depends on both folders being on
// the same volume (with -data on another drive, a path relative to the program folder cannot exist).
func (a *App) modelID(abs string) string {
	if rel, err := filepath.Rel(a.Data, abs); err == nil && !strings.HasPrefix(rel, "..") {
		return "data/" + filepath.ToSlash(rel)
	}
	if rel, err := filepath.Rel(a.Root, abs); err == nil && !strings.HasPrefix(rel, "..") {
		return "root/" + filepath.ToSlash(rel)
	}
	return "abs/" + filepath.ToSlash(abs)
}

// relOrAbs gives a launcher-friendly path: relative to the program folder when possible.
func relOrAbs(base, target string) string {
	if rel, err := filepath.Rel(base, target); err == nil && !strings.HasPrefix(rel, "..") {
		return rel
	}
	return target
}

var firstPartRe = regexp.MustCompile(`(?i)-00001-of-\d{5}\.gguf$`)

func (a *App) scanModels() []InstalledModel {
	var out []InstalledModel
	ram := int64(a.systemInfo().RAMTotal)
	cfg := a.Config()
	ctx := cfg.CtxSize
	gpu := detectGPU().Best
	if cfg.GPUMode == "cpu" {
		gpu = nil
	}
	add := func(abs, repo, source string) {
		base := filepath.Base(abs)
		lb := strings.ToLower(base)
		if strings.Contains(lb, "mmproj") || strings.Contains(lb, "imatrix") {
			return
		}
		files := []string{abs}
		if m := splitRe.FindStringSubmatch(base); m != nil {
			if !firstPartRe.MatchString(base) {
				return // only list part 1; it pulls in the rest
			}
			pattern := splitRe.ReplaceAllString(base, "") + "-*-of-" + m[2] + ".gguf"
			files, _ = filepath.Glob(filepath.Join(filepath.Dir(abs), pattern))
			sort.Strings(files)
		}
		var size int64
		for _, f := range files {
			if st, err := os.Stat(f); err == nil {
				size += st.Size()
			}
		}
		name := strings.TrimSuffix(splitRe.ReplaceAllString(base, ".gguf"), ".gguf")
		im := InstalledModel{ID: a.modelID(abs), Name: name, Repo: repo, Size: size, Parts: len(files),
			Source: source, files: files, mainFile: abs}
		if q := quantRe.FindAllString(name, -1); len(q) > 0 {
			im.Quant = strings.ToUpper(q[len(q)-1])
		}
		im.ParamsB, im.ActiveB, im.MoE = guessParams(name)
		if repo != "" {
			if vm, ok := a.readMeta(repo).Variants[name]; ok {
				im.Verified = vm.Verified
				if vm.ParamsB > 0 {
					im.ParamsB = vm.ParamsB
				}
				if vm.ActiveB > 0 {
					im.ActiveB = vm.ActiveB
				}
				im.MoE = im.MoE || vm.MoE
				im.Arch = vm.Arch
			}
		}
		ratio := 1.0
		if im.MoE {
			ratio = 0.15
			if im.ActiveB > 0 && im.ParamsB > 0 {
				ratio = im.ActiveB / im.ParamsB
			}
		}
		e := estimateRun(size, ratio, ctx, ram, gpu)
		im.RAMNeed, im.Fit, im.TokS, im.GPUFit, im.GPUPct, im.GPUTokS = e.RAMNeeded, e.Fit, e.CPUTokS, e.GPUFit, e.GPUPct, e.GPUTokS
		out = append(out, im)
	}

	modelsRoot := filepath.Join(a.Data, "models")
	_ = filepath.WalkDir(modelsRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(strings.ToLower(p), ".gguf") {
			return nil
		}
		rel, _ := filepath.Rel(modelsRoot, filepath.Dir(p))
		repo := ""
		if top := strings.Split(filepath.ToSlash(rel), "/")[0]; strings.Contains(top, "__") {
			repo = strings.Replace(top, "__", "/", 1)
		}
		src := "airgap"
		if repo == "" {
			src = "imported"
		}
		add(p, repo, src)
		return nil
	})
	// GGUFs copied to the stick root by hand (the "video method") are picked up too.
	if entries, err := os.ReadDir(a.Root); err == nil {
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".gguf") {
				add(filepath.Join(a.Root, e.Name()), "", "imported")
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

func (a *App) findModel(id string) (InstalledModel, error) {
	for _, m := range a.scanModels() {
		if m.ID == id {
			return m, nil
		}
	}
	return InstalledModel{}, errors.New("model not found on the drive")
}

func (a *App) hModels(w http.ResponseWriter, r *http.Request) {
	ms := a.scanModels()
	if ms == nil {
		ms = []InstalledModel{}
	}
	writeJSON(w, ms)
}

func (a *App) hDeleteModel(w http.ResponseWriter, r *http.Request) {
	m, err := a.findModel(r.URL.Query().Get("id"))
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	if a.run.IsModelRunning(m.ID) {
		writeErr(w, 409, errors.New("stop this model before deleting it"))
		return
	}
	for _, f := range m.files {
		if err := os.Remove(f); err != nil && !os.IsNotExist(err) {
			writeErr(w, 500, err)
			return
		}
	}
	if m.Repo != "" {
		_ = a.updateMeta(m.Repo, func(rm *repoMeta) { delete(rm.Variants, m.Name) })
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// hMakeLauncher writes a double-click launcher for one model to the stick root, so it can
// be started even without the AirGap-LLM UI (same idea as the original .bat method).
func (a *App) hMakeLauncher(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, 400, err)
		return
	}
	m, err := a.findModel(req.ID)
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	eng, err := a.engines.Pick(a.Config())
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	relBin := relOrAbs(a.Root, eng.Path)
	relModel := relOrAbs(a.Root, m.mainFile)
	ctx := a.Config().CtxSize
	safe := regexp.MustCompile(`[^A-Za-z0-9._-]+`).ReplaceAllString(m.Name, "_")
	var name, body string
	if runtime.GOOS == "windows" {
		name = "run-" + safe + ".bat"
		extra := ""
		if eng.Kind == "llamafile" {
			extra = " --server"
		}
		body = fmt.Sprintf("@echo off\r\nREM Generated by AirGap-LLM. Starts %s, then open http://127.0.0.1:8080\r\ncd /d \"%%~dp0\"\r\n\"%s\"%s -m \"%s\" --host 127.0.0.1 --port 8080 -c %d\r\npause\r\n",
			m.Name, relBin, extra, relModel, ctx)
	} else {
		name = "run-" + safe + ".sh"
		launcher := fmt.Sprintf("\"./%s\"", filepath.ToSlash(relBin))
		if filepath.IsAbs(relBin) {
			launcher = fmt.Sprintf("\"%s\"", relBin)
		}
		extra := ""
		if eng.Kind == "llamafile" {
			launcher = "sh " + launcher
			extra = " --server"
		}
		body = fmt.Sprintf("#!/bin/sh\n# Generated by AirGap-LLM. Starts %s, then open http://127.0.0.1:8080\ncd \"$(dirname \"$0\")\"\n%s%s -m \"%s\" --host 127.0.0.1 --port 8080 -c %d\n",
			m.Name, launcher, extra, filepath.ToSlash(relModel), ctx)
	}
	if err := os.WriteFile(filepath.Join(a.Root, name), []byte(body), 0o755); err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, map[string]string{"file": name})
}
