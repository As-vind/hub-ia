package config

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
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

const notice = `Déposez vos modèles ici : fichiers .gguf, ou dossiers safetensors de Hugging Face.
Hub-IA les voit tout seul, sans redémarrage. Les sous-dossiers sont acceptés.

Ce dossier est dans celui du programme : si vous supprimez ou déplacez Hub-IA, pensez à vos modèles.
`

// fixedModels rend le dossier des modèles : à côté du programme, sinon chez la personne quand
// cet endroit est protégé, ou provisoire (programme lancé depuis le zip sans l'extraire).
func fixedModels(here, home string) (string, error) {
	fallback := filepath.Join(home, "hub-ia", "models")
	dir := filepath.Join(here, "models")
	if r, err := filepath.Rel(os.TempDir(), here); err == nil && filepath.IsLocal(r) || !writable(dir) {
		if !writable(fallback) {
			return "", fmt.Errorf("impossible d'écrire dans %s ni dans %s", dir, fallback)
		}
		dir = fallback
	}
	p := filepath.Join(dir, "Déposez vos modèles ici.txt")
	if _, err := os.Stat(p); err != nil {
		os.WriteFile(p, []byte("\xef\xbb\xbf"+strings.ReplaceAll(notice, "\n", "\r\n")), 0o644)
	}
	return dir, nil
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
