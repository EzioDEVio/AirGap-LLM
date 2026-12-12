package main

import (
	"fmt"
	"math"
	"path"
	"strings"
	"time"
)

// Rough effective CPU memory bandwidth of a typical desktop (dual-channel DDR4/DDR5).
// Token generation on CPU is memory-bound: tok/s ≈ bandwidth / bytes read per token.
// Calibrated on the reference video: Qwen3-8B Q4 ≈ 7 tok/s, Qwen3-30B-A3B Q4 ≈ 16 tok/s.
const assumedBandwidth = 35e9

// maxTokS caps speed estimates; the UI shows it as "150+".
const maxTokS = 150.0

var quantNotes = map[string]string{
	"F32":       "Full 32-bit precision. Huge; only for conversion work.",
	"F16":       "Full 16-bit precision. Best quality, about 2 bytes per parameter. Rarely worth it on a stick.",
	"BF16":      "Full 16-bit precision. Best quality, about 2 bytes per parameter. Rarely worth it on a stick.",
	"Q8_0":      "8-bit. Practically lossless but twice the size of Q4.",
	"Q6_K":      "6-bit. Very close to full quality.",
	"Q5_K_M":    "5-bit. High quality; a good upgrade if you have spare RAM.",
	"Q5_K_S":    "5-bit (small). High quality, slightly smaller.",
	"Q5_0":      "5-bit (legacy format).",
	"Q4_K_M":    "4-bit. The usual sweet spot of size, speed and quality.",
	"Q4_K_S":    "4-bit (small). Slightly smaller and lower quality than Q4_K_M.",
	"Q4_0":      "4-bit (legacy). Fast on some CPUs/ARM; a bit lower quality.",
	"IQ4_XS":    "Compact 4-bit (importance-matrix). Close to Q4_K_M quality and smaller.",
	"IQ4_NL":    "4-bit non-linear. Good quality for its size.",
	"Q3_K_M":    "3-bit. Noticeably lower quality; use when RAM is tight.",
	"Q3_K_L":    "3-bit (large). Lower quality; for tight RAM.",
	"Q3_K_S":    "3-bit (small). Quality drops further.",
	"Q2_K":      "2-bit. Big quality loss; last resort for huge models.",
	"MXFP4":     "4-bit microscaling float, as used by OpenAI gpt-oss. Use this one for those models.",
	"MXFP4_MOE": "4-bit microscaling float for MoE models.",
}

func quantNote(q string) string {
	uq := strings.TrimPrefix(strings.ToUpper(q), "UD-")
	if n, ok := quantNotes[uq]; ok {
		if strings.HasPrefix(strings.ToUpper(q), "UD-") {
			return "Unsloth Dynamic: " + n
		}
		return n
	}
	switch {
	case strings.HasPrefix(uq, "IQ1"), strings.HasPrefix(uq, "IQ2"), strings.HasPrefix(uq, "Q1"):
		return "1–2 bit. Very lossy; only for running very large models on small machines."
	case strings.HasPrefix(uq, "IQ3"):
		return "Compact 3-bit (importance-matrix). Lower quality; for tight RAM."
	case strings.HasPrefix(uq, "Q4"):
		return "4-bit variant. Good balance."
	case strings.HasPrefix(uq, "Q5"), strings.HasPrefix(uq, "Q6"):
		return "5–6 bit. High quality."
	}
	return ""
}

// Preference order for the recommended quant on a stick (higher is better).
func quantScore(q string) int {
	uq := strings.ToUpper(q)
	scores := map[string]int{
		"Q4_K_M": 100, "UD-Q4_K_XL": 99, "Q4_K_XL": 98, "MXFP4": 97, "MXFP4_MOE": 97, "IQ4_XS": 95, "Q4_K_S": 94,
		"IQ4_NL": 93, "Q5_K_M": 90, "Q5_K_S": 88, "Q4_0": 86, "UD-Q5_K_XL": 89, "Q6_K": 80, "UD-Q3_K_XL": 72,
		"Q3_K_M": 70, "Q3_K_L": 71, "IQ3_M": 69, "IQ3_XXS": 66, "Q3_K_S": 65, "Q8_0": 60, "UD-Q2_K_XL": 45,
		"Q2_K": 40, "Q2_K_L": 41, "IQ2_M": 38, "BF16": 10, "F16": 10, "F32": 1,
	}
	if s, ok := scores[uq]; ok {
		return s
	}
	switch {
	case strings.Contains(uq, "Q4"):
		return 85
	case strings.Contains(uq, "Q5"):
		return 84
	case strings.Contains(uq, "Q3"):
		return 60
	case strings.Contains(uq, "Q6"):
		return 75
	}
	return 30
}

