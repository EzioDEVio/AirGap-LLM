package main

import "testing"

func asset(name string) struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	URL    string `json:"browser_download_url"`
	Digest string `json:"digest"`
} {
	return struct {
		Name   string `json:"name"`
		Size   int64  `json:"size"`
		URL    string `json:"browser_download_url"`
		Digest string `json:"digest"`
	}{Name: name, URL: "https://github.com/x/" + name}
}

// Asset names as published by llama.cpp's release workflow (Dec 2026).
func cudaRelease() *ghRelease {
	r := &ghRelease{TagName: "b12400"}
	for _, n := range []string{
		"llama-b12400-bin-win-cpu-x64.zip", "llama-b12400-bin-win-cuda-12.4-x64.zip", "llama-b12400-bin-win-cuda-13.5-x64.zip",
		"llama-b12400-bin-win-cuda-13.5-arm64.zip", "cudart-llama-bin-win-cuda-12.4-x64.zip", "cudart-llama-bin-win-cuda-13.5-x64.zip",
		"cudart-llama-bin-win-cuda-13.5-arm64.zip", "llama-b12400-bin-ubuntu-cuda-12.8-x64.tar.gz", "llama-b12400-bin-ubuntu-cuda-13.5-x64.tar.gz",
		"cudart-llama-b12400-bin-ubuntu-cuda-12.8-x64.tar.gz", "cudart-llama-b12400-bin-ubuntu-cuda-13.5-x64.tar.gz",
		"llama-b12400-bin-ubuntu-vulkan-x64.tar.gz",
	} {
		r.Assets = append(r.Assets, asset(n))
	}
	return r
}

func TestPickCudaAssets(t *testing.T) {
	cases := []struct {
		goos, goarch string
		maxCUDA      float64
		want         []string
		wantErr      bool
	}{
		{"windows", "amd64", 13.0, []string{"llama-b12400-bin-win-cuda-13.5-x64.zip", "cudart-llama-bin-win-cuda-13.5-x64.zip"}, false},
		{"windows", "amd64", 12.6, []string{"llama-b12400-bin-win-cuda-12.4-x64.zip", "cudart-llama-bin-win-cuda-12.4-x64.zip"}, false},
		{"windows", "amd64", 0, []string{"llama-b12400-bin-win-cuda-12.4-x64.zip", "cudart-llama-bin-win-cuda-12.4-x64.zip"}, false},
		{"windows", "amd64", 11.8, nil, true},
		{"windows", "arm64", 13.2, []string{"llama-b12400-bin-win-cuda-13.5-arm64.zip", "cudart-llama-bin-win-cuda-13.5-arm64.zip"}, false},
		{"linux", "amd64", 12.8, []string{"llama-b12400-bin-ubuntu-cuda-12.8-x64.tar.gz", "cudart-llama-b12400-bin-ubuntu-cuda-12.8-x64.tar.gz"}, false},
		{"linux", "amd64", 13.1, []string{"llama-b12400-bin-ubuntu-cuda-13.5-x64.tar.gz", "cudart-llama-b12400-bin-ubuntu-cuda-13.5-x64.tar.gz"}, false},
		{"darwin", "arm64", 0, nil, true},
	}
	for _, c := range cases {
		files, err := pickCudaAssets(cudaRelease(), c.goos, c.goarch, c.maxCUDA)
		if c.wantErr {
			if err == nil {
				t.Errorf("%s/%s cuda %.1f: expected error, got %v", c.goos, c.goarch, c.maxCUDA, files)
			}
			continue
		}
		if err != nil || len(files) != 2 || files[0].name != c.want[0] || files[1].name != c.want[1] {
			t.Errorf("%s/%s cuda %.1f: got %+v %v", c.goos, c.goarch, c.maxCUDA, files, err)
		}
	}
	// the cpu pick must ignore CUDA and cudart archives
	if a, _, _, _, err := pickLlamaCppAsset(cudaRelease(), "cpu", "windows", "amd64"); err != nil || a != "llama-b12400-bin-win-cpu-x64.zip" {
		t.Errorf("cpu pick: %q %v", a, err)
	}
}

