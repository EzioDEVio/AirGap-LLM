package main

import (
	"context"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"time"
)

// DriveInfo describes the volume AirGap-LLM is running from (normally the USB stick).
type DriveInfo struct {
	Path      string `json:"path"`
	FS        string `json:"fs"` // exFAT, FAT32, NTFS, APFS, ext4 ...
	Total     uint64 `json:"total"`
	Free      uint64 `json:"free"`
	Removable bool   `json:"removable"`
	Label     string `json:"label"`
}

type SystemInfo struct {
	Version  string    `json:"version"`
	OS       string    `json:"os"`
	Arch     string    `json:"arch"`
	Platform string    `json:"platform"`
	CPUs     int       `json:"cpus"`
	RAMTotal uint64    `json:"ram_total"`
	RAMFree  uint64    `json:"ram_free"`
	Drive    DriveInfo `json:"drive"`
	Warnings []string  `json:"warnings"`
	Tips     []string  `json:"tips"`
}

const gib = 1 << 30

func platformKey() string { return runtime.GOOS + "-" + runtime.GOARCH }

func (a *App) systemInfo() SystemInfo {
	total, free := memoryInfo()
	d := driveInfo(a.Root)
	s := SystemInfo{
		Version: version, OS: runtime.GOOS, Arch: runtime.GOARCH, Platform: platformKey(),
		CPUs: runtime.NumCPU(), RAMTotal: total, RAMFree: free, Drive: d,
		Warnings: []string{}, Tips: []string{},
	}
	fsU := strings.ToUpper(d.FS)
	switch {
	case strings.Contains(fsU, "FAT32") || fsU == "VFAT" || fsU == "MSDOS" || fsU == "FAT":
		s.Warnings = append(s.Warnings, "This drive is FAT32: no single file can be larger than 4 GB, which blocks most models. Reformat the stick as exFAT (back up first).")
	case strings.Contains(fsU, "NTFS"):
		s.Tips = append(s.Tips, "NTFS works on Windows, but macOS can only read it (no downloads from a Mac). exFAT is the most portable choice.")
	case fsU == "EXFAT":
		s.Tips = append(s.Tips, "exFAT — the recommended format. Works on Windows, macOS and Linux with large model files.")
	case fsU == "APFS" || fsU == "HFS" || strings.HasPrefix(fsU, "EXT") || fsU == "BTRFS" || fsU == "XFS":
		s.Tips = append(s.Tips, fmt.Sprintf("%s is not readable on Windows. If the stick must move between computers, use exFAT.", d.FS))
	}
	if d.Total > 0 && d.Total < 32*gib {
		s.Warnings = append(s.Warnings, "Drive is smaller than 32 GB — room for only one or two small models. 64 GB+ is recommended; 128–256 GB for several mid-size models.")
	}
	if d.Total > 0 && d.Free < 6*gib {
		s.Warnings = append(s.Warnings, "Less than 6 GB free on the drive.")
	}
	if total > 0 && total < 8*gib {
		s.Warnings = append(s.Warnings, "This computer has under 8 GB of RAM — stick to models of about 4B parameters or smaller.")
	}
	if !d.Removable {
		s.Tips = append(s.Tips, "Running from a fixed drive (or a USB SSD that reports as fixed). That is fine — portable SSDs load models much faster than flash sticks.")
	}
	s.Tips = append(s.Tips, "Use a USB 3.x port (often blue or marked SS). Models load from the stick into RAM once, so a fast drive mainly shortens start-up time.")
	return s
}

func (a *App) hSystem(w http.ResponseWriter, r *http.Request) { writeJSON(w, a.systemInfo()) }

func (a *App) hOnline(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodHead, "https://huggingface.co/api/models?limit=1", nil)
	resp, err := http.DefaultClient.Do(req)
	online := err == nil && resp.StatusCode < 500
	if resp != nil {
		resp.Body.Close()
	}
	writeJSON(w, map[string]bool{"online": online})
}

func (a *App) hGetConfig(w http.ResponseWriter, r *http.Request) { writeJSON(w, a.Config()) }

func (a *App) hPutConfig(w http.ResponseWriter, r *http.Request) {
	var c Config
	if err := readJSON(r, &c); err != nil {
		writeErr(w, 400, err)
		return
	}
	if err := a.SaveConfig(c); err != nil {
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, a.Config())
}

func (a *App) hQuit(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]bool{"ok": true})
	go func() { time.Sleep(300 * time.Millisecond); a.RequestQuit() }()
}
