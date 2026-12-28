package config

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Hub-IA s'appelait VsOllama jusqu'à la version 1. Tout ce qui reprend son existant est
// ici. Rien n'y est déplacé ni effacé : l'ancienne version doit continuer de marcher.
const (
	oldName   = "vsollama"
	oldConfig = oldName + ".json"
)

// adopt copie les données de l'ancienne version, une seule fois. La copie se fait dans un
// dossier provisoire renommé à la fin : interrompue, elle recommence au lancement suivant.
func adopt(old, data string) error {
	if _, err := os.Stat(data); err == nil {
		return nil
	}
	if st, err := os.Stat(old); err != nil || !st.IsDir() {
		return nil
	}
	tmp := data + ".copie"
	if err := os.RemoveAll(tmp); err != nil {
		return err
	}
	err := filepath.WalkDir(old, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(old, p)
		if err != nil {
			return err
		}
		if d.IsDir() {
			if rel == "etats" || rel == "logs" { // conversations en cache (jusqu'à 8 Go) et journaux : refaits seuls
				return fs.SkipDir
			}
			return os.MkdirAll(filepath.Join(tmp, rel), 0o755)
		}
		if !d.Type().IsRegular() || strings.HasSuffix(p, ".tmp") {
			return nil
		}
		return copyFile(p, filepath.Join(tmp, rel))
	})
	if err == nil {
		err = os.Rename(tmp, data)
	}
	if err != nil {
		os.RemoveAll(tmp)
		return fmt.Errorf("reprise des données de l'ancienne version : %w", err)
	}
	return nil
}

func copyFile(from, to string) error {
	st, err := os.Stat(from)
	if err != nil {
		return err
	}
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, st.Mode().Perm())
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if e := out.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Chtimes(to, st.ModTime(), st.ModTime()) // les imports colibrì se comparent aux dates
	}
	return err
}

const noticeName = "Déposez vos modèles ici.txt"

const notice = `Déposez vos modèles ici : fichiers .gguf, ou dossiers safetensors de Hugging Face.
Hub-IA les voit tout seul, sans redémarrage. Les sous-dossiers sont acceptés.
`

const noticeBeside = `
Ce dossier est dans celui du programme : si vous supprimez ou déplacez Hub-IA, pensez à vos modèles.
`

// fixedModels rend le dossier des modèles. Il est à côté du programme quand la personne a choisi
// où le mettre. Il est dans son dossier personnel, hub-ia\models, quand le programme est dans un
// dossier caché (l'installeur vise AppData), protégé, ou provisoire (lancé depuis le zip).
func fixedModels(here, home string) (string, error) {
	beside, own := filepath.Join(here, "models"), filepath.Join(home, "hub-ia", "models")
	dirs := []string{beside, own}
	if r, err := filepath.Rel(os.TempDir(), here); err == nil && filepath.IsLocal(r) {
		dirs = []string{own}
	} else if hidden(here) {
		dirs = []string{own, beside}
	}
	for _, dir := range dirs {
		if !writable(dir) {
			continue
		}
		p := filepath.Join(dir, noticeName)
		if _, err := os.Stat(p); err != nil {
			text := notice
			if dir == beside {
				text += noticeBeside
			}
			os.WriteFile(p, []byte("\xef\xbb\xbf"+strings.ReplaceAll(text, "\n", "\r\n")), 0o644)
		}
		return dir, nil
	}
	return "", fmt.Errorf("impossible d'écrire dans %s", strings.Join(dirs, " ni dans "))
}

// hidden : l'Explorateur ne montre pas ce chemin sans changer ses réglages.
func hidden(dir string) bool {
	return slices.ContainsFunc(strings.Split(filepath.ToSlash(dir), "/"), func(n string) bool {
		return strings.EqualFold(n, "AppData") || len(n) > 1 && n[0] == '.' && n != ".."
	})
}

// oldModels garde, parmi les dossiers d'avant, ceux qui servent encore. Leurs modèles sont lus
// là où ils sont : en déplacer des dizaines de Go au démarrage pourrait échouer à mi-chemin.
func oldModels(dir string, before ...string) (out []string) {
	for _, d := range before {
		if d != dir && used(d) {
			out = append(out, d)
		}
	}
	return out
}

// used : il y a dans ce dossier autre chose que la notice de Hub-IA.
func used(dir string) bool {
	found := false
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Name() != noticeName {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	return found
}

func writable(dir string) bool {
	if os.MkdirAll(dir, 0o755) != nil {
		return false
	}
	f, err := os.CreateTemp(dir, ".essai-*")
	if err != nil {
		return false
	}
	f.Close()
	return os.Remove(f.Name()) == nil
}
