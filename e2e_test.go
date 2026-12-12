package main

// End-to-end test: the real thing, the way a user does it, through the app's own HTTP API.
//   1. install an engine from GitHub (llama.cpp CPU build, or llamafile)
//   2. download a tiny model from Hugging Face (SHA-256 verified)
//   3. start it, wait until it is ready, and chat with it
//
// It downloads a few hundred MB, so it only runs when asked:
//   AIRGAP_E2E=1 go test -run TestEndToEnd -v -timeout 30m
// Optional: AIRGAP_E2E_ENGINE=llamafile, AIRGAP_E2E_DATA=<dir to cache models>, GITHUB_TOKEN.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type e2eClient struct {
	t     *testing.T
	base  string
	token string
}

func (c *e2eClient) do(method, path string, body any, out any) int {
	c.t.Helper()
	var rd io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rd = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, c.base+path, rd)
	req.Header.Set("X-AirGap-Token", c.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		c.t.Fatalf("%s %s: %d %s", method, path, resp.StatusCode, raw)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			c.t.Fatalf("%s %s: bad JSON %q", method, path, raw)
		}
	}
	return resp.StatusCode
}

func waitFor(t *testing.T, what string, timeout time.Duration, check func() (bool, string)) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	last := ""
	for time.Now().Before(deadline) {
		ok, status := check()
		if ok {
			return
		}
		if status != last {
			t.Logf("%s: %s", what, status)
			last = status
		}
		time.Sleep(2 * time.Second)
	}
	t.Fatalf("timed out waiting for %s (last status: %s)", what, last)
}

