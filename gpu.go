package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// GPU is a graphics processor that llama.cpp can offload model layers to.
type GPU struct {
	Name    string  `json:"name"`
	Vendor  string  `json:"vendor"` // nvidia | amd | intel | apple | other
	VRAM    uint64  `json:"vram"`   // bytes (for Apple: share of unified memory usable by the GPU)
	Driver  string  `json:"driver,omitempty"`
	MaxCUDA float64 `json:"max_cuda,omitempty"` // highest CUDA version the NVIDIA driver supports, e.g. 13.0
	Unified bool    `json:"unified,omitempty"`  // shares system RAM (Apple Silicon)
}

// GPUInfo is what the UI and the advice use: the best GPU and the engine that suits it.
type GPUInfo struct {
	GPUs        []GPU  `json:"gpus"`
	Best        *GPU   `json:"best"`
	Recommended string `json:"recommended"` // engine variant: cuda | vulkan | metal | cpu
	Reason      string `json:"reason"`
}

var (
	gpuOnce   sync.Mutex
	gpuCached *GPUInfo
	gpuAt     time.Time
)

// detectGPU is cached for 10 minutes: probing runs external tools.
func detectGPU() GPUInfo {
	gpuOnce.Lock()
	defer gpuOnce.Unlock()
	if gpuCached != nil && time.Since(gpuAt) < 10*time.Minute {
		return *gpuCached
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	gpus := probeGPUs(ctx)
	info := summarizeGPUs(gpus, runtime.GOOS, runtime.GOARCH)
	gpuCached, gpuAt = &info, time.Now()
	return info
}

func probeGPUs(ctx context.Context) []GPU {
	// AIRGAP_TEST_GPU="name;vram_mib;vendor;max_cuda" simulates a GPU (development and screenshots).
	if f := strings.Split(os.Getenv("AIRGAP_TEST_GPU"), ";"); len(f) == 4 {
		mib, _ := strconv.ParseFloat(f[1], 64)
		cuda, _ := strconv.ParseFloat(f[3], 64)
		return []GPU{{Name: f[0], VRAM: uint64(mib * 1024 * 1024), Vendor: f[2], MaxCUDA: cuda}}
	}
	var gpus []GPU
	gpus = append(gpus, probeNvidia(ctx)...)
	switch runtime.GOOS {
	case "windows":
		gpus = mergeGPUs(gpus, probeWindowsRegistry(ctx))
	case "linux":
		gpus = mergeGPUs(gpus, probeLinuxDRM())
	case "darwin":
		if runtime.GOARCH == "arm64" {
			total, _ := memoryInfo()
			// macOS lets the GPU wire roughly 2/3–3/4 of unified memory.
			gpus = append(gpus, GPU{Name: "Apple Silicon GPU", Vendor: "apple", VRAM: total * 70 / 100, Unified: true})
		}
	}
	return gpus
}

var cudaVerRe = regexp.MustCompile(`CUDA Version:\s*([0-9]+\.[0-9]+)`)

func nvidiaSMIPath() string {
	if p, err := exec.LookPath("nvidia-smi"); err == nil {
		return p
	}
	if runtime.GOOS == "windows" {
		for _, p := range []string{
			filepath.Join(os.Getenv("SystemRoot"), "System32", "nvidia-smi.exe"),
			filepath.Join(os.Getenv("ProgramFiles"), "NVIDIA Corporation", "NVSMI", "nvidia-smi.exe"),
		} {
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
	}
	return ""
}

func probeNvidia(ctx context.Context) []GPU {
	smi := nvidiaSMIPath()
	if smi == "" {
		return nil
	}
	cmd := exec.CommandContext(ctx, smi, "--query-gpu=name,memory.total,driver_version", "--format=csv,noheader,nounits")
	configureCmd(cmd)
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	maxCUDA := 0.0
	cmd2 := exec.CommandContext(ctx, smi)
	configureCmd(cmd2)
	if hdr, err := cmd2.Output(); err == nil {
		maxCUDA = parseMaxCUDA(string(hdr))
	}
	return parseNvidiaSMI(string(out), maxCUDA)
}

func parseMaxCUDA(header string) float64 {
	if m := cudaVerRe.FindStringSubmatch(header); m != nil {
		v, _ := strconv.ParseFloat(m[1], 64)
		return v
	}
	return 0
}

// parseNvidiaSMI reads lines like "NVIDIA GeForce RTX 4070 Laptop GPU, 8188, 566.36".
func parseNvidiaSMI(out string, maxCUDA float64) []GPU {
	var gpus []GPU
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Split(line, ",")
		if len(f) < 2 {
			continue
		}
		mib, err := strconv.ParseFloat(strings.TrimSpace(f[1]), 64)
		if err != nil {
			continue
		}
		g := GPU{Name: strings.TrimSpace(f[0]), Vendor: "nvidia", VRAM: uint64(mib * 1024 * 1024), MaxCUDA: maxCUDA}
		if len(f) > 2 {
			g.Driver = strings.TrimSpace(f[2])
		}
		gpus = append(gpus, g)
	}
	return gpus
}

// probeWindowsRegistry reads every display adapter's name and real VRAM size.
// (WMI's AdapterRAM is a 32-bit field that caps at 4 GB, so the registry is used instead.)
func probeWindowsRegistry(ctx context.Context) []GPU {
	script := `$k='HKLM:\SYSTEM\CurrentControlSet\Control\Class\{4d36e968-e325-11ce-bfc1-08002be10318}\0*';` +
		`Get-ItemProperty $k -ErrorAction SilentlyContinue | ForEach-Object { [pscustomobject]@{ n=$_.DriverDesc; m=$_.'HardwareInformation.qwMemorySize'; d=$_.DriverVersion } } | ConvertTo-Json -Compress`
	cmd := exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command", script)
	configureCmd(cmd)
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	return parseWindowsAdapters(out)
}

func parseWindowsAdapters(raw []byte) []GPU {
	type ad struct {
		N string `json:"n"`
		M any    `json:"m"`
		D string `json:"d"`
	}
	var list []ad
	s := strings.TrimSpace(string(raw))
	if strings.HasPrefix(s, "{") {
		s = "[" + s + "]"
	}
	if json.Unmarshal([]byte(s), &list) != nil {
		return nil
	}
	var gpus []GPU
	for _, a := range list {
		if a.N == "" || strings.Contains(strings.ToLower(a.N), "basic display") || strings.Contains(strings.ToLower(a.N), "remote") {
			continue
		}
		var mem uint64
		switch v := a.M.(type) {
		case float64:
			mem = uint64(v)
		case string:
			mem, _ = strconv.ParseUint(v, 10, 64)
		}
		gpus = append(gpus, GPU{Name: a.N, Vendor: vendorOf(a.N), VRAM: mem, Driver: a.D})
	}
	return gpus
}

func probeLinuxDRM() []GPU {
	var gpus []GPU
	cards, _ := filepath.Glob("/sys/class/drm/card[0-9]*/device")
	seen := map[string]bool{}
	for _, dev := range cards {
		real, _ := filepath.EvalSymlinks(dev)
		if seen[real] {
			continue
		}
		seen[real] = true
		vendorID, _ := os.ReadFile(filepath.Join(dev, "vendor"))
		vram, _ := os.ReadFile(filepath.Join(dev, "mem_info_vram_total")) // amdgpu exposes this
		v := strings.TrimSpace(string(vendorID))
		switch v {
		case "0x1002":
			n, _ := strconv.ParseUint(strings.TrimSpace(string(vram)), 10, 64)
			gpus = append(gpus, GPU{Name: "AMD Radeon GPU", Vendor: "amd", VRAM: n})
		case "0x8086":
			gpus = append(gpus, GPU{Name: "Intel GPU", Vendor: "intel"})
		}
	}
	return gpus
}

func vendorOf(name string) string {
	l := strings.ToLower(name)
	switch {
	case strings.Contains(l, "nvidia") || strings.Contains(l, "geforce") || strings.Contains(l, "quadro") || strings.Contains(l, "rtx"):
		return "nvidia"
	case strings.Contains(l, "amd") || strings.Contains(l, "radeon"):
		return "amd"
	case strings.Contains(l, "intel") || strings.Contains(l, "arc"):
		return "intel"
	}
	return "other"
}

// mergeGPUs adds registry/DRM entries that nvidia-smi did not already report.
func mergeGPUs(base, extra []GPU) []GPU {
	for _, e := range extra {
		dup := false
		for _, b := range base {
			if b.Vendor == e.Vendor && (strings.Contains(b.Name, e.Name) || strings.Contains(e.Name, b.Name) || e.Vendor == "nvidia") {
				dup = true
			}
		}
		if !dup {
			base = append(base, e)
		}
	}
	return base
}

// summarizeGPUs picks the most capable GPU and the llama.cpp build that suits it.
func summarizeGPUs(gpus []GPU, goos, goarch string) GPUInfo {
	info := GPUInfo{GPUs: gpus, Recommended: "cpu", Reason: "No dedicated GPU found: the CPU build works everywhere."}
	if info.GPUs == nil {
		info.GPUs = []GPU{}
	}
	cand := append([]GPU(nil), gpus...)
	sort.SliceStable(cand, func(i, j int) bool { return cand[i].VRAM > cand[j].VRAM })
	for i := range cand {
		g := cand[i]
		usable := g.Unified || g.VRAM >= 3*gib || (g.Vendor == "nvidia" && g.VRAM >= 2*gib)
		if !usable {
			continue
		}
		info.Best = &g
		switch {
		case g.Vendor == "apple" || goos == "darwin":
			info.Recommended, info.Reason = "metal", "Apple Silicon: the macOS build uses the GPU through Metal."
		case g.Vendor == "nvidia":
			info.Recommended, info.Reason = "cuda", "NVIDIA GPU: the CUDA build is the fastest option."
		default:
			info.Recommended, info.Reason = "vulkan", "AMD/Intel GPU: the Vulkan build uses it."
		}
		break
	}
	return info
}

// ---------------------------------------------------------------- speed model

// Effective memory bandwidth used for the rough speed estimate on a GPU.
func gpuBandwidth(g *GPU) float64 {
	if g == nil {
		return 0
	}
	switch {
	case g.Unified:
		return 90e9 // Apple Silicon (M-series base ~100 GB/s; Pro/Max are faster)
	case g.VRAM >= 20*gib:
		return 500e9
	case g.VRAM >= 11*gib:
		return 300e9
	default:
		return 180e9 // laptop / mid-range cards (e.g. RTX 4060/4070 Laptop)
	}
}
