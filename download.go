package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type DLFile struct {
	URL    string `json:"-"`
	Dest   string `json:"-"`
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"-"`
}

type Job struct {
	ID       string    `json:"id"`
	Kind     string    `json:"kind"` // model | engine
	Title    string    `json:"title"`
	Repo     string    `json:"repo,omitempty"`
	Variant  string    `json:"variant,omitempty"`
	Files    []DLFile  `json:"files"`
	Total    int64     `json:"total"`
	Done     int64     `json:"done"`
	Status   string    `json:"status"` // queued downloading verifying installing done error canceled
	Error    string    `json:"error,omitempty"`
	Speed    float64   `json:"speed"`
	Current  string    `json:"current"`
	Created  time.Time `json:"created"`
	Verified bool      `json:"verified"`

	done   *atomic.Int64
	ctx    context.Context
	cancel context.CancelFunc
	after  func(*Job) error
}

type Downloader struct {
	app  *App
	mu   sync.Mutex
	jobs []*Job
	sem  chan struct{}
	seq  int
	http *http.Client
}

func NewDownloader(a *App) *Downloader {
	return &Downloader{app: a, sem: make(chan struct{}, a.Config().MaxParallel),
		http: &http.Client{Timeout: 0, Transport: &http.Transport{Proxy: http.ProxyFromEnvironment,
			ResponseHeaderTimeout: 60 * time.Second, IdleConnTimeout: 90 * time.Second}}}
}

var allowedHosts = []string{"huggingface.co", ".huggingface.co", ".hf.co", "github.com", ".githubusercontent.com"}

// checkURL keeps downloads (and redirects) on Hugging Face / GitHub infrastructure only.
func checkURL(u *url.URL) error {
	if u.Scheme != "https" {
		return errors.New("only https downloads are allowed")
	}
	h := strings.ToLower(u.Hostname())
	for _, a := range allowedHosts {
		if h == strings.TrimPrefix(a, ".") || (strings.HasPrefix(a, ".") && strings.HasSuffix(h, a)) {
			return nil
		}
	}
	return fmt.Errorf("download host %s is not allowed", h)
}

func (d *Downloader) Enqueue(j *Job) *Job {
	d.mu.Lock()
	d.seq++
	j.ID = fmt.Sprintf("j%d", d.seq)
	j.done = new(atomic.Int64)
	j.Status = "queued"
	j.Created = time.Now()
	for _, f := range j.Files {
		j.Total += f.Size
	}
	j.ctx, j.cancel = context.WithCancel(context.Background())
	d.jobs = append(d.jobs, j)
	d.mu.Unlock()
	go d.run(j)
	return j
}

func (d *Downloader) set(j *Job, fn func()) {
	d.mu.Lock()
	fn()
	d.mu.Unlock()
}

func (d *Downloader) run(j *Job) {
	select {
	case d.sem <- struct{}{}:
	case <-j.ctx.Done():
		d.set(j, func() { j.Status = "canceled" })
		return
	}
	defer func() { <-d.sem }()
	d.set(j, func() { j.Status = "downloading" })
	verified := true
	for _, f := range j.Files {
		d.set(j, func() { j.Current = f.Name })
		v, err := d.fetch(j, f)
		if err != nil {
			d.set(j, func() {
				if j.ctx.Err() != nil {
					j.Status = "canceled"
				} else {
					j.Status, j.Error = "error", err.Error()
				}
			})
			if j.ctx.Err() != nil {
				for _, f := range j.Files {
					_ = os.Remove(f.Dest + ".part")
				}
			}
			return
		}
		verified = verified && v
	}
	d.set(j, func() { j.Verified = verified })
	if j.after != nil {
		d.set(j, func() { j.Status = "installing" })
		if err := j.after(j); err != nil {
			d.set(j, func() { j.Status, j.Error = "error", err.Error() })
			return
		}
	}
	d.set(j, func() { j.Status, j.Current = "done", "" })
}

// fetch downloads one file with resume support and SHA-256 verification.
func (d *Downloader) fetch(j *Job, f DLFile) (verified bool, err error) {
	if st, err := os.Stat(f.Dest); err == nil && f.Size > 0 && st.Size() == f.Size {
		j.done.Add(f.Size)
		return f.SHA256 != "", nil // already present (verified when it was downloaded)
	}
	if err := os.MkdirAll(filepath.Dir(f.Dest), 0o755); err != nil {
		return false, err
	}
	part := f.Dest + ".part"
	start := j.done.Load()
	var lastErr error
	for attempt := 0; attempt < 6; attempt++ {
		if attempt > 0 {
			select {
			case <-time.After(time.Duration(attempt*attempt) * time.Second):
			case <-j.ctx.Done():
				return false, j.ctx.Err()
			}
		}
		j.done.Store(start)
		lastErr = d.fetchOnce(j, f, part)
		if lastErr == nil {
			break
		}
		if j.ctx.Err() != nil || errors.Is(lastErr, errChecksum) || errors.Is(lastErr, errPermanent) {
			return false, lastErr
		}
	}
	if lastErr != nil {
		return false, lastErr
	}
	if err := os.Rename(part, f.Dest); err != nil {
		return false, err
	}
	return f.SHA256 != "", nil
}

var (
	errChecksum  = errors.New("checksum mismatch — file was corrupted in transfer and has been removed; try again")
	errPermanent = errors.New("permanent")
)

type countWriter struct{ j *Job }

func (c countWriter) Write(p []byte) (int, error) { c.j.done.Add(int64(len(p))); return len(p), nil }

func (d *Downloader) fetchOnce(j *Job, f DLFile, part string) error {
	h := sha256.New()
	var offset int64
	if st, err := os.Stat(part); err == nil && (f.Size == 0 || st.Size() <= f.Size) {
		offset = st.Size()
	}
	if offset > 0 { // re-hash what we already have so the final checksum covers the whole file
		pf, err := os.Open(part)
		if err != nil {
			return err
		}
		_, err = io.Copy(io.MultiWriter(h, countWriter{j}), pf)
		pf.Close()
		if err != nil {
			return err
		}
	}
	if f.Size > 0 && offset == f.Size {
		return d.verify(f, h, part)
	}

	req, _ := http.NewRequestWithContext(j.ctx, http.MethodGet, f.URL, nil)
	req.Header.Set("User-Agent", "AirGap-LLM/"+version)
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	client := *d.http
	client.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if len(via) > 10 {
			return errors.New("too many redirects")
		}
		return checkURL(r.URL)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	flags := os.O_CREATE | os.O_WRONLY
	switch resp.StatusCode {
	case http.StatusPartialContent:
		flags |= os.O_APPEND
	case http.StatusOK:
		flags |= os.O_TRUNC
		h.Reset()
		j.done.Add(-offset)
		offset = 0
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("%w: access denied (%d) — the model may be gated and need a Hugging Face login", errPermanent, resp.StatusCode)
	case http.StatusNotFound:
		return fmt.Errorf("%w: file not found (404)", errPermanent)
	default:
		return fmt.Errorf("server returned %s", resp.Status)
	}
	out, err := os.OpenFile(part, flags, 0o644)
	if err != nil {
		return err
	}
	buf := make([]byte, 1<<20)
	_, err = io.CopyBuffer(io.MultiWriter(out, h, countWriter{j}), resp.Body, buf)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return d.verify(f, h, part)
}

func (d *Downloader) verify(f DLFile, h interface{ Sum([]byte) []byte }, part string) error {
	if f.Size > 0 {
		if st, err := os.Stat(part); err != nil || st.Size() != f.Size {
			return errors.New("incomplete download")
		}
	}
	if f.SHA256 != "" && !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), f.SHA256) {
		_ = os.Remove(part)
		return errChecksum
	}
	return nil
}

func (d *Downloader) Snapshot() []Job {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]Job, 0, len(d.jobs))
	for _, j := range d.jobs {
		c := Job{ID: j.ID, Kind: j.Kind, Title: j.Title, Repo: j.Repo, Variant: j.Variant, Files: j.Files,
			Total: j.Total, Status: j.Status, Error: j.Error, Current: j.Current, Created: j.Created, Verified: j.Verified}
		c.Done = j.done.Load()
		if c.Done > c.Total && c.Total > 0 {
			c.Done = c.Total
		}
		out = append(out, c)
	}
	return out
}

// pendingBytes is space still to be written by unfinished jobs.
func (d *Downloader) pendingBytes() int64 {
	var n int64
	for _, j := range d.Snapshot() {
		if j.Status == "queued" || j.Status == "downloading" {
			n += j.Total - j.Done
		}
	}
	return n
}

func (d *Downloader) Cancel(id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, j := range d.jobs {
		if j.ID == id {
			j.cancel()
			return true
		}
	}
	return false
}

func (d *Downloader) CancelAll() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, j := range d.jobs {
		j.cancel()
	}
}

func (d *Downloader) Clear() {
	d.mu.Lock()
	defer d.mu.Unlock()
	keep := d.jobs[:0]
	for _, j := range d.jobs {
		if j.Status == "queued" || j.Status == "downloading" || j.Status == "installing" {
			keep = append(keep, j)
		}
	}
	d.jobs = keep
}

// ------------------------------------------------------------------ speed sampling

type speedSample struct {
	at   time.Time
	done int64
}

var (
	speedMu   sync.Mutex
	speedPrev = map[string]speedSample{}
)

func withSpeeds(jobs []Job) []Job {
	speedMu.Lock()
	defer speedMu.Unlock()
	now := time.Now()
	for i := range jobs {
		j := &jobs[i]
		if p, ok := speedPrev[j.ID]; ok && now.Sub(p.at) > 200*time.Millisecond && j.Status == "downloading" {
			j.Speed = float64(j.Done-p.done) / now.Sub(p.at).Seconds()
			if j.Speed < 0 {
				j.Speed = 0
			}
		}
		if p, ok := speedPrev[j.ID]; !ok || now.Sub(p.at) > 900*time.Millisecond {
			speedPrev[j.ID] = speedSample{now, j.Done}
		}
	}
	return jobs
}

// ------------------------------------------------------------------ HTTP

var safeFileRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*\.gguf$`)

