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
	Status   string    `json:"status"` // queued downloading installing done error canceled paused
	Error    string    `json:"error,omitempty"`
	Speed    float64   `json:"speed"`
	Current  string    `json:"current"`
	Created  time.Time `json:"created"`
	Verified bool      `json:"verified"`

	done      *atomic.Int64
	Resumable bool `json:"resumable"`

	ctx    context.Context
	cancel context.CancelFunc
	after  func(*Job) error
	saved  *savedJob // model downloads are remembered on the stick so they survive a restart
}

type Downloader struct {
	app      *App
	stopping bool // app is quitting: running downloads become "paused", not canceled
	mu       sync.Mutex
	jobs     []*Job
	sem      chan struct{}
	seq      int
	http     *http.Client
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

func (d *Downloader) Enqueue(j *Job) *Job { return d.add(j, true) }

func (d *Downloader) add(j *Job, start bool) *Job {
	d.mu.Lock()
	d.seq++
	j.ID = fmt.Sprintf("j%d", d.seq)
	j.done = new(atomic.Int64)
	j.Status = "queued"
	if !start {
		j.Status = "paused"
		j.done.Store(bytesOnDisk(j.Files))
	}
	if j.Created.IsZero() {
		j.Created = time.Now()
	}
	for _, f := range j.Files {
		j.Total += f.Size
	}
	j.ctx, j.cancel = context.WithCancel(context.Background())
	d.jobs = append(d.jobs, j)
	d.mu.Unlock()
	d.persist()
	if start {
		go d.run(j)
	}
	return j
}

// bytesOnDisk counts finished files and partial downloads, to show progress of paused jobs.
func bytesOnDisk(files []DLFile) int64 {
	var n int64
	for _, f := range files {
		if st, err := os.Stat(f.Dest); err == nil {
			n += st.Size()
		} else if st, err := os.Stat(f.Dest + ".part"); err == nil {
			n += st.Size()
		}
	}
	return n
}

// Resume restarts a paused or failed download; finished files are skipped and partial ones continue.
func (d *Downloader) Resume(id string) error {
	d.mu.Lock()
	var j *Job
	for _, x := range d.jobs {
		if x.ID == id {
			j = x
		}
	}
	if j == nil {
		d.mu.Unlock()
		return errors.New("no such download")
	}
	if j.Status != "paused" && j.Status != "error" {
		d.mu.Unlock()
		return errors.New("this download is not paused or failed")
	}
	j.Status, j.Error = "queued", ""
	j.done.Store(0)
	j.ctx, j.cancel = context.WithCancel(context.Background())
	d.mu.Unlock()
	d.persist()
	go d.run(j)
	return nil
}

func (d *Downloader) set(j *Job, fn func()) {
	d.mu.Lock()
	fn()
	d.mu.Unlock()
}

func (d *Downloader) run(j *Job) {
	defer d.persist()
	select {
	case d.sem <- struct{}{}:
	case <-j.ctx.Done():
		d.set(j, func() {
			if d.stopping {
				j.Status = "paused"
			} else {
				j.Status = "canceled"
			}
		})
		return
	}
	defer func() { <-d.sem }()
	d.set(j, func() { j.Status = "downloading" })
	verified := true
	for _, f := range j.Files {
		d.set(j, func() { j.Current = f.Name })
		v, err := d.fetch(j, f)
		if err != nil {
			stopping := false
			d.set(j, func() {
				stopping = d.stopping
				switch {
				case j.ctx.Err() != nil && stopping:
					j.Status = "paused"
				case j.ctx.Err() != nil:
					j.Status = "canceled"
				default:
					j.Status, j.Error = "error", err.Error()
				}
			})
			if j.ctx.Err() != nil && !stopping {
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
			Total: j.Total, Status: j.Status, Error: j.Error, Current: j.Current, Created: j.Created, Verified: j.Verified,
			Resumable: j.Status == "paused" || j.Status == "error"}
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
		if j.Status == "queued" || j.Status == "downloading" || j.Status == "paused" {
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
			if j.Status == "paused" || j.Status == "error" { // not running: clean up here
				j.Status = "canceled"
				for _, f := range j.Files {
					_ = os.Remove(f.Dest + ".part")
				}
				go d.persist()
			}
			return true
		}
	}
	return false
}

// PauseAll is used on quit: unfinished downloads are saved as paused (partial files kept)
// so they can be resumed next time, then the transfers are stopped.
func (d *Downloader) PauseAll() {
	d.mu.Lock()
	d.stopping = true
	for _, j := range d.jobs {
		if j.Status == "queued" || j.Status == "downloading" {
			j.Status = "paused"
		}
	}
	d.mu.Unlock()
	d.persist()
	d.mu.Lock()
	for _, j := range d.jobs {
		j.cancel()
	}
	d.mu.Unlock()
}

func (d *Downloader) Clear() {
	d.mu.Lock()
	defer d.mu.Unlock()
	keep := d.jobs[:0]
	for _, j := range d.jobs {
		if j.Status == "queued" || j.Status == "downloading" || j.Status == "installing" || j.Status == "paused" {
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
			problems = append(problems, fmt.Sprintf("%s is already in Downloads (resume it there)", v.Name))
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
		sj := &savedJob{Repo: it.Repo, Variant: v.Name, Title: v.Name}
		for _, f := range v.Files {
			base := path.Base(f.Path)
			if !safeFileRe.MatchString(base) {
				problems = append(problems, fmt.Sprintf("%s: unsafe file name %q", it.Repo, base))
				sj = nil
				break
			}
			segs := strings.Split(f.Path, "/")
			for i := range segs {
				segs[i] = url.PathEscape(segs[i])
			}
			sj.Files = append(sj.Files, savedFile{
				URL: fmt.Sprintf("%s/%s/resolve/main/%s", hfBase, it.Repo, strings.Join(segs, "/")),
				Rel: "models/" + repoDirName(it.Repo) + "/" + base, Name: base, Size: f.Size, SHA256: f.SHA256,
			})
		}
		if sj == nil {
			continue
		}
		sj.Meta = variantMeta{Quant: v.Quant, Files: v.Files}
		pt, pa, moe := guessParams(path.Base(info.ID))
		sj.Meta.ParamsB, sj.Meta.ActiveB, sj.Meta.MoE = pt, pa, moe || hasTag(info.Tags, "moe")
		if info.GGUF != nil {
			sj.Meta.Arch = info.GGUF.Architecture
			if info.GGUF.Total > 0 {
				sj.Meta.ParamsB = float64(info.GGUF.Total) / 1e9
			}
		}
		job, err := a.jobFromSaved(sj)
		if err != nil {
			problems = append(problems, err.Error())
			continue
		}
		a.dl.Enqueue(job)
		started = append(started, v.Name)
	}
	writeJSON(w, map[string]any{"started": started, "problems": problems})
}

func (a *App) alreadyQueued(repo, variant string) bool {
	for _, j := range a.dl.Snapshot() {
		if j.Repo == repo && j.Variant == variant && (j.Status == "queued" || j.Status == "downloading" || j.Status == "installing" || j.Status == "paused" || j.Status == "error") {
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

func (a *App) hResumeDownload(w http.ResponseWriter, r *http.Request) {
	if err := a.dl.Resume(r.PathValue("id")); err != nil {
		writeErr(w, 409, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (a *App) hClearDownloads(w http.ResponseWriter, r *http.Request) {
	a.dl.Clear()
	writeJSON(w, map[string]bool{"ok": true})
}
