package main

import (
	"os"
	"path/filepath"
	"testing"
)

// A download that was running when the app closed comes back as "paused", keeps its
// partial file and reports the bytes already on disk.
func TestDownloadsSurviveRestart(t *testing.T) {
	root := t.TempDir()
	data := filepath.Join(root, "data")
	a, err := NewApp(root, data)
	if err != nil {
		t.Fatal(err)
	}
	sj := &savedJob{Repo: "ggml-org/gemma-3-270m-it-GGUF", Variant: "gemma-3-270m-it-Q8_0", Title: "gemma-3-270m-it-Q8_0",
		Files: []savedFile{{URL: "https://huggingface.co/ggml-org/gemma-3-270m-it-GGUF/resolve/main/gemma-3-270m-it-Q8_0.gguf",
			Rel: "models/ggml-org__gemma-3-270m-it-GGUF/gemma-3-270m-it-Q8_0.gguf", Name: "gemma-3-270m-it-Q8_0.gguf", Size: 1000}}}
	j, err := a.jobFromSaved(sj)
	if err != nil {
		t.Fatal(err)
	}
	a.dl.add(j, false) // as if it had been running
	_ = os.MkdirAll(filepath.Dir(j.Files[0].Dest), 0o755)
	if err := os.WriteFile(j.Files[0].Dest+".part", make([]byte, 400), 0o644); err != nil {
		t.Fatal(err)
	}
	a.dl.PauseAll()

	// "restart": a new app on the same stick
	b, err := NewApp(root, data)
	if err != nil {
		t.Fatal(err)
	}
	jobs := b.dl.Snapshot()
	if len(jobs) != 1 || jobs[0].Status != "paused" || !jobs[0].Resumable || jobs[0].Done != 400 || jobs[0].Total != 1000 {
		t.Fatalf("after restart: %+v", jobs)
	}
	// canceling a paused download removes its partial file and forgets it
	b.dl.Cancel(jobs[0].ID)
	b.dl.persist()
	if _, err := os.Stat(j.Files[0].Dest + ".part"); !os.IsNotExist(err) {
		t.Fatal("partial file should be removed")
	}
	c, _ := NewApp(root, data)
	if n := len(c.dl.Snapshot()); n != 0 {
		t.Fatalf("canceled download came back: %d", n)
	}
}

func TestSavedJobRejectsUnsafePaths(t *testing.T) {
	a, _ := NewApp(t.TempDir(), filepath.Join(t.TempDir(), "data"))
	bad := []savedFile{
		{URL: "https://evil.example.com/x.gguf", Rel: "models/a__b/x.gguf", Name: "x.gguf"},
		{URL: "https://huggingface.co/a/b/resolve/main/x.gguf", Rel: "models/../../x.gguf", Name: "x.gguf"},
		{URL: "https://huggingface.co/a/b/resolve/main/x.gguf", Rel: "engines/x.gguf", Name: "x.gguf"},
		{URL: "http://huggingface.co/a/b/resolve/main/x.gguf", Rel: "models/a__b/x.gguf", Name: "x.gguf"},
	}
	for _, f := range bad {
		if _, err := a.jobFromSaved(&savedJob{Repo: "a/b", Files: []savedFile{f}}); err == nil {
			t.Errorf("accepted unsafe entry %+v", f)
		}
	}
}