func (a *App) hDownloads(w http.ResponseWriter, r *http.Request) {
	jobs := withSpeeds(a.dl.Snapshot())
	sort.Slice(jobs, func(i, k int) bool { return jobs[i].Created.After(jobs[k].Created) })
	writeJSON(w, jobs)
}

func (a *App) hStartDownloads(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Items []struct {
			Repo    string `json:"repo"`
			Variant string `json:"variant"`
		} `json:"items"`
	}
	if err := readJSON(r, &req); err != nil || len(req.Items) == 0 || len(req.Items) > 50 {
		writeErr(w, 400, errors.New("send 1–50 items of {repo, variant}"))
		return
	}
	sys := a.systemInfo()
	fat := strings.Contains(strings.ToUpper(sys.Drive.FS), "FAT32")
	reserved := a.dl.pendingBytes()
	var started []string
	var problems []string
	for _, it := range req.Items {
		info, tree, err := a.hf.Detail(r.Context(), it.Repo)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", it.Repo, err))
			continue
		}
		variants, _ := buildVariants(tree)
		var v *Variant
		for i := range variants {
			if variants[i].Name == it.Variant {
				v = &variants[i]
			}
		}
		if v == nil {
			problems = append(problems, fmt.Sprintf("%s: variant %s not found", it.Repo, it.Variant))
			continue
		}
		if a.alreadyQueued(it.Repo, v.Name) {
			problems = append(problems, fmt.Sprintf("%s is already downloading", v.Name))
			continue
		}
		if fat {
			for _, f := range v.Files {
				if f.Size >= 4*gib {
					problems = append(problems, fmt.Sprintf("%s: file over 4 GB cannot be stored on FAT32 — reformat the stick as exFAT", v.Name))
					v = nil
					break
				}
			}
			if v == nil {
				continue
			}
		}
		if sys.Drive.Free > 0 && uint64(reserved+v.Size+(256<<20)) > sys.Drive.Free {
			problems = append(problems, fmt.Sprintf("%s: not enough free space (needs %.1f GB, %.1f GB free after queued downloads)",
				v.Name, gb(v.Size), gb(int64(sys.Drive.Free)-reserved)))
			continue
		}
		reserved += v.Size
		dir := a.repoDir(it.Repo)
		job := &Job{Kind: "model", Title: v.Name, Repo: it.Repo, Variant: v.Name}
		for _, f := range v.Files {
			base := path.Base(f.Path)
			if !safeFileRe.MatchString(base) {
				problems = append(problems, fmt.Sprintf("%s: unsafe file name %q", it.Repo, base))
				job = nil
				break
			}
			segs := strings.Split(f.Path, "/")
			for i := range segs {
				segs[i] = url.PathEscape(segs[i])
			}
			job.Files = append(job.Files, DLFile{
				URL:  fmt.Sprintf("%s/%s/resolve/main/%s", hfBase, it.Repo, strings.Join(segs, "/")),
				Dest: filepath.Join(dir, base), Name: base, Size: f.Size, SHA256: f.SHA256,
			})
		}
		if job == nil {
			continue
		}
		meta := variantMeta{Quant: v.Quant, Files: v.Files}
		pt, pa, moe := guessParams(path.Base(info.ID))
		meta.ParamsB, meta.ActiveB, meta.MoE = pt, pa, moe || hasTag(info.Tags, "moe")
		if info.GGUF != nil {
			meta.Arch = info.GGUF.Architecture
			if info.GGUF.Total > 0 {
				meta.ParamsB = float64(info.GGUF.Total) / 1e9
			}
		}
		repo, vname := it.Repo, v.Name
		job.after = func(j *Job) error {
			meta.Verified = j.Verified
			meta.Downloaded = time.Now()
			return a.updateMeta(repo, func(m *repoMeta) { m.Variants[vname] = meta })
		}
		a.dl.Enqueue(job)
		started = append(started, v.Name)
	}
	writeJSON(w, map[string]any{"started": started, "problems": problems})
}

func (a *App) alreadyQueued(repo, variant string) bool {
	for _, j := range a.dl.Snapshot() {
		if j.Repo == repo && j.Variant == variant && (j.Status == "queued" || j.Status == "downloading" || j.Status == "installing") {
			return true
		}
	}
	return false
}

func (a *App) hCancelDownload(w http.ResponseWriter, r *http.Request) {
	if !a.dl.Cancel(r.PathValue("id")) {
		writeErr(w, 404, errors.New("no such download"))
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (a *App) hClearDownloads(w http.ResponseWriter, r *http.Request) {
	a.dl.Clear()
	writeJSON(w, map[string]bool{"ok": true})
}
