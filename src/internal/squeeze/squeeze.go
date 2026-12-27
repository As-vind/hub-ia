// Package squeeze compresse un modèle GGUF avec llama-quantize, l'outil officiel de llama.cpp.
// L'original n'est jamais modifié ni effacé.
package squeeze

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"hub-ia/internal/hw"
)

// State est ce que la page montre.
type State struct {
	Model  string `json:"model,omitempty"`
	Level  string `json:"level,omitempty"`
	Status string `json:"status"` // "", "tool", "running", "done", "error", "stopped"
	Done   int    `json:"done"`   // pour cent
	Before uint64 `json:"before,omitempty"`
	After  uint64 `json:"after,omitempty"`
	Result string `json:"result,omitempty"` // nom du nouveau modèle
	Error  string `json:"error,omitempty"`
}

type Job struct {
	Model, Level string
	Source       string // premier fichier
	MMProj       string // vision, à garder à côté du modèle
	Size, Target uint64
}

type Squeezer struct {
	Dir    string                                // dossier des modèles
	Tool   func(context.Context) (string, error) // chemin de llama-quantize, téléchargé au besoin
	OnDone func()

	mu     sync.Mutex
	st     State
	cancel context.CancelFunc
}

func (s *Squeezer) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st
}

func (s *Squeezer) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		s.cancel()
	}
}

func (s *Squeezer) set(f func(*State)) {
	s.mu.Lock()
	f(&s.st)
	s.mu.Unlock()
}

// Start lance une compression, une seule à la fois.
func (s *Squeezer) Start(j Job) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		return errors.New("une compression est déjà en cours")
	}
	name := Name(j.Model, j.Level)
	dest := filepath.Join(s.Dir, name+".gguf")
	if j.MMProj != "" { // un modèle qui voit a besoin de son propre dossier
		dest = filepath.Join(s.Dir, name, name+".gguf")
	}
	if _, err := os.Stat(dest); err == nil {
		return errors.New(name + " existe déjà")
	}
	if free := hw.FreeSpace(s.Dir); free > 0 && free < j.Target+j.Target/10+2e9 {
		return fmt.Errorf("pas assez de place : il faut environ %.0f Go libres sur le disque des modèles, il en reste %.0f", float64(j.Target)*1.1/1e9+2, float64(free)/1e9)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel, s.st = cancel, State{Model: j.Model, Level: j.Level, Status: "tool", Before: j.Size}
	go func() {
		err := s.run(ctx, j, dest)
		stopped := ctx.Err() != nil
		cancel()
		s.mu.Lock()
		s.cancel = nil
		switch {
		case err == nil:
			s.st.Status, s.st.Done, s.st.Result = "done", 100, name
			if st, e := os.Stat(dest); e == nil {
				s.st.After = uint64(st.Size())
			}
		case stopped:
			s.st.Status = "stopped"
		default:
			s.st.Status, s.st.Error = "error", err.Error()
			slog.Warn("compression", "modèle", j.Model, "err", err)
		}
		s.mu.Unlock()
		if err == nil && s.OnDone != nil {
			s.OnDone()
		}
	}()
	return nil
}

var old = regexp.MustCompile(`(?i)[-_.](f32|f16|fp16|bf16|q8_0|q6_k(_[a-z]+)?)$`)

// Name remplace l'ancienne précision du nom par la nouvelle.
func Name(model, level string) string { return old.ReplaceAllString(model, "") + "-" + level }

var step = regexp.MustCompile(`^\[\s*(\d+)/\s*(\d+)\]`)

func (s *Squeezer) run(ctx context.Context, j Job, dest string) (err error) {
	exe, err := s.Tool(ctx)
	if err != nil {
		return err
	}
	s.set(func(st *State) { st.Status = "running" })
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	tmp := dest + ".copie" // extension ignorée par le balayage tant que ce n'est pas fini
	defer func() {
		if err != nil {
			os.Remove(tmp)
			if j.MMProj != "" {
				os.Remove(filepath.Join(filepath.Dir(dest), filepath.Base(j.MMProj)))
				os.Remove(filepath.Dir(dest)) // n'aboutit que s'il est vide
			}
		}
	}()
	// Un cœur reste libre, et la mémoire de travail est bornée : le PC reste utilisable.
	c := exec.CommandContext(ctx, exe, "--allow-requantize", "--max-buffer-size", "1024", j.Source, tmp, j.Level, strconv.Itoa(max(1, runtime.NumCPU()-1)))
	c.Dir = filepath.Dir(exe)
	c.Env = append(os.Environ(), "LD_LIBRARY_PATH="+c.Dir)
	hw.HideWindow(c)
	out, w := io.Pipe()
	c.Stdout, c.Stderr = w, w
	if err := c.Start(); err != nil {
		return err
	}
	last := make(chan string)
	go func() {
		why := ""
		in := bufio.NewScanner(out)
		in.Buffer(nil, 1<<20)
		for in.Scan() {
			t := strings.TrimSpace(in.Text())
			if m := step.FindStringSubmatch(t); m != nil {
				n, _ := strconv.Atoi(m[1])
				all, _ := strconv.Atoi(m[2])
				s.set(func(st *State) { st.Done = min(99, n*100/max(all, 1)) })
			} else if l := strings.ToLower(t); strings.Contains(l, "error") || strings.Contains(l, "failed") {
				why = t
			}
		}
		io.Copy(io.Discard, out) // ligne trop longue : ne jamais bloquer l'outil
		last <- why
	}()
	err = c.Wait()
	w.Close()
	why := <-last
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return fmt.Errorf("llama-quantize a refusé ce modèle (%w) %s", err, why)
	}
	if st, err := os.Stat(tmp); err != nil || uint64(st.Size()) < j.Target/3 {
		return errors.New("le fichier produit est incomplet")
	}
	if j.MMProj != "" {
		if err := place(j.MMProj, filepath.Join(filepath.Dir(dest), filepath.Base(j.MMProj))); err != nil {
			return err
		}
	}
	return os.Rename(tmp, dest)
}

// place partage le fichier quand le disque le permet, sinon le copie.
func place(from, to string) error {
	if os.Link(from, to) == nil {
		return nil
	}
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(to)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}
