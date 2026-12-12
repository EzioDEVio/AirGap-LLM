package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// An engine is the program that actually runs a GGUF model:
//   - llamacpp: official llama.cpp "llama-server" builds (newest model support, per-OS)
//   - llamafile: Mozilla's single-file portable build (one file runs on every OS)
type EngineInfo struct {
	Kind     string `json:"kind"`
	Variant  string `json:"variant"` // cpu | vulkan | cuda | metal | portable
	Version  string `json:"version"`
	Platform string `json:"platform"` // e.g. windows-amd64, or "any" for llamafile
	Rel      string `json:"rel"`      // binary path relative to the data folder
	Path     string `json:"-"`
	Imported bool   `json:"imported,omitempty"`
}

type Engines struct {
	app *App
	mu  sync.Mutex
}

func NewEngines(a *App) *Engines { return &Engines{app: a} }

func (e *Engines) registryPath() string { return filepath.Join(e.app.Data, "engines", "engines.json") }

func (e *Engines) load() []EngineInfo {
	var list []EngineInfo
	if raw, err := os.ReadFile(e.registryPath()); err == nil {
		_ = json.Unmarshal(raw, &list)
	}
	return list
}

func (e *Engines) register(info EngineInfo) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	list := e.load()
	out := list[:0]
	for _, x := range list {
		if !(x.Kind == info.Kind && x.Variant == info.Variant && x.Platform == info.Platform) {
			out = append(out, x)
		}
	}
	out = append(out, info)
	raw, _ := json.MarshalIndent(out, "", "  ")
	return os.WriteFile(e.registryPath(), raw, 0o644)
}

// Installed lists engines usable on this computer.
func (e *Engines) Installed() []EngineInfo {
	var out []EngineInfo
	for _, x := range e.load() {
		if x.Platform != platformKey() && x.Platform != "any" {
			continue
		}
		x.Path = filepath.Join(e.app.Data, filepath.FromSlash(x.Rel))
		if _, err := os.Stat(x.Path); err == nil {
			out = append(out, x)
		}
	}
	// A llamafile.exe copied to the stick root by hand is picked up automatically.
	hasLF := false
	for _, x := range out {
		hasLF = hasLF || x.Kind == "llamafile"
	}
	if !hasLF {
		if entries, err := os.ReadDir(e.app.Root); err == nil {
			for _, en := range entries {
				n := strings.ToLower(en.Name())
				if !en.IsDir() && strings.HasPrefix(n, "llamafile") && (strings.HasSuffix(n, ".exe") || !strings.Contains(n, ".")) {
					out = append(out, EngineInfo{Kind: "llamafile", Variant: "portable", Platform: "any",
						Path: filepath.Join(e.app.Root, en.Name()), Rel: "../" + en.Name(), Version: "found on drive", Imported: true})
					break
				}
			}
		}
	}
	return out
}

func (e *Engines) Pick(cfg Config) (EngineInfo, error) {
	inst := e.Installed()
	if len(inst) == 0 {
		return EngineInfo{}, errors.New("no engine installed yet — open the Engines tab and install llama.cpp (recommended) or llamafile")
	}
	score := func(x EngineInfo) int {
		s := 0
		if x.Kind == cfg.Engine {
			s += 10
		}
		if x.Variant == cfg.EngineVariant || x.Variant == "metal" || x.Variant == "portable" {
			s += 3
		}
		if x.Kind == "llamacpp" {
			s++
		}
		return s
	}
	best := inst[0]
	for _, x := range inst[1:] {
		if score(x) > score(best) {
			best = x
		}
	}
	return best, nil
}

// ------------------------------------------------------------------ GitHub releases

type ghRelease struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		Name   string `json:"name"`
		Size   int64  `json:"size"`
		URL    string `json:"browser_download_url"`
		Digest string `json:"digest"`
	} `json:"assets"`
}

func latestRelease(ctx context.Context, repo string) (*ghRelease, error) {
	var rel ghRelease
	return &rel, githubGet(ctx, "https://api.github.com/repos/"+repo+"/releases/latest", &rel)
}

