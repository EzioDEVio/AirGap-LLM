package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const hfBase = "https://huggingface.co"

var repoRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,95}/[A-Za-z0-9][A-Za-z0-9_.-]{0,95}$`)

type HFClient struct {
	http  *http.Client
	mu    sync.Mutex
	cache map[string]cached
}

type cached struct {
	at  time.Time
	val any
}

func NewHFClient() *HFClient {
	return &HFClient{http: &http.Client{Timeout: 30 * time.Second}, cache: map[string]cached{}}
}

func (h *HFClient) getJSON(ctx context.Context, u string, v any) error {
	h.mu.Lock()
	if c, ok := h.cache[u]; ok && time.Since(c.at) < 10*time.Minute {
		h.mu.Unlock()
		raw, _ := json.Marshal(c.val)
		return json.Unmarshal(raw, v)
	}
	h.mu.Unlock()

	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	req.Header.Set("User-Agent", "AirGap-LLM/"+version)
	resp, err := h.http.Do(req)
	if err != nil {
		return fmt.Errorf("cannot reach Hugging Face (offline?): %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("hugging face returned %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(v); err != nil {
		return err
	}
	h.mu.Lock()
	h.cache[u] = cached{time.Now(), v}
	h.mu.Unlock()
	return nil
}

// ------------------------------------------------------------------ search

type HFModel struct {
	ID           string   `json:"id"`
	Downloads    int64    `json:"downloads"`
	Likes        int64    `json:"likes"`
	Tags         []string `json:"tags"`
	PipelineTag  string   `json:"pipeline_tag"`
	LastModified string   `json:"lastModified"`
	// Derived from the name, so the list can show something before details load.
	ParamsGuess float64  `json:"params_b_guess"`
	ActiveGuess float64  `json:"active_b_guess"`
	MoE         bool     `json:"moe"`
	Uses        []string `json:"uses"`
}

var (
	moeNameRe    = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)B[-_]A(\d+(?:\.\d+)?)B`)
	moeAltRe     = regexp.MustCompile(`(?i)(\d+)x(\d+(?:\.\d+)?)B`)
	paramsNameRe = regexp.MustCompile(`(?i)(?:^|[-_/.])(\d+(?:\.\d+)?)([BM])(?:$|[-_.])`)
)

func guessParams(name string) (total, active float64, moe bool) {
	if m := moeNameRe.FindStringSubmatch(name); m != nil {
		total, _ = strconv.ParseFloat(m[1], 64)
		active, _ = strconv.ParseFloat(m[2], 64)
		return total, active, true
	}
	if m := moeAltRe.FindStringSubmatch(name); m != nil { // e.g. 8x7B
		n, _ := strconv.ParseFloat(m[1], 64)
		e, _ := strconv.ParseFloat(m[2], 64)
		return n * e * 0.8, e * 2, true
	}
	for _, m := range paramsNameRe.FindAllStringSubmatch(name, -1) {
		v, _ := strconv.ParseFloat(m[1], 64)
		if strings.EqualFold(m[2], "M") {
			v /= 1000
		}
		if v > total {
			total = v
		}
	}
	return total, 0, false
}

func hasTag(tags []string, t string) bool {
	for _, x := range tags {
		if strings.EqualFold(x, t) {
			return true
		}
	}
	return false
}

func usesFor(id string, tags []string, pipeline string) []string {
	l := strings.ToLower(id)
	var u []string
	if strings.Contains(l, "embed") || pipeline == "feature-extraction" || pipeline == "sentence-similarity" {
		return []string{"Embeddings"}
	}
	if strings.Contains(l, "asr") || strings.Contains(l, "whisper") || strings.Contains(l, "tts") || strings.Contains(l, "speech") {
		return []string{"Speech"}
	}
	if strings.Contains(l, "coder") || strings.Contains(l, "code") || strings.Contains(l, "devstral") {
		u = append(u, "Coding")
	}
	if pipeline == "image-text-to-text" || hasTag(tags, "vision") || strings.Contains(l, "-vl") || strings.Contains(l, "vision") {
		u = append(u, "Vision")
	}
	if strings.Contains(l, "r1") || strings.Contains(l, "reason") || strings.Contains(l, "think") || strings.Contains(l, "qwq") || strings.Contains(l, "qwen3") {
		u = append(u, "Reasoning")
	}
	if strings.Contains(l, "base") && !strings.Contains(l, "instruct") {
		u = append(u, "Base model")
	} else {
		u = append(u, "Chat")
	}
	return u
}

func (h *HFClient) Search(ctx context.Context, q, sortBy string, limit int) ([]HFModel, error) {
	switch sortBy {
	case "downloads", "likes", "trendingScore", "lastModified":
	default:
		sortBy = "downloads"
	}
	if limit <= 0 || limit > 100 {
		limit = 40
	}
	v := url.Values{}
	v.Set("filter", "gguf")
	if q = strings.TrimSpace(q); q != "" {
		v.Set("search", q)
	}
	v.Set("sort", sortBy)
	v.Set("direction", "-1")
	v.Set("limit", strconv.Itoa(limit))
	for _, e := range []string{"downloads", "likes", "tags", "pipeline_tag", "lastModified"} {
		v.Add("expand[]", e)
	}
	var out []HFModel
	if err := h.getJSON(ctx, hfBase+"/api/models?"+v.Encode(), &out); err != nil {
		return nil, err
	}
	for i := range out {
		m := &out[i]
		m.ParamsGuess, m.ActiveGuess, m.MoE = guessParams(path.Base(m.ID))
		if hasTag(m.Tags, "moe") {
			m.MoE = true
		}
		m.Uses = usesFor(m.ID, m.Tags, m.PipelineTag)
	}
	return out, nil
}

