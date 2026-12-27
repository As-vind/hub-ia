package hub

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"hub-ia/internal/hw"
)

// Job est un téléchargement. Il est écrit sur le disque : il reprend où il en était
// après une coupure, une pause ou un redémarrage.
type Job struct {
	ID     string `json:"id"`
	Repo   string `json:"repo"`
	Rev    string `json:"rev"`
	Name   string `json:"name"`
	Files  []File `json:"files"`
	Dest   string `json:"dest"` // dossier final
	Total  int64  `json:"total"`
	Done   int64  `json:"done"`
	Speed  int64  `json:"speed"`  // octets par seconde
	Status string `json:"status"` // "running", "paused", "error", "done"
	Error  string `json:"error,omitempty"`
}

type Downloads struct {
	Hub    *Client
	Models string // dossier des modèles
	Old    string // dossier de la version 1 : ses téléchargements en plan y reprennent
	OnDone func()

	mu   sync.Mutex
	jobs map[string]*job
}

type job struct {
	Job
	cancel context.CancelFunc
	idle   chan struct{} // fermé quand plus rien n'écrit
}

func (d *Downloads) root() string { return filepath.Join(d.Models, ".downloads") }

// dir est le dossier de travail d'un téléchargement.
func (d *Downloads) dir(id string) string {
	p := filepath.Join(d.root(), id)
	if d.Old != "" {
		if _, err := os.Stat(p); err != nil {
			if o := filepath.Join(d.Old, ".downloads", id); exists(filepath.Join(o, "job.json")) {
				return o
			}
		}
	}
	return p
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// Start relit les téléchargements laissés en plan et les relance, sauf ceux en pause.
func (d *Downloads) Start() {
	d.jobs = map[string]*job{}
	files, _ := filepath.Glob(filepath.Join(d.root(), "*", "job.json"))
	if d.Old != "" {
		more, _ := filepath.Glob(filepath.Join(d.Old, ".downloads", "*", "job.json"))
		files = append(more, files...) // le même nom des deux côtés : le nouveau dossier l'emporte
	}
	for _, f := range files {
		j := &job{}
		b, _ := os.ReadFile(f)
		if json.Unmarshal(b, &j.Job) != nil || j.ID != filepath.Base(filepath.Dir(f)) {
			continue
		}
		d.jobs[j.ID] = j
	}
	for _, j := range d.jobs {
		if j.Status == "running" {
			d.launch(j)
		}
	}
}

func (d *Downloads) List() []Job {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := []Job{}
	for _, j := range d.jobs {
		out = append(out, j.Job)
	}
	slices.SortFunc(out, func(a, b Job) int { return strings.Compare(a.ID, b.ID) })
	return out
}

var unsafe = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

// Add lance un téléchargement vers dest (un sous-dossier du dossier des modèles par défaut).
func (d *Downloads) Add(repo, rev, name, dest string, files []File) (string, error) {
	if len(files) == 0 {
		return "", errors.New("rien à télécharger")
	}
	name = strings.Trim(unsafe.ReplaceAllString(name, "-"), "-.")
	j := &job{Job: Job{ID: name, Repo: repo, Rev: rev, Name: name, Files: files, Dest: dest, Status: "running"}}
	if dest == "" {
		j.Dest = filepath.Join(d.Models, name)
	}
	seen := map[string]bool{}
	for _, f := range files {
		if !safePath(f.Path) || f.Size < 0 || seen[strings.ToLower(path.Base(f.Path))] {
			return "", fmt.Errorf("nom de fichier refusé : %s", f.Path)
		}
		seen[strings.ToLower(path.Base(f.Path))] = true
		j.Total += f.Size
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if o := d.jobs[j.ID]; o != nil && o.Status != "done" {
		return "", errors.New("ce téléchargement existe déjà")
	}
	if free := hw.FreeSpace(d.Models); free > 0 && uint64(j.Total)+2e9 > free {
		return "", fmt.Errorf("pas assez de place : il faut %.1f Go, il en reste %.1f sur ce disque", float64(j.Total)/1e9, float64(free)/1e9)
	}
	if err := d.save(j); err != nil {
		return "", err
	}
	d.jobs[j.ID] = j
	d.launch(j)
	return j.ID, nil
}

// launch suppose d.mu tenu, ou Start.
func (d *Downloads) launch(j *job) {
	ctx, cancel := context.WithCancel(context.Background())
	j.cancel, j.idle, j.Status, j.Error = cancel, make(chan struct{}), "running", ""
	go d.run(ctx, j, j.idle)
}

func (d *Downloads) Pause(id string) error {
	d.mu.Lock()
	j := d.jobs[id]
	if j == nil || j.Status != "running" {
		d.mu.Unlock()
		return errors.New("aucun téléchargement en cours à ce nom")
	}
	j.Status, j.Speed = "paused", 0
	d.save(j)
	j.cancel()
	idle := j.idle
	d.mu.Unlock()
	<-idle
	return nil
}

func (d *Downloads) Resume(id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	j := d.jobs[id]
	if j == nil || j.Status == "running" || j.Status == "done" {
		return errors.New("rien à reprendre")
	}
	d.launch(j)
	return d.save(j)
}

// Remove oublie un téléchargement et efface sa partie incomplète.
func (d *Downloads) Remove(id string) error {
	d.Pause(id)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.jobs[id] == nil {
		return errors.New("téléchargement introuvable")
	}
	delete(d.jobs, id)
	return os.RemoveAll(d.dir(id))
}

func (d *Downloads) save(j *job) error {
	dir := d.dir(j.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(j.Job, "", " ")
	p := filepath.Join(dir, "job.json")
	if err := os.WriteFile(p+".tmp", b, 0o644); err != nil {
		return err
	}
	return os.Rename(p+".tmp", p)
}

func (d *Downloads) run(ctx context.Context, j *job, idle chan struct{}) {
	defer close(idle)
	dir := d.dir(j.ID)
	var got progress
	for _, f := range j.Files {
		name := filepath.Join(dir, path.Base(f.Path))
		if st, err := os.Stat(name); err == nil {
			got.add(st.Size())
		} else if st, err := os.Stat(name + ".part"); err == nil {
			got.add(st.Size())
		}
	}
	tick := make(chan struct{})
	go func() { // débit affiché, lissé sur quelques secondes
		t := time.NewTicker(time.Second)
		defer t.Stop()
		prev, rate := got.get(), 0.0
		for {
			d.mu.Lock()
			j.Done = got.get()
			j.Speed = int64(rate)
			d.mu.Unlock()
			select {
			case <-tick:
				return
			case <-t.C:
			}
			now := got.get()
			rate = rate*0.7 + float64(max(0, now-prev))*0.3
			prev = now
		}
	}()

	sem := make(chan struct{}, 3)
	errs := make([]error, len(j.Files))
	var wg sync.WaitGroup
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	for i, f := range j.Files {
		wg.Go(func() {
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()
			if errs[i] = d.file(ctx, j, f, filepath.Join(dir, path.Base(f.Path)), &got); errs[i] != nil && ctx.Err() == nil {
				stop() // une erreur définitive : inutile de charger des Go de plus
			}
		})
	}
	wg.Wait()
	close(tick)

	var err error
	for _, e := range errs {
		if e != nil && !errors.Is(e, context.Canceled) {
			err = e
			break
		}
	}
	d.mu.Lock()
	paused := j.Status != "running"
	d.mu.Unlock()
	if paused {
		return
	}
	if err == nil && ctx.Err() == nil {
		err = install(dir, j.Dest, j.Files)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	j.Done, j.Speed = got.get(), 0
	if err != nil {
		j.Status, j.Error = "error", err.Error()
		slog.Warn("téléchargement arrêté", "modèle", j.Name, "err", err)
		d.save(j)
		return
	}
	j.Status = "done"
	slog.Info("téléchargement terminé", "modèle", j.Name)
	if d.OnDone != nil {
		go d.OnDone()
	}
}

// install déplace les fichiers vérifiés dans le dossier du modèle : un simple
// renommage, sur le même disque.
func install(dir, dest string, files []File) error {
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	for _, f := range files {
		n := path.Base(f.Path)
		if err := os.Rename(filepath.Join(dir, n), filepath.Join(dest, n)); err != nil {
			return err
		}
	}
	return os.RemoveAll(dir)
}

type progress struct {
	mu sync.Mutex
	n  int64
}

func (p *progress) add(n int64) { p.mu.Lock(); p.n += n; p.mu.Unlock() }
func (p *progress) get() int64  { p.mu.Lock(); defer p.mu.Unlock(); return p.n }

var errCorrupt = errors.New("contenu différent de celui annoncé")

// file télécharge un fichier en réessayant sans fin tant que la panne est passagère.
func (d *Downloads) file(ctx context.Context, j *job, f File, name string, got *progress) error {
	if st, err := os.Stat(name); err == nil && st.Size() == f.Size {
		return nil // vérifié avant d'être renommé
	}
	corrupt := false
	for wait := time.Second; ; wait = min(wait*2, time.Minute) {
		n, err := d.try(ctx, j, f, name, got)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var se *StatusError
		var pe *os.PathError
		switch {
		case errors.Is(err, errCorrupt):
			if corrupt {
				return fmt.Errorf("%s : %w, deux fois de suite", f.Path, err)
			}
			corrupt = true
		case errors.As(err, &se) && se.Code < 500 && se.Code != 429 && se.Code != 408 && se.Code != 416, errors.As(err, &pe):
			return fmt.Errorf("%s : %w", f.Path, err)
		}
		if n > 1<<20 {
			wait = time.Second // ça avançait : la connexion a juste été coupée
		}
		slog.Info("téléchargement interrompu, nouvelle tentative", "fichier", f.Path, "err", err, "dans", wait)
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (d *Downloads) try(ctx context.Context, j *job, f File, name string, got *progress) (n int64, err error) {
	out, err := os.OpenFile(name+".part", os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return 0, err
	}
	defer out.Close()
	sum := sha256.New()
	have, err := io.Copy(sum, &ctxReader{ctx, out}) // relit ce qui est déjà là, pour l'empreinte
	if err != nil {
		return 0, err
	}
	reset := func() error {
		got.add(-have)
		have = 0
		sum.Reset()
		if err := out.Truncate(0); err != nil {
			return err
		}
		_, err := out.Seek(0, io.SeekStart)
		return err
	}
	if have > f.Size {
		if err := reset(); err != nil {
			return 0, err
		}
	}
	if have < f.Size {
		r, err := d.Hub.get(ctx, d.Hub.fileURL(j.Repo, j.Rev, f.Path), have, 0)
		if err != nil {
			return 0, err
		}
		defer r.Body.Close()
		if have > 0 && r.StatusCode != 206 { // le serveur ignore la reprise
			if err := reset(); err != nil {
				return 0, err
			}
		}
		// Coupe une connexion muette ; un simple délai global tuerait un gros fichier lent.
		w := &stall{r: r.Body, t: time.AfterFunc(time.Minute, func() { r.Body.Close() })}
		defer w.t.Stop()
		n, err = copyCount(io.MultiWriter(out, sum), io.LimitReader(w, f.Size-have), got)
		if err != nil {
			return n, err
		}
		if have+n != f.Size {
			return n, io.ErrUnexpectedEOF
		}
	}
	if f.SHA256 != "" && hex.EncodeToString(sum.Sum(nil)) != f.SHA256 {
		have += n
		if err := reset(); err != nil {
			return 0, err
		}
		return 0, errCorrupt
	}
	if err := out.Close(); err != nil {
		return n, err
	}
	return n, os.Rename(name+".part", name)
}

type stall struct {
	r io.Reader
	t *time.Timer
}

func (s *stall) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	s.t.Reset(time.Minute)
	return n, err
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c *ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

func copyCount(w io.Writer, r io.Reader, got *progress) (total int64, err error) {
	b := make([]byte, 1<<20)
	for {
		n, e := r.Read(b)
		if n > 0 {
			if _, err := w.Write(b[:n]); err != nil {
				return total, err
			}
			total += int64(n)
			got.add(int64(n))
		}
		if e == io.EOF {
			return total, nil
		}
		if e != nil {
			return total, e
		}
	}
}