// recentReleases lists the newest releases, including pre-releases. llama.cpp marks its
// versioned releases (e.g. v1.1.1) as "latest" but publishes the prebuilt binaries in
// build releases (e.g. b12400) flagged as pre-release, so "latest" alone is not enough.
func recentReleases(ctx context.Context, repo string) ([]ghRelease, error) {
	var rels []ghRelease
	return rels, githubGet(ctx, "https://api.github.com/repos/"+repo+"/releases?per_page=20", &rels)
}

func githubGet(ctx context.Context, url string, v any) error {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "AirGap-LLM/"+version)
	if tok := os.Getenv("GITHUB_TOKEN"); tok != "" { // optional: raises the 60 requests/hour limit (used by CI)
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return fmt.Errorf("cannot reach GitHub: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("GitHub returned %s (rate limit is 60 requests/hour without login)", resp.Status)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(v)
}

type ghAsset struct {
	name, url, digest string
	size              int64
}

type ghAssetPick struct {
	tag   string
	files []ghAsset // first is the engine archive; CUDA adds the cudart runtime archive
}

// pickFromReleases returns the newest release (in API order) that has a matching build.
func pickFromReleases(rels []ghRelease, variant, goos, goarch string, maxCUDA float64) (ghAssetPick, error) {
	var firstErr error
	for i := range rels {
		var files []ghAsset
		var err error
		if variant == "cuda" {
			files, err = pickCudaAssets(&rels[i], goos, goarch, maxCUDA)
		} else {
			var a ghAsset
			a.name, a.url, a.digest, a.size, err = pickLlamaCppAsset(&rels[i], variant, goos, goarch)
			files = []ghAsset{a}
		}
		if err == nil {
			return ghAssetPick{rels[i].TagName, files}, nil
		}
		if firstErr == nil || errors.Is(err, errDriverTooOld) {
			firstErr = err
		}
	}
	if firstErr == nil {
		return ghAssetPick{}, errors.New("no llama.cpp releases found")
	}
	if errors.Is(firstErr, errDriverTooOld) {
		return ghAssetPick{}, firstErr
	}
	hint := ""
	if goos == "darwin" && goarch == "amd64" {
		hint = " llama.cpp no longer ships Intel-Mac builds: use the llamafile engine."
	}
	return ghAssetPick{}, fmt.Errorf("no llama.cpp %s build for %s-%s in the %d most recent releases.%s", variant, goos, goarch, len(rels), hint)
}

var (
	cudaAssetRe     = regexp.MustCompile(`cuda-(\d+)\.(\d+)`)
	errDriverTooOld = errors.New("your NVIDIA driver is too old for the CUDA builds llama.cpp ships — update the driver (nvidia.com/drivers) or use the Vulkan build")
)

// pickCudaAssets chooses the newest CUDA build the installed NVIDIA driver supports,
// plus the matching CUDA runtime archive (cudart) that must be extracted next to it.
func pickCudaAssets(rel *ghRelease, goos, goarch string, maxCUDA float64) ([]ghAsset, error) {
	osTok := map[string]string{"windows": "-win-", "linux": "-ubuntu-"}[goos]
	archTok := map[string]string{"amd64": "x64", "arm64": "arm64"}[goarch]
	if osTok == "" || archTok == "" {
		return nil, fmt.Errorf("no CUDA builds for %s-%s", goos, goarch)
	}
	type cand struct {
		a   ghAsset
		ver float64
		tag string
	}
	var engines, runtimes []cand
	for _, x := range rel.Assets {
		n := strings.ToLower(x.Name)
		m := cudaAssetRe.FindStringSubmatch(n)
		if m == nil || !strings.Contains(n, osTok) || !strings.HasSuffix(n, archTok+".zip") && !strings.HasSuffix(n, archTok+".tar.gz") {
			continue
		}
		major, _ := strconv.Atoi(m[1])
		minor, _ := strconv.Atoi(m[2])
		c := cand{ghAsset{x.Name, x.URL, strings.TrimPrefix(x.Digest, "sha256:"), x.Size}, float64(major) + float64(minor)/100, m[1] + "." + m[2]}
		if strings.HasPrefix(n, "cudart") {
			runtimes = append(runtimes, c)
		} else if strings.Contains(n, "-bin-") {
			engines = append(engines, c)
		}
	}
	if len(engines) == 0 {
		return nil, fmt.Errorf("no CUDA build for %s-%s in release %s", goos, goarch, rel.TagName)
	}
	// CUDA versions compare as major + minor/100 (12.4 -> 12.04, 13.5 -> 13.05). Thanks to CUDA's
	// minor-version compatibility a driver for 13.0 also runs 13.x builds, so only the major must fit.
	limit := 0.0
	if maxCUDA > 0 {
		limit = float64(int(maxCUDA)) + 0.99
	}
	var best *cand
	for i := range engines {
		c := &engines[i]
		if maxCUDA > 0 && c.ver > limit {
			continue
		}
		// Known driver: newest it supports. Unknown driver: oldest (most compatible).
		if best == nil || (maxCUDA > 0 && c.ver > best.ver) || (maxCUDA == 0 && c.ver < best.ver) {
			best = c
		}
	}
	if best == nil {
		return nil, errDriverTooOld
	}
	files := []ghAsset{best.a}
	for _, r := range runtimes {
		if r.tag == best.tag {
			files = append(files, r.a)
			break
		}
	}
	if len(files) == 1 {
		return nil, fmt.Errorf("CUDA %s runtime archive missing in release %s", best.tag, rel.TagName)
	}
	return files, nil
}

var gpuWords = []string{"cuda", "cudart", "hip", "rocm", "sycl", "opencl", "adreno", "kompute", "musa", "openvino", "vulkan",
	"xcframework", "radeon", "kleidiai", "snapdragon", "zdnn", "s390x", "android", "openeuler"}

// pickLlamaCppAsset chooses the prebuilt llama.cpp archive for this OS/CPU and variant.
func pickLlamaCppAsset(rel *ghRelease, variant, goos, goarch string) (name, dl, digest string, size int64, err error) {
	osTok := map[string][]string{"windows": {"win"}, "linux": {"ubuntu", "linux"}, "darwin": {"macos"}}[goos]
	archTok := map[string]string{"amd64": "x64", "arm64": "arm64"}[goarch]
	if osTok == nil || archTok == "" {
		return "", "", "", 0, fmt.Errorf("no llama.cpp builds for %s-%s", goos, goarch)
	}
	bestScore := -1
	for _, a := range rel.Assets {
		n := strings.ToLower(a.Name)
		if !strings.Contains(n, "-bin-") || !(strings.HasSuffix(n, ".zip") || strings.HasSuffix(n, ".tar.gz")) {
			continue
		}
		okOS := false
		for _, t := range osTok {
			okOS = okOS || strings.Contains(n, "-"+t+"-")
		}
		if !okOS || !strings.Contains(n, archTok) {
			continue
		}
		gpu := ""
		for _, w := range gpuWords {
			if strings.Contains(n, w) {
				gpu = w
				break
			}
		}
		s := 0
		switch {
		case variant == "vulkan" && gpu == "vulkan":
			s = 10
		case gpu == "":
			s = 5
			if strings.Contains(n, "-cpu-") {
				s = 6
			}
		default:
			continue
		}
		if s > bestScore {
			bestScore = s
			name, dl, size = a.Name, a.URL, a.Size
			digest = strings.TrimPrefix(a.Digest, "sha256:")
		}
	}
	if bestScore < 0 {
		hint := ""
		if goos == "darwin" && goarch == "amd64" {
			hint = " (llama.cpp no longer ships Intel-Mac builds: use the llamafile engine)"
		}
		return "", "", "", 0, fmt.Errorf("no llama.cpp %s build found for %s-%s in release %s%s", variant, goos, goarch, rel.TagName, hint)
	}
	return
}

var llamafileAssetRe = regexp.MustCompile(`^llamafile-(\d+\.\d+(?:\.\d+)?)$`)

const llamafileFallbackVersion = "0.9.3"

func (e *Engines) Install(ctx context.Context, kind, variant string) (*Job, error) {
	switch kind {
	case "llamacpp":
		if runtime.GOOS == "darwin" {
			variant = "metal" // macOS builds include Metal GPU support
		}
		switch variant {
		case "vulkan", "metal", "cuda":
		default:
			variant = "cpu"
		}
		rels, err := recentReleases(ctx, "ggml-org/llama.cpp")
		if err != nil {
			return nil, err
		}
		pick := variant
		if pick == "metal" {
			pick = "cpu"
		}
		maxCUDA := 0.0
		if variant == "cuda" {
			g := detectGPU()
			if g.Best == nil || g.Best.Vendor != "nvidia" {
				return nil, errors.New("no NVIDIA GPU detected on this computer — use the CPU or Vulkan build")
			}
			maxCUDA = g.Best.MaxCUDA
		}
		found, err := pickFromReleases(rels, pick, runtime.GOOS, runtime.GOARCH, maxCUDA)
		if err != nil {
			return nil, err
		}
		dest := filepath.Join(e.app.Data, "engines", "llama.cpp", platformKey()+"-"+variant)
		job := &Job{Kind: "engine", Title: fmt.Sprintf("llama.cpp %s (%s, %s)", found.tag, variant, platformKey())}
		var tmps []string
		for _, f := range found.files {
			tmp := filepath.Join(e.app.Data, "engines", "_download", f.name)
			tmps = append(tmps, tmp)
			job.Files = append(job.Files, DLFile{URL: f.url, Dest: tmp, Name: f.name, Size: f.size, SHA256: f.digest})
		}
		tag := found.tag
		job.after = func(j *Job) error {
			defer func() {
				for _, t := range tmps {
					os.Remove(t)
				}
			}()
			_ = os.RemoveAll(dest)
			for _, t := range tmps { // CUDA: engine + runtime DLLs go in the same folder
				if err := extractArchive(t, dest); err != nil {
					return fmt.Errorf("extract failed: %w", err)
				}
			}
			bin := findFile(dest, map[bool]string{true: "llama-server.exe", false: "llama-server"}[runtime.GOOS == "windows"])
			if bin == "" {
				return errors.New("llama-server was not found in the downloaded archive")
			}
			if len(tmps) > 1 { // runtime libraries must sit next to llama-server
				flattenInto(dest, filepath.Dir(bin))
			}
			if runtime.GOOS != "windows" {
				_ = filepath.WalkDir(dest, func(p string, d fs.DirEntry, err error) error {
					if err == nil && !d.IsDir() {
						_ = os.Chmod(p, 0o755)
					}
					return nil
				})
			}
			rel, _ := filepath.Rel(e.app.Data, bin)
			if err := e.register(EngineInfo{Kind: "llamacpp", Variant: variant, Version: tag, Platform: platformKey(), Rel: filepath.ToSlash(rel)}); err != nil {
				return err
			}
			if variant == "cuda" || variant == "vulkan" { // a GPU build you just installed is the one you want to use
				c := e.app.Config()
				c.Engine, c.EngineVariant = "llamacpp", variant
				_ = e.app.SaveConfig(c)
			}
			return nil
		}
		return e.app.dl.Enqueue(job), nil

	case "llamafile":
		ver, dl, digest, size := llamafileFallbackVersion,
			"https://github.com/Mozilla-Ocho/llamafile/releases/download/"+llamafileFallbackVersion+"/llamafile-"+llamafileFallbackVersion, "", int64(0)
		if rel, err := latestRelease(ctx, "Mozilla-Ocho/llamafile"); err == nil {
			for _, a := range rel.Assets {
				if m := llamafileAssetRe.FindStringSubmatch(a.Name); m != nil {
					ver, dl, size, digest = m[1], a.URL, a.Size, strings.TrimPrefix(a.Digest, "sha256:")
					break
				}
			}
		}
		dest := filepath.Join(e.app.Data, "engines", "llamafile", "llamafile.exe")
		job := &Job{Kind: "engine", Title: "llamafile " + ver + " (portable, all OSes)",
			Files: []DLFile{{URL: dl, Dest: dest, Name: "llamafile-" + ver, Size: size, SHA256: digest}}}
		job.after = func(j *Job) error {
			_ = os.Chmod(dest, 0o755)
			rel, _ := filepath.Rel(e.app.Data, dest)
			return e.register(EngineInfo{Kind: "llamafile", Variant: "portable", Version: ver, Platform: "any", Rel: filepath.ToSlash(rel)})
		}
		return e.app.dl.Enqueue(job), nil
	}
	return nil, errors.New("unknown engine kind")
}

// flattenInto moves shared libraries (.dll/.so*/.dylib) found anywhere under root into dir.
func flattenInto(root, dir string) {
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Dir(p) == dir {
			return nil
		}
		n := strings.ToLower(d.Name())
		if strings.HasSuffix(n, ".dll") || strings.Contains(n, ".so") || strings.HasSuffix(n, ".dylib") {
			_ = os.Rename(p, filepath.Join(dir, d.Name()))
		}
		return nil
	})
}