func TestParseNvidiaSMI(t *testing.T) {
	hdr := "| NVIDIA-SMI 566.36    Driver Version: 566.36    CUDA Version: 12.7     |"
	g := parseNvidiaSMI("NVIDIA GeForce RTX 4070 Laptop GPU, 8188, 566.36\n", parseMaxCUDA(hdr))
	if len(g) != 1 || g[0].VRAM != 8188*1024*1024 || g[0].MaxCUDA != 12.7 || g[0].Vendor != "nvidia" || g[0].Driver != "566.36" {
		t.Fatalf("got %+v", g)
	}
}

func TestParseWindowsAdaptersAndSummary(t *testing.T) {
	raw := `[{"n":"Intel(R) UHD Graphics","m":1073741824,"d":"31.0"},{"n":"NVIDIA GeForce RTX 4070 Laptop GPU","m":8585740288,"d":"32.0"},{"n":"Microsoft Basic Display Adapter","m":null,"d":"10"}]`
	ad := parseWindowsAdapters([]byte(raw))
	if len(ad) != 2 {
		t.Fatalf("adapters: %+v", ad)
	}
	// nvidia-smi already reported the NVIDIA card: the registry copy must not be duplicated
	smi := parseNvidiaSMI("NVIDIA GeForce RTX 4070 Laptop GPU, 8188, 566.36", 12.7)
	all := mergeGPUs(smi, ad)
	if len(all) != 2 {
		t.Fatalf("merge: %+v", all)
	}
	info := summarizeGPUs(all, "windows", "amd64")
	if info.Best == nil || info.Best.Vendor != "nvidia" || info.Recommended != "cuda" {
		t.Fatalf("summary: %+v", info)
	}
	// single object (one adapter) is valid ConvertTo-Json output too
	if one := parseWindowsAdapters([]byte(`{"n":"AMD Radeon RX 7800 XT","m":"17163091968","d":"1"}`)); len(one) != 1 || one[0].Vendor != "amd" {
		t.Fatalf("single: %+v", one)
	}
	if s := summarizeGPUs([]GPU{{Name: "AMD Radeon RX 7800 XT", Vendor: "amd", VRAM: 16 * gib}}, "linux", "amd64"); s.Recommended != "vulkan" {
		t.Fatalf("amd: %+v", s)
	}
	if s := summarizeGPUs([]GPU{{Name: "Intel(R) UHD Graphics", Vendor: "intel", VRAM: gib}}, "windows", "amd64"); s.Recommended != "cpu" || s.Best != nil {
		t.Fatalf("igpu: %+v", s)
	}
}

func TestEstimateRunLaptop4070(t *testing.T) {
	gpu := &GPU{Name: "NVIDIA GeForce RTX 4070 Laptop GPU", Vendor: "nvidia", VRAM: 8188 << 20}
	ram := int64(16 * gib)
	// Qwen3-8B Q4_K_M (5.03 GB): fully on the GPU, several times faster than CPU
	e := estimateRun(5027783488, 1, 8192, ram, gpu)
	if e.GPUFit != "full" || e.Fit != "good" || e.GPUTokS < 25 || e.GPUTokS < 3*e.CPUTokS {
		t.Errorf("8B Q4: %+v", e)
	}
	// Qwen3-8B Q8_0 (8.7 GB): partly on the GPU
	e = estimateRun(8709519360, 1, 8192, ram, gpu)
	if e.GPUFit != "partial" || e.GPUPct < 50 || e.Fit == "no" {
		t.Errorf("8B Q8: %+v", e)
	}
	// Qwen3-30B-A3B Q4 (18.6 GB, ~10% active): partial offload, needs most of the 16 GB RAM
	e = estimateRun(18556682240, 3.3/30.5, 8192, ram, gpu)
	if e.GPUFit != "partial" || e.Fit == "good" || e.GPUTokS < e.CPUTokS {
		t.Errorf("30B-A3B: %+v", e)
	}
	// no GPU: unchanged CPU behaviour (calibrated to ~7 tok/s for 8B Q4)
	e = estimateRun(5027783488, 1, 8192, ram, nil)
	if e.GPUFit != "" || e.CPUTokS < 6 || e.CPUTokS > 8 {
		t.Errorf("cpu: %+v", e)
	}
}
