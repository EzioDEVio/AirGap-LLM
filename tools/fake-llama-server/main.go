// fake-llama-server mimics the subset of llama.cpp's llama-server API that AirGap-LLM uses
// (/health and streaming /v1/chat/completions with --api-key). It lets CI and contributors
// test the app end-to-end without downloading a real engine or model.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
)

func main() {
	model := flag.String("m", "", "model path")
	host := flag.String("host", "127.0.0.1", "")
	port := flag.Int("port", 8080, "")
	key := flag.String("api-key", "", "")
	flag.Int("c", 4096, "")
	flag.Int("t", 0, "")
	flag.Int("ngl", 0, "")
	flag.Parse()
	if _, err := os.Stat(*model); err != nil {
		fmt.Println("error: model not found:", *model)
		os.Exit(1)
	}
	fmt.Println("fake-llama-server: loading", *model)
	start := time.Now()
	http.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		if time.Since(start) < 2*time.Second {
			w.WriteHeader(503)
			fmt.Fprint(w, `{"status":"loading model"}`)
			return
		}
		fmt.Fprint(w, `{"status":"ok"}`)
	})
	http.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		if *key != "" && r.Header.Get("Authorization") != "Bearer "+*key {
			w.WriteHeader(401)
			fmt.Fprint(w, `{"error":{"message":"Invalid API Key"}}`)
			return
		}
		var req struct {
			Messages []struct{ Role, Content string } `json:"messages"`
			Stream   bool                             `json:"stream"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		last := ""
		if n := len(req.Messages); n > 0 {
			last = req.Messages[n-1].Content
		}
		if !req.Stream {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": "hello (from fake-llama-server)"}}}})
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fl := w.(http.Flusher)
		send := func(v any) { b, _ := json.Marshal(v); fmt.Fprintf(w, "data: %s\n\n", b); fl.Flush() }
		think := []string{"The user", " said something.", " I'll answer."}
		for _, t := range think {
			send(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"reasoning_content": t}}}})
			time.Sleep(60 * time.Millisecond)
		}
		reply := fmt.Sprintf("You said: **%s**\n\nHere is some code:\n\n```python\nprint(\"offline!\")\n```\n\n- runs locally\n- %d messages in context", last, len(req.Messages))
		for _, tok := range strings.SplitAfter(reply, " ") {
			send(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": tok}}}})
			time.Sleep(40 * time.Millisecond)
		}
		send(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{}, "finish_reason": "stop"}}, "timings": map[string]any{"predicted_per_second": 24.5, "predicted_n": 31}})
		fmt.Fprint(w, "data: [DONE]\n\n")
		fl.Flush()
	})
	fmt.Println("server listening on", *host, *port)
	if err := http.ListenAndServe(fmt.Sprintf("%s:%d", *host, *port), nil); err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
}