func findFile(root, name string) string {
	found := ""
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.EqualFold(d.Name(), name) && found == "" {
			found = p
		}
		return nil
	})
	return found
}

func safeJoin(root, name string) (string, error) {
	p := filepath.Join(root, filepath.FromSlash(name))
	if p != root && !strings.HasPrefix(p, root+string(os.PathSeparator)) {
		return "", fmt.Errorf("unsafe path in archive: %s", name)
	}
	return p, nil
}

func extractArchive(src, dest string) error {
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	if strings.HasSuffix(strings.ToLower(src), ".zip") {
		zr, err := zip.OpenReader(src)
		if err != nil {
			return err
		}
		defer zr.Close()
		for _, f := range zr.File {
			p, err := safeJoin(dest, f.Name)
			if err != nil {
				return err
			}
			if f.FileInfo().IsDir() {
				_ = os.MkdirAll(p, 0o755)
				continue
			}
			if f.Mode()&os.ModeSymlink != 0 {
				continue
			}
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return err
			}
			rc, err := f.Open()
			if err != nil {
				return err
			}
			out, err := os.OpenFile(p, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
			if err != nil {
				rc.Close()
				return err
			}
			_, err = io.Copy(out, rc)
			rc.Close()
			out.Close()
			if err != nil {
				return err
			}
		}
		return nil
	}
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	type link struct{ path, target string }
	var links []link
	for {
		h, err := tr.Next()
		if err == io.EOF {
			// exFAT/FAT cannot hold symlinks (macOS/Linux dylib aliases): fall back to copies.
			for _, l := range links {
				if _, err := os.Lstat(l.path); err == nil {
					continue
				}
				src := filepath.Join(filepath.Dir(l.path), l.target)
				if in, err := os.Open(src); err == nil {
					if out, err := os.OpenFile(l.path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755); err == nil {
						_, _ = io.Copy(out, in)
						out.Close()
					}
					in.Close()
				}
			}
			return nil
		}
		if err != nil {
			return err
		}
		p, err := safeJoin(dest, h.Name)
		if err != nil {
			return err
		}
		switch h.Typeflag {
		case tar.TypeDir:
			_ = os.MkdirAll(p, 0o755)
		case tar.TypeReg:
			_ = os.MkdirAll(filepath.Dir(p), 0o755)
			out, err := os.OpenFile(p, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
			if err != nil {
				return err
			}
			_, err = io.Copy(out, tr)
			out.Close()
			if err != nil {
				return err
			}
		case tar.TypeSymlink:
			// Shared-library symlinks (libfoo.dylib -> libfoo.1.dylib): copy target later if needed.
			if !strings.Contains(h.Linkname, "..") && !filepath.IsAbs(h.Linkname) {
				_ = os.MkdirAll(filepath.Dir(p), 0o755)
				if os.Symlink(h.Linkname, p) != nil {
					links = append(links, link{p, h.Linkname})
				}
			}
		}
	}
}

// ------------------------------------------------------------------ HTTP

func (a *App) hEngines(w http.ResponseWriter, r *http.Request) {
	inst := a.engines.Installed()
	if inst == nil {
		inst = []EngineInfo{}
	}
	active := ""
	if e, err := a.engines.Pick(a.Config()); err == nil {
		active = e.Kind + "/" + e.Variant
	}
	writeJSON(w, map[string]any{"platform": platformKey(), "installed": inst, "active": active, "os": runtime.GOOS, "gpu": detectGPU()})
}

func (a *App) hInstallEngine(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind    string `json:"kind"`
		Variant string `json:"variant"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, 400, err)
		return
	}
	j, err := a.engines.Install(r.Context(), req.Kind, req.Variant)
	if err != nil {
		writeErr(w, 502, err)
		return
	}
	writeJSON(w, map[string]string{"job": j.ID})
}
