package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Unfinished model downloads are written to data/downloads.json so that closing the app,
// a crash or pulling the stick does not lose them: on the next start they appear as
// "paused" with a Resume button, and partial files continue where they stopped.
// Paths are stored relative to the data folder because the stick's drive letter changes.

type savedFile struct {
	URL    string `json:"url"`
	Rel    string `json:"rel"`
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type savedJob struct {
	Repo    string      `json:"repo"`
	Variant string      `json:"variant"`
	Title   string      `json:"title"`
	Files   []savedFile `json:"files"`
	Meta    variantMeta `json:"meta"`
	Created time.Time   `json:"created"`
}

func (d *Downloader) queuePath() string { return filepath.Join(d.app.Data, "downloads.json") }

func (d *Downloader) persist() {
	d.mu.Lock()
	var list []*savedJob
	for _, j := range d.jobs {
		if j.saved == nil {
			continue
		}
		switch j.Status {
		case "queued", "downloading", "paused", "error":
			j.saved.Created = j.Created
			list = append(list, j.saved)
		}
	}
	d.mu.Unlock()
	if len(list) == 0 {
		_ = os.Remove(d.queuePath())
		return
	}
	raw, _ := json.MarshalIndent(list, "", "  ")
	tmp := d.queuePath() + ".tmp"
	if os.WriteFile(tmp, raw, 0o644) == nil {
		_ = os.Rename(tmp, d.queuePath())
	}
}

// loadSaved restores unfinished downloads as paused jobs.
func (d *Downloader) loadSaved() {
	raw, err := os.ReadFile(d.queuePath())
	if err != nil {
		return
	}
	var list []*savedJob
	if json.Unmarshal(raw, &list) != nil {
		return
	}
	for _, sj := range list {
		j, err := d.app.jobFromSaved(sj)
		if err != nil {
			continue
		}
		j.Created = sj.Created
		d.add(j, false)
	}
}

func (a *App) jobFromSaved(sj *savedJob) (*Job, error) {
	if !repoRe.MatchString(sj.Repo) || len(sj.Files) == 0 {
		return nil, errors.New("invalid saved download")
	}
	job := &Job{Kind: "model", Title: sj.Title, Repo: sj.Repo, Variant: sj.Variant, saved: sj}
	for _, f := range sj.Files {
		u, err := url.Parse(f.URL)
		if err != nil || checkURL(u) != nil || !safeFileRe.MatchString(f.Name) ||
			strings.Contains(f.Rel, "..") || !strings.HasPrefix(f.Rel, "models/") || filepath.Base(filepath.FromSlash(f.Rel)) != f.Name {
			return nil, fmt.Errorf("%s: invalid saved file entry", sj.Repo)
		}
		job.Files = append(job.Files, DLFile{URL: f.URL, Dest: filepath.Join(a.Data, filepath.FromSlash(f.Rel)), Name: f.Name, Size: f.Size, SHA256: f.SHA256})
	}
	repo, vname := sj.Repo, sj.Variant
	job.after = func(j *Job) error {
		meta := sj.Meta
		meta.Verified = j.Verified
		meta.Downloaded = time.Now()
		return a.updateMeta(repo, func(m *repoMeta) { m.Variants[vname] = meta })
	}
	return job, nil
}