func (a *App) hHFSearch(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	res, err := a.hf.Search(r.Context(), r.URL.Query().Get("q"), r.URL.Query().Get("sort"), limit)
	if err != nil {
		writeErr(w, 502, err)
		return
	}
	writeJSON(w, res)
}

// ------------------------------------------------------------------ detail

type hfInfo struct {
	ID           string   `json:"id"`
	Tags         []string `json:"tags"`
	PipelineTag  string   `json:"pipeline_tag"`
	Downloads    int64    `json:"downloads"`
	Likes        int64    `json:"likes"`
	LastModified string   `json:"lastModified"`
	Gated        any      `json:"gated"`
	GGUF         *struct {
		Total         int64  `json:"total"`
		Architecture  string `json:"architecture"`
		ContextLength int64  `json:"context_length"`
	} `json:"gguf"`
}

type hfTreeEntry struct {
	Type string `json:"type"`
	Path string `json:"path"`
	Size int64  `json:"size"`
	LFS  *struct {
		Oid  string `json:"oid"`
		Size int64  `json:"size"`
	} `json:"lfs"`
}

type VFile struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type Variant struct {
	Name  string  `json:"name"`
	Quant string  `json:"quant"`
	Size  int64   `json:"size"`
	Files []VFile `json:"files"`
	// advice
	RAMNeeded int64   `json:"ram_needed"`
	Fit       string  `json:"fit"` // good | tight | no
	FitWhy    string  `json:"fit_why"`
	TokS      float64 `json:"tok_s"`
	DiskOK    bool    `json:"disk_ok"`
	FATBlock  bool    `json:"fat_block"`
	QuantNote string  `json:"quant_note"`
	GPUFit    string  `json:"gpu_fit"` // full | partial | ""
	GPUPct    int     `json:"gpu_pct"`
	GPUTokS   float64 `json:"gpu_tok_s"`
	Installed bool    `json:"installed"`
}

type ModelDetail struct {
	ID           string    `json:"id"`
	Arch         string    `json:"arch"`
	Params       float64   `json:"params_b"`
	Active       float64   `json:"active_b"`
	MoE          bool      `json:"moe"`
	Context      int64     `json:"context"`
	Downloads    int64     `json:"downloads"`
	Likes        int64     `json:"likes"`
	License      string    `json:"license"`
	Gated        bool      `json:"gated"`
	LastModified string    `json:"lastModified"`
	Uses         []string  `json:"uses"`
	Variants     []Variant `json:"variants"`
	Recommended  string    `json:"recommended"`
	Summary      string    `json:"summary"`
	Notes        []string  `json:"notes"`
	Vision       bool      `json:"vision"`
}

var (
	splitRe = regexp.MustCompile(`(?i)-(\d{5})-of-(\d{5})\.gguf$`)
	quantRe = regexp.MustCompile(`(?i)(UD-)?(IQ\d(?:_[A-Z0-9]+)*|Q\d(?:_[A-Z0-9]+)*|BF16|F16|F32|MXFP4(?:_MOE)?|TQ\d_\d)`)
)

func (h *HFClient) Detail(ctx context.Context, id string) (*hfInfo, []hfTreeEntry, error) {
	if !repoRe.MatchString(id) {
		return nil, nil, errors.New("invalid model id")
	}
	var info hfInfo
	v := url.Values{}
	for _, e := range []string{"gguf", "tags", "pipeline_tag", "downloads", "likes", "lastModified", "gated"} {
		v.Add("expand[]", e)
	}
	if err := h.getJSON(ctx, hfBase+"/api/models/"+id+"?"+v.Encode(), &info); err != nil {
		return nil, nil, err
	}
	var tree []hfTreeEntry
	if err := h.getJSON(ctx, hfBase+"/api/models/"+id+"/tree/main?recursive=true", &tree); err != nil {
		return nil, nil, err
	}
	return &info, tree, nil
}

// buildVariants groups GGUF files (including multi-part splits) into downloadable variants.
func buildVariants(tree []hfTreeEntry) (variants []Variant, hasMMProj bool) {
	groups := map[string]*Variant{}
	for _, e := range tree {
		if e.Type != "file" || !strings.HasSuffix(strings.ToLower(e.Path), ".gguf") {
			continue
		}
		base := strings.ToLower(path.Base(e.Path))
		if strings.Contains(base, "mmproj") {
			hasMMProj = true
			continue
		}
		if strings.Contains(base, "imatrix") {
			continue
		}
		key := splitRe.ReplaceAllString(e.Path, ".gguf")
		g := groups[key]
		if g == nil {
			name := strings.TrimSuffix(path.Base(key), ".gguf")
			name = strings.TrimSuffix(name, ".GGUF")
			g = &Variant{Name: name}
			if m := quantRe.FindAllString(name, -1); len(m) > 0 {
				g.Quant = strings.ToUpper(m[len(m)-1])
			}
			groups[key] = g
		}
		f := VFile{Path: e.Path, Size: e.Size}
		if e.LFS != nil {
			f.SHA256 = e.LFS.Oid
			if e.LFS.Size > 0 {
				f.Size = e.LFS.Size
			}
		}
		g.Files = append(g.Files, f)
		g.Size += f.Size
	}
	for _, g := range groups {
		sort.Slice(g.Files, func(i, j int) bool { return g.Files[i].Path < g.Files[j].Path })
		variants = append(variants, *g)
	}
	sort.Slice(variants, func(i, j int) bool { return variants[i].Size < variants[j].Size })
	return
}

func (a *App) hHFModel(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	info, tree, err := a.hf.Detail(r.Context(), id)
	if err != nil {
		writeErr(w, 502, err)
		return
	}
	writeJSON(w, a.advise(info, tree))
}
