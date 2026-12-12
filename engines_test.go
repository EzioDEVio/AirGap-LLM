package main

import (
	"strings"
	"testing"
)

// Asset names copied from llama.cpp's release-publish.yml (Dec 2026).
var llamaAssets = []string{
	"llama-b7400-bin-android-arm64-snapdragon.tar.gz", "llama-b7400-bin-android-arm64.tar.gz",
	"llama-b7400-bin-linux-arm64-snapdragon.tar.gz", "llama-b7400-bin-macos-arm64.tar.gz",
	"llama-b7400-bin-ubuntu-26.04-s390x.tar.gz", "llama-b7400-bin-ubuntu-arm64.tar.gz",
	"llama-b7400-bin-ubuntu-cuda-12.8-x64.tar.gz", "llama-b7400-bin-ubuntu-cuda-13.5-x64.tar.gz",
	"llama-b7400-bin-ubuntu-openvino-2026.5.1-x64.tar.gz", "llama-b7400-bin-ubuntu-rocm-10.0-x64.tar.gz",
	"llama-b7400-bin-ubuntu-sycl-fp16-x64.tar.gz", "llama-b7400-bin-ubuntu-vulkan-arm64.tar.gz",
	"llama-b7400-bin-ubuntu-vulkan-x64.tar.gz", "llama-b7400-bin-ubuntu-x64.tar.gz",
	"llama-b7400-bin-win-cpu-arm64.zip", "llama-b7400-bin-win-cpu-x64.zip", "llama-b7400-bin-win-cuda-12.4-x64.zip",
	"cudart-llama-bin-win-cuda-12.4-x64.zip", "llama-b7400-bin-win-opencl-adreno-arm64.zip",
	"llama-b7400-bin-win-openvino-2026.5.1-x64.zip", "llama-b7400-bin-win-sycl-x64.zip",
	"llama-b7400-bin-win-vulkan-arm64.zip", "llama-b7400-bin-win-vulkan-x64.zip", "llama-b7400-xcframework.zip",
}

func TestPickLlamaCppAsset(t *testing.T) {
	rel := &ghRelease{TagName: "b7400"}
	for _, n := range llamaAssets {
		rel.Assets = append(rel.Assets, struct {
			Name   string `json:"name"`
			Size   int64  `json:"size"`
			URL    string `json:"browser_download_url"`
			Digest string `json:"digest"`
		}{Name: n})
	}
	want := map[string]map[string]string{
		"linux-amd64":   {"cpu": "llama-b7400-bin-ubuntu-x64.tar.gz", "vulkan": "llama-b7400-bin-ubuntu-vulkan-x64.tar.gz"},
		"linux-arm64":   {"cpu": "llama-b7400-bin-ubuntu-arm64.tar.gz", "vulkan": "llama-b7400-bin-ubuntu-vulkan-arm64.tar.gz"},
		"windows-amd64": {"cpu": "llama-b7400-bin-win-cpu-x64.zip", "vulkan": "llama-b7400-bin-win-vulkan-x64.zip"},
		"windows-arm64": {"cpu": "llama-b7400-bin-win-cpu-arm64.zip", "vulkan": "llama-b7400-bin-win-vulkan-arm64.zip"},
		"darwin-arm64":  {"cpu": "llama-b7400-bin-macos-arm64.tar.gz"},
	}
	for key, m := range want {
		goos, goarch, _ := strings.Cut(key, "-")
		for v, exp := range m {
			name, _, _, _, err := pickLlamaCppAsset(rel, v, goos, goarch)
			if err != nil || name != exp {
				t.Errorf("%s/%s: got %q (%v), want %q", key, v, name, err, exp)
			}
		}
	}
	if _, _, _, _, err := pickLlamaCppAsset(rel, "cpu", "darwin", "amd64"); err == nil {
		t.Error("intel mac should report no build")
	}
}

func TestGuessParams(t *testing.T) {
	cases := []struct {
		name          string
		total, active float64
		moe           bool
	}{
		{"Qwen3-8B-GGUF", 8, 0, false},
		{"Qwen3-30B-A3B-GGUF", 30, 3, true},
		{"gemma-3-270m-it-GGUF", 0.27, 0, false},
		{"Llama-3.2-1B-Instruct-GGUF", 1, 0, false},
	}
	for _, c := range cases {
		tot, act, moe := guessParams(c.name)
		if tot != c.total || act != c.active || moe != c.moe {
			t.Errorf("%s: got %v %v %v", c.name, tot, act, moe)
		}
	}
}

func TestBuildVariantsSplits(t *testing.T) {
	tree := []hfTreeEntry{
		{Type: "file", Path: "Q4_K_M/M-Q4_K_M-00001-of-00002.gguf", Size: 10},
		{Type: "file", Path: "Q4_K_M/M-Q4_K_M-00002-of-00002.gguf", Size: 5},
		{Type: "file", Path: "M-Q8_0.gguf", Size: 30},
		{Type: "file", Path: "mmproj-F16.gguf", Size: 3},
		{Type: "file", Path: "README.md", Size: 1},
	}
	v, mm := buildVariants(tree)
	if !mm || len(v) != 2 || v[0].Name != "M-Q4_K_M" || v[0].Size != 15 || len(v[0].Files) != 2 || v[0].Quant != "Q4_K_M" || v[1].Quant != "Q8_0" {
		t.Fatalf("bad variants: %+v", v)
	}
}

// llama.cpp's "latest" release (v1.1.1) has no binaries; builds live in pre-release b-tags.
func TestPickFromReleasesSkipsVersionedRelease(t *testing.T) {
	versioned := ghRelease{TagName: "v1.1.1"}
	versioned.Assets = append(versioned.Assets, struct {
		Name   string `json:"name"`
		Size   int64  `json:"size"`
		URL    string `json:"browser_download_url"`
		Digest string `json:"digest"`
	}{Name: "nightly-tag.txt"})
	build := ghRelease{TagName: "b12400"}
	for _, n := range []string{"llama-b12400-bin-win-cpu-x64.zip", "llama-b12400-bin-win-vulkan-x64.zip", "llama-b12400-bin-macos-arm64.tar.gz"} {
		build.Assets = append(build.Assets, struct {
			Name   string `json:"name"`
			Size   int64  `json:"size"`
			URL    string `json:"browser_download_url"`
			Digest string `json:"digest"`
		}{Name: n, Digest: "sha256:abc"})
	}
	got, err := pickFromReleases([]ghRelease{versioned, build}, "cpu", "windows", "amd64", 0)
	if err != nil || got.tag != "b12400" || got.files[0].name != "llama-b12400-bin-win-cpu-x64.zip" || got.files[0].digest != "abc" {
		t.Fatalf("got %+v, %v", got, err)
	}
	if _, err := pickFromReleases([]ghRelease{versioned}, "cpu", "windows", "amd64", 0); err == nil {
		t.Fatal("expected error when no release has binaries")
	}
}