// Architectures known to load in llamafile 0.9.x. Anything else should use llama.cpp.
var llamafileArchs = map[string]bool{
	"llama": true, "qwen2": true, "qwen3": true, "qwen3moe": true, "qwen2moe": true, "gemma": true, "gemma2": true,
	"gemma3": true, "phi3": true, "phi2": true, "mistral": true, "deepseek2": true, "granite": true, "olmo2": true,
	"starcoder2": true, "command-r": true, "falcon": true, "mpt": true, "stablelm": true, "internlm2": true,
}

func ramNeeded(size int64, ctx int) int64 {
	// weights + compute buffers + a modest KV cache; KV grows with context.
	kv := int64(ctx) * 64 * 1024 // ~64 KB/token: conservative for 7–14B GQA models at f16
	if kv > 4*gib {
		kv = 4 * gib
	}
	return size + size/20 + 512<<20 + kv
}

func (a *App) advise(info *hfInfo, tree []hfTreeEntry) ModelDetail {
	sys := a.systemInfo()
	cfg := a.Config()
	variants, hasMMProj := buildVariants(tree)
	installed := a.installedVariantNames(info.ID)

	d := ModelDetail{
		ID: info.ID, Downloads: info.Downloads, Likes: info.Likes, LastModified: info.LastModified,
		Uses: usesFor(info.ID, info.Tags, info.PipelineTag), Notes: []string{},
	}
	switch g := info.Gated.(type) {
	case bool:
		d.Gated = g
	case string:
		d.Gated = g != "" && g != "false"
	}
	for _, t := range info.Tags {
		if strings.HasPrefix(t, "license:") {
			d.License = strings.TrimPrefix(t, "license:")
		}
	}
	gt, ga, moe := guessParams(path.Base(info.ID))
	d.Params, d.Active, d.MoE = gt, ga, moe || hasTag(info.Tags, "moe")
	if info.GGUF != nil {
		d.Arch = info.GGUF.Architecture
		d.Context = info.GGUF.ContextLength
		if info.GGUF.Total > 0 {
			d.Params = float64(info.GGUF.Total) / 1e9
		}
		if strings.Contains(d.Arch, "moe") {
			d.MoE = true
		}
	}
	d.Vision = hasMMProj || containsStr(d.Uses, "Vision")

	activeRatio := 1.0
	if d.MoE {
		if d.Active > 0 && d.Params > 0 {
			activeRatio = d.Active / d.Params
		} else {
			activeRatio = 0.15
		}
	}

	ram := int64(sys.RAMTotal)
	fat := strings.Contains(strings.ToUpper(sys.Drive.FS), "FAT32")
	gi := detectGPU()
	gpu := gi.Best
	if cfg.GPUMode == "cpu" {
		gpu = nil
	}
	for i := range variants {
		v := &variants[i]
		v.QuantNote = quantNote(v.Quant)
		e := estimateRun(v.Size, activeRatio, cfg.CtxSize, ram, gpu)
		v.RAMNeeded, v.Fit, v.FitWhy, v.TokS, v.GPUFit, v.GPUPct, v.GPUTokS = e.RAMNeeded, e.Fit, e.Why, e.CPUTokS, e.GPUFit, e.GPUPct, e.GPUTokS
		v.DiskOK = sys.Drive.Free == 0 || uint64(v.Size)+(256<<20) < sys.Drive.Free
		v.Installed = installed[v.Name]
		for _, f := range v.Files {
			if f.Size >= 4*gib {
				v.FATBlock = fat
			}
		}
	}
	d.Variants = variants

	// Recommendation: best-scoring quant that fits comfortably and can be stored.
	// Odd extra files (patches, drafts) never win over real quantizations.
	anyQuant := false
	for _, v := range variants {
		anyQuant = anyQuant || v.Quant != ""
	}
	pick := func(fit string) string {
		best, bestScore := "", -1
		for _, v := range variants {
			if anyQuant && v.Quant == "" {
				continue
			}
			if v.Fit == fit && v.DiskOK && !v.FATBlock && quantScore(v.Quant) > bestScore {
				best, bestScore = v.Name, quantScore(v.Quant)
			}
		}
		return best
	}
	// With a GPU, the best quant that fits entirely in VRAM wins: it is many times faster.
	if gpu != nil && !gpu.Unified {
		best, bestScore := "", -1
		for _, v := range variants {
			if (anyQuant && v.Quant == "") || v.GPUFit != "full" || !v.DiskOK || v.FATBlock || v.Fit == "no" {
				continue
			}
			if sc := quantScore(v.Quant); sc > bestScore && sc >= 60 {
				best, bestScore = v.Name, sc
			}
		}
		d.Recommended = best
	}
	if d.Recommended == "" {
		d.Recommended = pick("good")
	}
	if d.Recommended == "" {
		d.Recommended = pick("tight")
	}

	// Human summary for the hover card.
	kind := "Dense model"
	if d.MoE {
		kind = "Mixture-of-Experts"
		if d.Active > 0 {
			kind += fmt.Sprintf(" (~%gB active per token)", d.Active)
		}
	}
	switch {
	case len(variants) == 0:
		d.Summary = "No downloadable GGUF files found in this repository."
	case d.Recommended == "":
		d.Summary = fmt.Sprintf("%s. Too large for this computer (%.0f GB RAM) or this drive. Try a smaller model.", kind, gb(ram))
	default:
		var rv Variant
		for _, v := range variants {
			if v.Name == d.Recommended {
				rv = v
			}
		}
		d.Summary = fmt.Sprintf("%s. Recommended here: %s (%.1f GB), roughly %.0f tokens/s on a typical desktop CPU.", kind, rv.Quant, gb(rv.Size), rv.TokS)
		switch {
		case rv.GPUFit == "full" && gpu.Unified:
			d.Summary = fmt.Sprintf("%s. Recommended here: %s (%.1f GB), roughly %.0f tokens/s on this Mac's GPU.", kind, rv.Quant, gb(rv.Size), rv.GPUTokS)
		case rv.GPUFit == "full":
			d.Summary = fmt.Sprintf("%s. Recommended: %s (%.1f GB). Fits entirely on your %s: roughly %.0f tokens/s.", kind, rv.Quant, gb(rv.Size), shortGPU(gpu), rv.GPUTokS)
		case rv.GPUFit == "partial":
			d.Summary = fmt.Sprintf("%s. Recommended: %s (%.1f GB). About %d%% fits on your %s: roughly %.0f tokens/s.", kind, rv.Quant, gb(rv.Size), rv.GPUPct, shortGPU(gpu), rv.GPUTokS)
		}
		if rv.Quant == "" {
			d.Summary = fmt.Sprintf("%s. Recommended here: %s (%.1f GB).", kind, rv.Name, gb(rv.Size))
		}
		if strings.HasPrefix(strings.ToUpper(rv.Quant), "Q4") || strings.HasPrefix(strings.ToUpper(rv.Quant), "IQ4") {
			for _, v := range variants {
				if (strings.ToUpper(v.Quant) == "Q5_K_M" || strings.ToUpper(v.Quant) == "Q6_K") && v.RAMNeeded <= ram/2 && v.DiskOK {
					d.Notes = append(d.Notes, fmt.Sprintf("You have plenty of RAM: %s (%.1f GB) gives slightly better answers at lower speed.", v.Quant, gb(v.Size)))
					break
				}
			}
		}
	}
	if d.MoE {
		d.Notes = append(d.Notes, "MoE models only use a fraction of their weights per token, so they run much faster than their size suggests but still need RAM for the whole file.")
	}
	if containsStr(d.Uses, "Embeddings") {
		d.Notes = append(d.Notes, "This is an embedding model: it turns text into vectors and cannot chat.")
	}
	if containsStr(d.Uses, "Speech") {
		d.Notes = append(d.Notes, "Speech/audio model (ASR or TTS): it needs special tooling and cannot be used in the text chat.")
	}
	if containsStr(d.Uses, "Base model") {
		d.Notes = append(d.Notes, "Base (pre-trained) model: it continues text rather than following instructions. Pick an Instruct/chat version for conversations.")
	}
	if d.Vision {
		d.Notes = append(d.Notes, "Vision-capable family. AirGap-LLM chats in text only for now; image input is planned.")
	}
	if d.Gated {
		d.Notes = append(d.Notes, "Gated repository: it requires a logged-in Hugging Face account, which AirGap-LLM does not support yet. Downloads will likely fail.")
	}
	if d.Arch != "" && !llamafileArchs[d.Arch] {
		d.Notes = append(d.Notes, fmt.Sprintf("Architecture '%s' is newer than the old llamafile 0.9.x supports. llama.cpp (the default) or llamafile 0.10+ run it.", d.Arch))
	} else if t, err := time.Parse(time.RFC3339, d.LastModified); err == nil && t.After(time.Date(2025, 7, 1, 0, 0, 0, 0, time.UTC)) && d.Arch == "" {
		d.Notes = append(d.Notes, "Recent upload: the llama.cpp engine is the safest choice.")
	}
	if fat {
		d.Notes = append(d.Notes, "Your stick is FAT32: files over 4 GB cannot be stored. Reformat as exFAT.")
	}
	if gpu != nil && !gpu.Unified && !a.hasGPUEngine() {
		name := map[string]string{"cuda": "llama.cpp · CUDA", "vulkan": "llama.cpp · Vulkan"}[gi.Recommended]
		if name != "" {
			d.Notes = append(d.Notes, fmt.Sprintf("GPU speeds assume the %s engine. Install it in Engines to use your %s.", name, shortGPU(gpu)))
		}
	}
	return d
}

