package config

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func put(t *testing.T, p, s string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(p string) string { b, _ := os.ReadFile(p); return string(b) }

func TestAdopt(t *testing.T) {
	root := t.TempDir()
	old, data := filepath.Join(root, "vsollama", "data"), filepath.Join(root, "hub-ia", "data")
	put(t, filepath.Join(old, "chats", "a.json"), "bonjour")
	put(t, filepath.Join(old, "etats", "gros.cache"), "x")
	put(t, filepath.Join(old, "logs", "l.log"), "x")
	put(t, filepath.Join(data+".copie", "chats", "a.json"), "moitié") // copie interrompue
	if err := adopt(old, data); err != nil {
		t.Fatal(err)
	}
	if read(filepath.Join(data, "chats", "a.json")) != "bonjour" || read(filepath.Join(old, "chats", "a.json")) != "bonjour" {
		t.Error("conversation non reprise, ou retirée de l'ancien dossier")
	}
	for _, p := range []string{filepath.Join(data, "etats"), filepath.Join(data, "logs"), data + ".copie"} {
		if _, err := os.Stat(p); err == nil {
			t.Error("en trop :", p)
		}
	}
	put(t, filepath.Join(data, "chats", "a.json"), "nouveau")
	if adopt(old, data); read(filepath.Join(data, "chats", "a.json")) != "nouveau" {
		t.Error("les données de Hub-IA sont écrasées au second lancement")
	}
}

func TestOldConfig(t *testing.T) {
	dir := t.TempDir()
	put(t, filepath.Join(dir, "vsollama.json"), `{"models_dir":"ancien","listen":"0.0.0.0:11434"}`)
	if c, err := Load(filepath.Join(dir, "hub-ia.json")); err != nil || c.ModelsDir != "ancien" || c.Listen != "0.0.0.0:8888" || c.OldListen != "0.0.0.0:11435" {
		t.Errorf("%+v %v", c, err)
	}
	put(t, filepath.Join(dir, "hub-ia.json"), `{"models_dir":"nouveau"}`)
	if c, err := Load(filepath.Join(dir, "hub-ia.json")); err != nil || c.ModelsDir != "nouveau" || c.Listen != DefaultListen || c.OldListen != "127.0.0.1:11435" {
		t.Errorf("%+v %v", c, err)
	}
	put(t, filepath.Join(dir, "hub-ia.json"), `{"listen":"127.0.0.1:11435"}`) // choisi à la main : respecté, et seul
	if c, err := Load(filepath.Join(dir, "hub-ia.json")); err != nil || c.Listen != "127.0.0.1:11435" || c.OldListen != "" {
		t.Errorf("%+v %v", c, err)
	}
}

func TestFixedModels(t *testing.T) {
	root := t.TempDir() // provisoire : le dossier de la personne est pris
	home := filepath.Join(root, "moi")
	if d, err := fixedModels(filepath.Join(root, "zip"), home); err != nil || d != filepath.Join(home, "hub-ia", "models") {
		t.Error(d, err)
	}
	t.Setenv("TMPDIR", filepath.Join(root, "ailleurs"))
	t.Setenv("TMP", filepath.Join(root, "ailleurs"))
	here := filepath.Join(root, "prog")
	if d, err := fixedModels(here, home); err != nil || d != filepath.Join(here, "models") {
		t.Error(d, err)
	}
	for _, d := range []string{"AppData/Local/Programs/Hub-IA", ".prog"} { // caché : jamais là
		if d, err := fixedModels(filepath.Join(root, "moi", filepath.FromSlash(d)), home); err != nil || d != filepath.Join(home, "hub-ia", "models") {
			t.Error(d, err)
		}
	}
	put(t, filepath.Join(root, "protege", "models"), "un fichier empêche de créer le dossier")
	if d, err := fixedModels(filepath.Join(root, "protege"), home); err != nil || d != filepath.Join(home, "hub-ia", "models") {
		t.Error(d, err)
	}
}

// Installé dans AppData avec des modèles : ils restent où ils sont et continuent d'être lus.
func TestOldModels(t *testing.T) {
	root := t.TempDir()
	dir, before, empty := filepath.Join(root, "hub-ia", "models"), filepath.Join(root, "AppData", "models"), filepath.Join(root, "vide")
	put(t, filepath.Join(before, "sous", "m.gguf"), "x")
	put(t, filepath.Join(empty, noticeName), "x")
	os.MkdirAll(filepath.Join(empty, ".downloads"), 0o755)
	if got := oldModels(dir, before, empty, filepath.Join(root, "absent"), dir); !slices.Equal(got, []string{before}) {
		t.Error(got)
	}
	if read(filepath.Join(before, "sous", "m.gguf")) != "x" {
		t.Error("modèle touché")
	}
}