func TestEndToEnd(t *testing.T) {
	if os.Getenv("AIRGAP_E2E") != "1" {
		t.Skip("set AIRGAP_E2E=1 to run the end-to-end test (downloads an engine and a model)")
	}
	engine := os.Getenv("AIRGAP_E2E_ENGINE")
	if engine == "" {
		engine = "llamacpp"
	}
	repo, variant := "ggml-org/gemma-3-270m-it-GGUF", "gemma-3-270m-it-Q8_0"
	if engine == "llamafile" { // llamafile bundles an older llama.cpp: use an architecture it knows
		repo, variant = "Qwen/Qwen3-0.6B-GGUF", "Qwen3-0.6B-Q8_0"
	}

	root := t.TempDir()
	data := os.Getenv("AIRGAP_E2E_DATA") // lets CI cache models between runs
	if data == "" {
		data = filepath.Join(root, "data")
	}
	app, err := NewApp(root, data)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Shutdown()
	cfg := app.Config()
	cfg.Engine, cfg.EngineVariant, cfg.GPUMode, cfg.CtxSize = engine, "cpu", "cpu", 2048 // CI machines have no usable GPU
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(app.routes())
	defer srv.Close()
	c := &e2eClient{t: t, base: srv.URL, token: app.token}

	var sys SystemInfo
	c.do("GET", "/api/system", nil, &sys)
	t.Logf("platform %s, %d CPUs, %.1f GB RAM, drive %s", sys.Platform, sys.CPUs, float64(sys.RAMTotal)/gib, sys.Drive.FS)

	// 1. engine (AIRGAP_E2E_ENGINE_PATH: use a local llama-server-compatible binary instead,
	// e.g. tools/fake-llama-server, to test everything else without GitHub)
	var inst struct{ Job string }
	if p := os.Getenv("AIRGAP_E2E_ENGINE_PATH"); p != "" {
		rel, _ := filepath.Rel(data, p)
		if err := app.engines.register(EngineInfo{Kind: "llamacpp", Variant: "cpu", Version: "local", Platform: platformKey(), Rel: filepath.ToSlash(rel)}); err != nil {
			t.Fatal(err)
		}
	} else {
		c.do("POST", "/api/engines/install", map[string]string{"kind": engine, "variant": "cpu"}, &inst)
	}
	jobDone := func(id string) (bool, string) {
		var jobs []Job
		c.do("GET", "/api/downloads", nil, &jobs)
		for _, j := range jobs {
			if j.ID == id {
				if j.Status == "error" || j.Status == "canceled" {
					t.Fatalf("%s failed: %s %s", j.Title, j.Status, j.Error)
				}
				return j.Status == "done", fmt.Sprintf("%s %s %.0f/%.0f MB", j.Title, j.Status, float64(j.Done)/1e6, float64(j.Total)/1e6)
			}
		}
		return false, "job not listed"
	}
	if inst.Job != "" {
		waitFor(t, "engine install", 15*time.Minute, func() (bool, string) { return jobDone(inst.Job) })
	}
	var eng struct{ Installed []EngineInfo }
	c.do("GET", "/api/engines", nil, &eng)
	if len(eng.Installed) == 0 {
		t.Fatal("engine not registered after install")
	}
	t.Logf("engine: %+v", eng.Installed)

	// 2. model
	var dl struct {
		Started  []string
		Problems []string
	}
	c.do("POST", "/api/downloads", map[string]any{"items": []map[string]string{{"repo": repo, "variant": variant}}}, &dl)
	if len(dl.Started) != 1 {
		t.Fatalf("model download did not start: %+v", dl)
	}
	waitFor(t, "model download", 15*time.Minute, func() (bool, string) {
		var jobs []Job
		c.do("GET", "/api/downloads", nil, &jobs)
		for _, j := range jobs {
			if j.Kind == "model" && j.Variant == variant {
				if j.Status == "error" {
					t.Fatalf("download failed: %s", j.Error)
				}
				return j.Status == "done", fmt.Sprintf("%s %.0f/%.0f MB", j.Status, float64(j.Done)/1e6, float64(j.Total)/1e6)
			}
		}
		return false, "not listed"
	})
	var models []InstalledModel
	c.do("GET", "/api/models", nil, &models)
	var modelID string
	for _, m := range models {
		if strings.HasPrefix(m.Name, variant) {
			modelID = m.ID
			if !m.Verified {
				t.Errorf("model is not marked SHA-256 verified")
			}
		}
	}
	if modelID == "" {
		t.Fatalf("downloaded model not in library: %+v", models)
	}

	// 3. run and chat
	var started struct{ ID string }
	c.do("POST", "/api/instances", map[string]any{"model_id": modelID}, &started)
	logs := func() string {
		var lines []string
		req, _ := http.NewRequest("GET", c.base+"/api/instances/"+started.ID+"/log", nil)
		req.Header.Set("X-AirGap-Token", c.token)
		if resp, err := http.DefaultClient.Do(req); err == nil {
			_ = json.NewDecoder(resp.Body).Decode(&lines)
			resp.Body.Close()
		}
		if len(lines) > 40 {
			lines = lines[len(lines)-40:]
		}
		return strings.Join(lines, "\n")
	}
	waitFor(t, "model ready", 5*time.Minute, func() (bool, string) {
		var list []Instance
		c.do("GET", "/api/instances", nil, &list)
		for _, in := range list {
			if in.ID == started.ID {
				if in.Status == "error" {
					t.Fatalf("engine failed: %s\nlog:\n%s", in.Error, logs())
				}
				return in.Status == "ready", in.Status
			}
		}
		return false, "not listed"
	})
	var chat struct {
		Choices []struct {
			Message struct {
				Content          string `json:"content"`
				ReasoningContent string `json:"reasoning_content"`
			} `json:"message"`
		} `json:"choices"`
	}
	c.do("POST", "/api/chat/"+started.ID, map[string]any{
		"messages":    []map[string]string{{"role": "user", "content": "Reply with one word: hello"}},
		"max_tokens":  32,
		"temperature": 0,
		"stream":      false,
	}, &chat)
	if len(chat.Choices) == 0 || strings.TrimSpace(chat.Choices[0].Message.Content+chat.Choices[0].Message.ReasoningContent) == "" {
		t.Fatalf("empty reply: %+v\nlog:\n%s", chat, logs())
	}
	t.Logf("model replied: %q", chat.Choices[0].Message.Content)

	c.do("DELETE", "/api/instances/"+started.ID, nil, nil)
}
