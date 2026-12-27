// Package pack installe les moteurs CUDA de llama.cpp et de colibrì quand une carte
// NVIDIA est là. Ils pèsent plus de 700 Mo et ne servent à aucune autre carte : le zip de
// Hub-IA contient le moteur Vulkan, qui marche partout, et la suite vient ici, une fois.
package pack

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"hub-ia/internal/hw"
)

// File est une archive officielle, dont la taille et l'empreinte sont fixées ici.
type File struct {
	Name, URL, SHA string
	Size           int64
	Keep           []string // fichiers à en tirer ; vide : tous
}

const (
	llamaURL   = "https://github.com/ggml-org/llama.cpp/releases/download/b13665/"
	colibriURL = "https://github.com/JustVugg/colibri/releases/download/v2.4.0/"
	backend    = "ggml-cuda.dll"
)

// Build est une version CUDA de llama.cpp.
type Build struct {
	Kind    string
	Files   []File // les bibliothèques de NVIDIA d'abord : le moteur ne se charge qu'une fois complet
	Backend int64  // taille de ggml-cuda.dll, qui la distingue d'une autre version
	Libs    []string
}

var builds = map[string]Build{
	"13.5": {Kind: "13.5", Backend: 229860352, Libs: []string{"cudart64_13.dll", "cublas64_13.dll", "cublasLt64_13.dll"}, Files: []File{
		{Name: "cudart-llama-bin-win-cuda-13.5-x64.zip", Size: 426314199, SHA: "c2bf4cc202bfbaaa7a0b75f5082457c3811326947bb216059b72839d844e9cba",
			Keep: []string{"cudart64_13.dll", "cublas64_13.dll", "cublasLt64_13.dll"}},
		{Name: "llama-b13665-bin-win-cuda-13.5-x64.zip", Size: 241011812, SHA: "41102be790b0ea5c574b076d26a7ae59d4277e9ea25c43042842c22e00178c00", Keep: []string{backend}}}},
	"12.4": {Kind: "12.4", Backend: 836684800, Libs: []string{"cudart64_12.dll", "cublas64_12.dll", "cublasLt64_12.dll"}, Files: []File{
		{Name: "cudart-llama-bin-win-cuda-12.4-x64.zip", Size: 391443627, SHA: "8c79a9b226de4b3cacfd1f83d24f962d0773be79f1e7b75c6af4ded7e32ae1d6",
			Keep: []string{"cudart64_12.dll", "cublas64_12.dll", "cublasLt64_12.dll"}},
		{Name: "llama-b13665-bin-win-cuda-12.4-x64.zip", Size: 409743924, SHA: "a154b602997dab54e2965456a836c2d85f0b2c6e687019fd12e14ba3aebd7a9b", Keep: []string{backend}}}},
}

var colibriZip = File{Name: "colibri-v2.4.0-windows-x86_64-cuda.zip", Size: 93451261, SHA: "1bb0f3ace32143b065bd07184d8a32d958c401c075325916d49ba791053454b3"}

func (f File) url() string {
	switch {
	case f.URL != "":
		return f.URL
	case strings.HasPrefix(f.Name, "colibri-"):
		return colibriURL + f.Name
	}
	return llamaURL + f.Name
}

// Choose prend la version qui sert toutes les cartes NVIDIA du PC. CUDA 13.5 contient du
// code tout prêt pour les RTX 30, 40 et 50 ; les plus anciennes, et un pilote antérieur
// au 580, passent par CUDA 12.4. why explique l'absence de version.
func Choose(cards []hw.GPU) (b Build, why string) {
	n, recent := 0, true
	driver := 0.0
	for _, g := range cards {
		if g.Vendor != "NVIDIA" {
			continue
		}
		n++
		driver = g.Driver
		recent = recent && g.Cap >= 8.6
		if g.Cap > 0 && g.Cap < 5 {
			return b, g.Name + " est trop ancienne pour CUDA 12 : elle passe par Vulkan"
		}
	}
	switch {
	case n == 0:
		return b, ""
	case recent && driver >= 580:
		return builds["13.5"], ""
	case driver >= 551.61:
		return builds["12.4"], ""
	case driver == 0:
		return b, "le pilote NVIDIA ne répond pas (nvidia-smi) : installez-le depuis nvidia.com, puis relancez Hub-IA"
	}
	return b, fmt.Sprintf("pilote NVIDIA %.2f trop ancien pour CUDA : prenez le dernier sur nvidia.com, puis relancez Hub-IA. En attendant, la carte passe par Vulkan", driver)
}

