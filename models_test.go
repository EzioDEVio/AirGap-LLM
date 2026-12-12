package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The data folder can live somewhere else than the program (the -data flag, or CI where the
// workspace is on D: and the temp folder on C:). Model IDs must not depend on the two sharing a volume.
func TestModelIDsWithSeparateDataFolder(t *testing.T) {
	root, data := t.TempDir(), t.TempDir()
	a, err := NewApp(root, data)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(data, "models", "ggml-org__gemma-3-270m-it-GGUF")
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "gemma-3-270m-it-Q8_0.gguf"), []byte("x"), 0o644)
	_ = os.WriteFile(filepath.Join(root, "Qwen3-8B-Q4_K_M.gguf"), []byte("y"), 0o644) // copied by hand next to the app
	ms := a.scanModels()
	if len(ms) != 2 {
		t.Fatalf("models: %+v", ms)
	}
	want := map[string]string{"gemma-3-270m-it-Q8_0": "data/models/ggml-org__gemma-3-270m-it-GGUF/gemma-3-270m-it-Q8_0.gguf", "Qwen3-8B-Q4_K_M": "root/Qwen3-8B-Q4_K_M.gguf"}
	for _, m := range ms {
		if m.ID != want[m.Name] {
			t.Errorf("%s: id %q, want %q", m.Name, m.ID, want[m.Name])
		}
		if got, err := a.findModel(m.ID); err != nil || got.Name != m.Name {
			t.Errorf("findModel(%q): %v", m.ID, err)
		}
		if strings.Contains(m.ID, "..") {
			t.Errorf("id escapes: %q", m.ID)
		}
	}
}

func TestLlamafileFlags(t *testing.T) {
	for v, legacy := range map[string]bool{"0.9.3": true, "0.8.17": true, "found on drive": true, "0.10.7": false, "0.11.0": false, "1.0.0": false} {
		if llamafileIsLegacy(v) != legacy {
			t.Errorf("%q: legacy=%v", v, !legacy)
		}
	}
	cpu := Config{GPUMode: "cpu"}
	if a := gpuArgs(cpu, true, true); len(a) < 2 || a[0] != "--gpu" || a[1] != "disable" {
		t.Errorf("llamafile cpu: %v", a)
	}
	if a := gpuArgs(Config{GPUMode: "auto"}, true, false); len(a) != 2 || a[1] != "disable" {
		t.Errorf("llamafile without GPU: %v", a)
	}
	if a := gpuArgs(Config{GPUMode: "auto"}, false, true); a != nil {
		t.Errorf("llama.cpp auto should pass nothing: %v", a)
	}
}
