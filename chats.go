package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Conversations are saved as JSON on the drive (data/chats), never on the host computer.
type ChatMsg struct {
	Role    string `json:"role"`
	Content string `json:"content"`
	Meta    string `json:"meta,omitempty"`
}

type Chat struct {
	ID      string    `json:"id"`
	Title   string    `json:"title"`
	Model   string    `json:"model"`
	System  string    `json:"system"`
	Updated time.Time `json:"updated"`
	Msgs    []ChatMsg `json:"messages"`
}

var chatIDRe = regexp.MustCompile(`^[a-z0-9]{6,40}$`)

func (a *App) chatPath(id string) (string, error) {
	if !chatIDRe.MatchString(id) {
		return "", errors.New("bad chat id")
	}
	return filepath.Join(a.Data, "chats", id+".json"), nil
}

func (a *App) hListChats(w http.ResponseWriter, r *http.Request) {
	files, _ := filepath.Glob(filepath.Join(a.Data, "chats", "*.json"))
	out := []Chat{}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var c Chat
		if json.Unmarshal(raw, &c) == nil {
			c.Msgs = nil
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Updated.After(out[j].Updated) })
	writeJSON(w, out)
}

func (a *App) hGetChat(w http.ResponseWriter, r *http.Request) {
	p, err := a.chatPath(r.PathValue("id"))
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		writeErr(w, 404, errors.New("chat not found"))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(raw)
}

func (a *App) hPutChat(w http.ResponseWriter, r *http.Request) {
	p, err := a.chatPath(r.PathValue("id"))
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	var c Chat
	if err := readJSON(r, &c); err != nil {
		writeErr(w, 400, err)
		return
	}
	c.ID = r.PathValue("id")
	c.Updated = time.Now()
	if strings.TrimSpace(c.Title) == "" {
		c.Title = "New chat"
	}
	if len(c.Title) > 80 {
		c.Title = c.Title[:80]
	}
	raw, _ := json.MarshalIndent(c, "", "  ")
	if err := os.WriteFile(p, raw, 0o644); err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (a *App) hDeleteChat(w http.ResponseWriter, r *http.Request) {
	p, err := a.chatPath(r.PathValue("id"))
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	_ = os.Remove(p)
	writeJSON(w, map[string]bool{"ok": true})
}