// quantize : l'outil de compression de llama.cpp. Il se sert des bibliothèques de llama-server,
// donc de la même version exacte.
var quantize = File{Name: "llama-b13665-bin-win-cpu-x64.zip", Size: 27763191, SHA: "9a0ff002897762f7b34addbd3db21062c21d794197024d5fc8156325374348be",
	Keep: []string{"llama-quantize-impl.dll", "llama-quantize.exe"}}

// Quantize rend le chemin de llama-quantize, à côté de llama-server. L'installeur le livre ; une
// installation mise à jour par la page le reçoit ici, une fois.
func (i *Installer) Quantize(ctx context.Context, server string) (string, error) {
	dir := filepath.Dir(server)
	for _, n := range []string{"llama-quantize.exe", "llama-quantize"} {
		if server != "" && has(dir, n, 0) && (n != quantize.Keep[1] || has(dir, quantize.Keep[0], 0)) {
			return filepath.Join(dir, n), nil
		}
	}
	if i.Llama == "" {
		return "", errors.New("llama-quantize est absent, à côté de llama-server. Il est livré avec llama.cpp")
	}
	file, mine, err := i.fetch(ctx, quantize, func(int64) {})
	if err != nil {
		return "", err
	}
	if err := unzip(file, i.Llama, quantize.Keep); err != nil {
		return "", err
	}
	if mine {
		os.Remove(file)
	}
	return filepath.Join(i.Llama, quantize.Keep[1]), nil
}

// State est ce que la page montre.
type State struct {
	Status string `json:"status"` // "", "running", "done", "error", "stopped"
	What   string `json:"what,omitempty"`
	Done   int64  `json:"done,omitempty"`
	Total  int64  `json:"total,omitempty"`
	Note   string `json:"note,omitempty"`
	Error  string `json:"error,omitempty"`
}

// Installer s'occupe des dossiers livrés avec Hub-IA, jamais d'un moteur installé ailleurs.
type Installer struct {
	Llama   string // dossier de llama.cpp ; vide : ne pas y toucher
	Colibri string // dossier de colibrì (Vulkan) ; vide : ne pas y toucher
	CUDA    string // dossier de colibrì (CUDA)
	Drop    string // où déposer les zip à la main, pour un PC sans Internet
	OnDone  func()

	mu     sync.Mutex
	st     State
	cancel context.CancelFunc
}

type step struct {
	File
	dest string
	copy string // dossier à recopier d'abord sous dest
}

// Plan liste ce qui manque.
func (i *Installer) plan(cards []hw.GPU) (steps []step, note string) {
	b, note := Choose(cards)
	if b.Kind == "" {
		return nil, note
	}
	if i.Llama != "" && !b.in(i.Llama) {
		for _, f := range b.Files {
			steps = append(steps, step{File: f, dest: i.Llama})
		}
	}
	for _, g := range cards {
		if g.Vendor == "NVIDIA" && g.Cap >= 8 && i.Colibri != "" && !has(i.CUDA, "coli_cuda.dll", 0) {
			steps = append(steps, step{File: colibriZip, dest: i.CUDA, copy: i.Colibri})
			break
		}
	}
	return
}

func (b Build) in(dir string) bool {
	for _, l := range b.Libs {
		if !has(dir, l, 0) {
			return false
		}
	}
	return has(dir, backend, b.Backend)
}

