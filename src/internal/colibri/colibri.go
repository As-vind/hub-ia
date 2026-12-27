// Package colibri interroge une installation de colibrì : ce qu'elle sait lire,
// et l'import (sans copie) d'un GGUF.
package colibri

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

//go:embed probe.py
var probe string

type Tool struct {
	Dir    string   // contient « coli »
	Python []string // ex. ["py", "-3"]
	arches []string
}

// New vérifie l'installation en lui demandant ses architectures.
func New(dir string, python []string) (*Tool, error) {
	if dir == "" {
		return nil, errors.New("colibrì n'est pas installé (colibri_dir)")
	}
	if len(python) == 0 {
		return nil, errors.New("colibrì a besoin de Python 3.10 ou plus récent, introuvable")
	}
	t := &Tool{Dir: dir, Python: python}
	var r struct{ Arches []string }
	if err := t.probe(&r, "arches"); err != nil {
		return nil, err
	}
	t.arches = r.Arches
	return t, nil
}

func (t *Tool) Arches() []string { return t.arches }

func (t *Tool) CanImport(arch string) bool { return t != nil && slices.Contains(t.arches, arch) }

func (t *Tool) run(args ...string) (stdout, stderr string, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	c := exec.CommandContext(ctx, t.Python[0], append(slices.Clone(t.Python[1:]), args...)...)
	c.Env = append(os.Environ(), "PYTHONUTF8=1", "PYTHONDONTWRITEBYTECODE=1")
	hideWindow(c)
	var out, errb bytes.Buffer
	c.Stdout, c.Stderr = &out, &errb
	err = c.Run()
	return out.String(), errb.String(), err
}

func (t *Tool) probe(v any, args ...string) error {
	out, errs, err := t.run(append([]string{"-c", probe, t.Dir}, args...)...)
	if err != nil {
		return fmt.Errorf("colibrì ne répond pas : %s", lastLine(errs, err))
	}
	return json.Unmarshal([]byte(out), v)
}

// Recognizes dit si un dossier safetensors est d'une famille que colibrì sert en texte.
// vision : il lit aussi les images.
func (t *Tool) Recognizes(dir string) (vision bool, err error) {
	var r struct {
		Family, Error string
		Text, Image   bool
	}
	if err := t.probe(&r, "resolve", dir); err != nil {
		return false, err
	}
	if r.Error != "" {
		return false, errors.New(r.Error)
	}
	if !r.Text {
		return false, fmt.Errorf("%s n'est pas un modèle de texte", r.Family)
	}
	return r.Image, nil
}

// Import écrit dans out le petit dossier que colibrì attend (config, tokenizer et
// un pointeur vers le GGUF). Aucun poids n'est copié. L'importeur est l'autorité :
// une architecture connue peut encore être refusée (tokenizer, type ggml, clé absente).
func (t *Tool) Import(gguf, out string) error {
	tmp := out + ".tmp"
	if err := os.RemoveAll(tmp); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return err
	}
	stdout, stderr, err := t.run(filepath.Join(t.Dir, "coli"), "import", gguf, "--out", tmp)
	if err != nil {
		os.RemoveAll(tmp)
		return errors.New(lastLine(stderr+"\n"+stdout, err))
	}
	if err := os.RemoveAll(out); err != nil {
		return err
	}
	return os.Rename(tmp, out)
}

var ansi = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func lastLine(s string, err error) string {
	lines := strings.Split(strings.TrimSpace(ansi.ReplaceAllString(s, "")), "\n")
	if l := strings.TrimSpace(lines[len(lines)-1]); l != "" {
		return l
	}
	return err.Error()
}