// RunEstimate is the fit and speed of one model file on this computer.
type RunEstimate struct {
	RAMNeeded        int64
	Fit, Why         string // good | tight | no
	CPUTokS, GPUTokS float64
	GPUFit           string // full | partial | "" (CPU only)
	GPUPct           int
}

// estimateRun: token generation is memory-bound, so speed ≈ bandwidth / bytes read per token.
// When the model fits in VRAM it runs from the GPU and needs little system RAM; when it only
// partly fits, llama.cpp splits layers between GPU and CPU and the slower CPU part dominates.
func estimateRun(size int64, activeRatio float64, ctx int, ram int64, gpu *GPU) RunEstimate {
	e := RunEstimate{RAMNeeded: ramNeeded(size, ctx)}
	perTok := float64(size) * activeRatio
	if perTok > 0 {
		e.CPUTokS = assumedBandwidth / perTok
	}
	ramNeed := e.RAMNeeded
	if gpu != nil && perTok > 0 {
		bg := gpuBandwidth(gpu)
		switch {
		case gpu.Unified: // Apple Silicon: same memory, faster path through the GPU
			e.GPUFit, e.GPUPct, e.GPUTokS = "full", 100, bg/perTok
		case uint64(e.RAMNeeded) <= gpu.VRAM*92/100:
			e.GPUFit, e.GPUPct, e.GPUTokS = "full", 100, bg/perTok
			ramNeed = 1 << 30 // weights live in VRAM; the host only needs a little working memory
		default:
			overhead := e.RAMNeeded - size
			f := (float64(gpu.VRAM)*0.85 - float64(overhead)) / float64(size)
			if f >= 0.1 {
				if f > 1 {
					f = 1
				}
				e.GPUFit, e.GPUPct = "partial", int(f*100)
				e.GPUTokS = 1 / (f*perTok/bg + (1-f)*perTok/assumedBandwidth)
				ramNeed = int64((1-f)*float64(size)) + overhead
			}
		}
	}
	// Very small models are limited by compute and overhead, not bandwidth: cap the estimate.
	e.CPUTokS, e.GPUTokS = math.Min(e.CPUTokS, maxTokS), math.Min(e.GPUTokS, maxTokS)
	switch {
	case ram == 0:
		e.Fit, e.Why = "tight", "Could not read this computer's RAM."
	case e.GPUFit == "full" && !gpu.Unified:
		e.Fit, e.Why = "good", fmt.Sprintf("Fits entirely in your GPU's %.0f GB of VRAM.", float64(gpu.VRAM)/gib)
	case ramNeed <= ram*70/100:
		e.Fit, e.Why = "good", fmt.Sprintf("Needs about %.1f GB of %.0f GB RAM.", gb(ramNeed), gb(ram))
	case ramNeed <= ram*92/100:
		e.Fit, e.Why = "tight", fmt.Sprintf("Needs about %.1f GB of %.0f GB RAM: close other apps first.", gb(ramNeed), gb(ram))
	default:
		e.Fit, e.Why = "no", fmt.Sprintf("Needs about %.1f GB but this PC has %.0f GB RAM.", gb(ramNeed), gb(ram))
	}
	if e.GPUFit == "partial" && e.Fit != "no" {
		e.Why = fmt.Sprintf("About %d%% on the GPU, the rest in RAM (%.1f GB).", e.GPUPct, gb(ramNeed))
	}
	return e
}

func shortGPU(g *GPU) string {
	if g == nil {
		return "GPU"
	}
	n := strings.TrimPrefix(strings.TrimPrefix(g.Name, "NVIDIA "), "AMD ")
	return fmt.Sprintf("%s (%.0f GB)", n, float64(g.VRAM)/gib)
}

func (a *App) hasGPUEngine() bool {
	for _, e := range a.engines.Installed() {
		if e.Variant == "cuda" || e.Variant == "vulkan" || e.Variant == "metal" {
			return true
		}
	}
	return false
}

func gb(b int64) float64 { return float64(b) / float64(gib) }

func containsStr(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}