func has(dir, name string, size int64) bool {
	st, err := os.Stat(filepath.Join(dir, name))
	return err == nil && !st.IsDir() && (size == 0 || st.Size() == size)
}

func (i *Installer) State() State {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.st
}

func (i *Installer) set(f func(*State)) {
	i.mu.Lock()
	f(&i.st)
	i.mu.Unlock()
}

func (i *Installer) Stop() {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.cancel != nil {
		i.cancel()
	}
}

// Start installe ce qui manque, en arrière-plan. Une coupure est reprise où elle en était,
// d'elle-même, puis au prochain démarrage.
func (i *Installer) Start(ctx context.Context, cards []hw.GPU) {
	steps, note := i.plan(cards)
	i.mu.Lock()
	defer i.mu.Unlock()
	i.st.Note = note
	if len(steps) == 0 || i.cancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	i.cancel, i.st = cancel, State{Status: "running", Note: note}
	for _, s := range steps {
		i.st.Total += s.Size
	}
	go func() {
		defer cancel()
		var err error
		for _, wait := range []time.Duration{0, 10 * time.Second, time.Minute, 5 * time.Minute, 15 * time.Minute} {
			if err != nil {
				slog.Warn("moteur CUDA : nouvel essai", "dans", wait, "err", err)
				select {
				case <-ctx.Done():
				case <-time.After(wait):
				}
			}
			if ctx.Err() != nil {
				break
			}
			var bad *finalError
			if err = i.run(ctx, steps); err == nil || errors.As(err, &bad) {
				break
			}
			i.set(func(s *State) { s.Error = err.Error() })
		}
		if err == nil && ctx.Err() == nil {
			i.set(func(s *State) { s.Status, s.What, s.Error, s.Done = "done", "", "", s.Total })
			slog.Info("moteur CUDA installé")
			if i.OnDone != nil {
				i.OnDone()
			}
		} else if ctx.Err() != nil {
			i.set(func(s *State) { s.Status, s.Error = "stopped", "" })
		} else {
			i.set(func(s *State) { s.Status, s.Error = "error", err.Error() })
		}
		i.mu.Lock()
		i.cancel = nil
		i.mu.Unlock()
	}()
}

// finalError : recommencer ne servirait à rien.
type finalError struct{ error }

func (i *Installer) run(ctx context.Context, steps []step) error {
	base := int64(0)
	for _, s := range steps {
		if s.done() { // un essai précédent l'a déjà posé
			base += s.Size
			continue
		}
		i.set(func(st *State) { st.What, st.Done, st.Error = s.Name, base, "" })
		if err := os.MkdirAll(filepath.Dir(s.dest), 0o755); err != nil {
			return &finalError{err}
		}
		if free := hw.FreeSpace(filepath.Dir(s.dest)); free > 0 && free < uint64(s.Size)*3+1e9 {
			return &finalError{fmt.Errorf("il faut environ %.0f Go libres sur le disque de Hub-IA", float64(s.Size)*3/1e9+1)}
		}
		file, mine, err := i.fetch(ctx, s.File, func(n int64) { i.set(func(st *State) { st.Done = base + n }) })
		if err != nil {
			return err
		}
		if err := s.install(file); err != nil {
			return fmt.Errorf("installation de %s : %w", s.Name, err)
		}
		if mine {
			os.Remove(file)
		}
		base += s.Size
	}
	return nil
}

func (s step) done() bool {
	if s.copy != "" {
		return has(s.dest, "coli_cuda.dll", 0)
	}
	for _, k := range s.Keep {
		size := int64(0)
		if k == backend {
			for _, b := range builds {
				if b.Files[1].Name == s.Name {
					size = b.Backend
				}
			}
		}
		if !has(s.dest, k, size) {
			return false
		}
	}
	return len(s.Keep) > 0
}

