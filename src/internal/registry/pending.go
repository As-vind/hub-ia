package registry

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"hub-ia/internal/gguf"
)

// Note dit pourquoi un fichier du dossier n'est pas (encore) un modèle utilisable.
type Note struct {
	Name string `json:"name"`
	Why  string `json:"why"`
}

// waiting est un fichier vu mais pas encore pris.
type waiting struct {
	stamp string
	since time.Time // dernier changement de taille ou de date
	why   string
}

// settled : sans changement depuis ce délai, ce n'est plus une copie en cours.
const settled = 30 * time.Second

const (
	whyCopy = "copie en cours"
	whyOpen = "ouvert par un autre programme, copie ou téléchargement pas fini. Terminez-le ou fermez ce programme"
	whyCut  = "téléchargement incomplet. Reprenez-le ou téléchargez-le de nouveau"
)

// locked est remplacé dans les tests : seul Windows verrouille les fichiers.
var locked = beingWritten

// hold dit s'il faut encore attendre avant de lire ce fichier, et pourquoi.
func hold(c candidate, w waiting, first bool, now time.Time) string {
	if !first && w.stamp != c.stamp { // nouveau, ou qui vient de changer
		return whyCopy
	}
	if !slices.ContainsFunc(c.files, locked) {
		return ""
	}
	if first || now.Sub(w.since) < settled {
		return whyCopy
	}
	if slices.ContainsFunc(c.files, func(f string) bool { return !filled(f) }) {
		return whyOpen
	}
	return "" // un programme le garde ouvert (torrent terminé, autre lecteur), mais il est complet
}

// cut dit pourquoi un fichier plus court qu'annoncé n'est pas pris.
func cut(err error, w waiting, now time.Time) string {
	var part *gguf.PartError
	if errors.As(err, &part) {
		return fmt.Sprintf("il manque la partie %d sur %d", part.Part, part.Total)
	}
	if now.Sub(w.since) < settled {
		return whyCopy
	}
	return whyCut
}

// filled : Windows réserve la taille finale dès le début d'une copie, et un torrent écrit
// dans le désordre. Un bloc resté à zéro, parmi 256 répartis jusqu'à la fin, le trahit.
func filled(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return false
	}
	const size, n = 4096, 256
	b := make([]byte, size)
	last := max(0, st.Size()-size)
	for i := range int64(n) {
		got, _ := f.ReadAt(b, last/(n-1)*i)
		if i == n-1 {
			got, _ = f.ReadAt(b, last)
		}
		if got == 0 || !slices.ContainsFunc(b[:got], func(x byte) bool { return x != 0 }) {
			return false
		}
	}
	return true
}

// unusable : fichiers assez gros pour être un modèle, mais que Hub-IA ne prend pas.
func unusable(root string) (out []Note) {
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := strings.ToLower(d.Name())
		if d.IsDir() {
			if p != root && (strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".colibri")) {
				return fs.SkipDir
			}
			if _, ok := safetensorsDir(p); ok || p != root && exists(filepath.Join(p, "genai_config.json")) {
				return fs.SkipDir
			}
			return nil
		}
		if first, part, total, ok := gguf.SplitName(p); ok && part != 1 {
			one := filepath.Join(filepath.Dir(p), fmt.Sprintf("%s-%05d-of-%05d.gguf", first, 1, total))
			if !exists(one) {
				out = append(out, Note{d.Name(), fmt.Sprintf("il manque la partie 1 sur %d", total)})
			}
			return nil
		}
		why := ""
		switch filepath.Ext(name) {
		case ".gguf", ".safetensors", ".onnx", ".onnx_data", ".copie":
			return nil // traités ailleurs
		case ".crdownload", ".part", ".partial", ".download", ".opdownload", ".!qb", ".!ut", ".aria2", ".tmp":
			why = "téléchargement pas fini : attendez la fin, ou reprenez-le dans votre navigateur"
		case ".zip", ".rar", ".7z", ".tar", ".gz", ".tgz", ".zst":
			why = "archive : extrayez-la dans ce dossier"
		case ".bin", ".pt", ".pth", ".ckpt", ".ggml":
			why = "format non géré : cherchez ce modèle en GGUF"
		}
		if st, err := d.Info(); err != nil || st.Size() < 50e6 {
			return nil
		}
		if why == "" {
			if !magic(p) {
				return nil
			}
			why = "modèle GGUF sans la bonne extension : renommez-le pour qu'il finisse par .gguf"
		}
		out = append(out, Note{d.Name(), why})
		return nil
	})
	return out
}

func magic(p string) bool {
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	b := make([]byte, 4)
	f.Read(b)
	return string(b) == "GGUF"
}