// fetch rend l'archive vérifiée : déposée à la main, ou téléchargée avec reprise.
func (i *Installer) fetch(ctx context.Context, f File, progress func(int64)) (file string, mine bool, err error) {
	hand := filepath.Join(i.Drop, f.Name)
	if has(i.Drop, f.Name, f.Size) && sum(hand) == f.SHA {
		progress(f.Size)
		return hand, false, nil
	}
	part := hand + ".part"
	out, err := os.OpenFile(part, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return "", false, &finalError{err}
	}
	defer out.Close()
	at, err := out.Seek(0, io.SeekEnd)
	if err != nil {
		return "", false, err
	}
	if at < f.Size {
		req, err := http.NewRequestWithContext(ctx, "GET", f.url(), nil)
		if err != nil {
			return "", false, err
		}
		if at > 0 {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", at))
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return "", false, fmt.Errorf("GitHub injoignable : %w", err)
		}
		defer res.Body.Close()
		switch {
		case res.StatusCode == 200:
			if at, err = 0, errors.Join(out.Truncate(0), seek0(out)); err != nil {
				return "", false, err
			}
		case res.StatusCode == 206:
		default:
			return "", false, fmt.Errorf("GitHub répond %s", res.Status)
		}
		// Une connexion muette pendant une minute est abandonnée, puis reprise.
		idle := time.AfterFunc(time.Minute, func() { res.Body.Close() })
		defer idle.Stop()
		buf := make([]byte, 1<<20)
		for at < f.Size {
			n, err := res.Body.Read(buf)
			if n > 0 {
				idle.Reset(time.Minute)
				if _, werr := out.Write(buf[:n]); werr != nil {
					return "", false, &finalError{werr}
				}
				at += int64(n)
				progress(min(at, f.Size))
			}
			if err != nil && at < f.Size {
				return "", false, fmt.Errorf("téléchargement coupé : %w", err)
			}
		}
	}
	if err := out.Close(); err != nil {
		return "", false, err
	}
	if sum(part) != f.SHA {
		os.Remove(part)
		return "", false, errors.New(f.Name + " : le fichier reçu n'est pas celui attendu, rien n'a été installé")
	}
	return part, true, nil
}

func seek0(f *os.File) error { _, err := f.Seek(0, io.SeekStart); return err }

func sum(file string) string {
	f, err := os.Open(file)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

// install pose les fichiers par renommage : un moteur ne voit jamais un fichier à moitié écrit.
func (s step) install(archive string) error {
	if s.copy == "" {
		if err := os.MkdirAll(s.dest, 0o755); err != nil {
			return err
		}
		return unzip(archive, s.dest, s.Keep)
	}
	tmp := s.dest + ".tmp"
	if err := os.RemoveAll(tmp); err != nil {
		return err
	}
	if err := os.CopyFS(tmp, os.DirFS(s.copy)); err != nil {
		return err
	}
	if err := unzip(archive, tmp, nil); err != nil {
		return err
	}
	if err := os.RemoveAll(s.dest); err != nil { // reste d'une installation incomplète
		return err
	}
	return os.Rename(tmp, s.dest)
}

func unzip(archive, dest string, keep []string) error {
	z, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer z.Close()
	left := map[string]bool{}
	for _, k := range keep {
		left[k] = true
	}
	for _, f := range z.File {
		name := path.Base(f.Name) // archives à plat ; aucun chemin de l'archive n'est suivi
		if f.FileInfo().IsDir() || len(keep) > 0 && !left[name] || name == "." || strings.ContainsAny(name, `\:`) {
			continue
		}
		if err := extract(f, filepath.Join(dest, name)); err != nil {
			return err
		}
		delete(left, name)
	}
	for k := range left {
		return errors.New(k + " manque dans l'archive")
	}
	return nil
}

func extract(f *zip.File, to string) error {
	in, err := f.Open()
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(to + ".new")
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err = errors.Join(err, out.Close()); err == nil {
		err = os.Rename(to+".new", to)
	}
	if err != nil {
		os.Remove(to + ".new")
	}
	return err
}
