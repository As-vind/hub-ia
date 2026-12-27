package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"vsollama/internal/engine"
)

func mustMatch(p string) *regexp.Regexp { return regexp.MustCompile(p) }

// shellArgv enveloppe une commande libre dans le shell du système : la personne la lit telle
// quelle, et c'est bien elle qui s'exécute.
func shellArgv(cmd string) []string {
	if runtime.GOOS == "windows" {
		return []string{"powershell.exe", "-NoProfile", "-NonInteractive", "-Command", cmd}
	}
	sh := "/bin/sh"
	if _, err := os.Stat("/bin/bash"); err == nil {
		sh = "/bin/bash"
	}
	return []string{sh, "-c", cmd}
}

// inFolder rend le chemin absolu d'un fichier à l'intérieur du dossier de travail, ou refuse.
func (s Settings) inFolder(rel string) (string, error) {
	if s.Folder == "" {
		return "", errors.New("aucun dossier de travail choisi. La personne le choisit dans la page Agent")
	}
	rel = strings.TrimSpace(rel)
	if rel == "" {
		return s.Folder, nil
	}
	if filepath.IsAbs(rel) || strings.HasPrefix(rel, "~") || volumeName(rel) != "" {
		return "", errOf("donne un chemin relatif au dossier de travail, pas « %s »", clean(rel, 100))
	}
	p := filepath.Join(s.Folder, filepath.FromSlash(rel))
	if !holds(s.Folder, p) {
		return "", errors.New("ce chemin sort du dossier de travail")
	}
	if real, err := filepath.EvalSymlinks(p); err == nil && !holds(s.Folder, real) {
		return "", errors.New("ce chemin mène, par un raccourci, hors du dossier de travail")
	}
	return p, nil
}

func volumeName(p string) string { return filepath.VolumeName(p) }

const maxRead = 200 << 10

func (a *Agent) planFile(s Settings, action, path, content string, args map[string]any) (*Action, error) {
	p, err := s.inFolder(path)
	if err != nil {
		return nil, err
	}
	switch strings.ToLower(action) {
	case "lire", "read":
		return &Action{Tool: "fichier", Title: "Lire " + path, read: func() (string, error) { return readFile(p) }}, nil
	case "lister", "list", "ls":
		return &Action{Tool: "fichier", Title: "Lister " + cmpOr(path, "le dossier de travail"), read: func() (string, error) { return listDir(p, s.Folder) }}, nil
	case "ecrire", "write", "ajouter", "append":
		if _, ok := args["contenu"]; !ok {
			return nil, errors.New("rien à écrire : donne « contenu »")
		}
		add := action == "ajouter" || action == "append"
		verb := "Écrire"
		if add {
			verb = "Ajouter à"
		}
		return &Action{Tool: "fichier", Title: fmt.Sprintf("%s %s (%d caractères)", verb, path, len([]rune(content))), write: true,
			do: func() (string, error) { return writeFile(p, content, add) }}, nil
	}
	return nil, errors.New("action de fichier inconnue : lire, lister, ecrire ou ajouter")
}

func cmpOr(a, b string) string {
	if a == "" {
		return b
	}
	return a
}

func readFile(p string) (string, error) {
	b, err := os.ReadFile(p)
	if err != nil {
		return "", err
	}
	if len(b) > maxRead {
		b = append(b[:maxRead], []byte("\n[…] fichier tronqué")...)
	}
	if !utf8Valid(b) {
		return "", errors.New("ce fichier n'est pas du texte")
	}
	return Hide(string(b)), nil
}

func writeFile(p, content string, add bool) (string, error) {
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return "", err
	}
	flag := os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	if add {
		flag = os.O_CREATE | os.O_WRONLY | os.O_APPEND
	}
	f, err := os.OpenFile(p, flag, 0o600)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := f.WriteString(content); err != nil {
		return "", err
	}
	return "Écrit.", nil
}

func listDir(p, root string) (string, error) {
	entries, err := os.ReadDir(p)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for i, e := range entries {
		if i >= 500 {
			b.WriteString("[…]\n")
			break
		}
		name := e.Name()
		if e.IsDir() {
			name += "/"
		}
		fmt.Fprintln(&b, name)
	}
	if b.Len() == 0 {
		return "(dossier vide)", nil
	}
	return b.String(), nil
}

func utf8Valid(b []byte) bool {
	for _, c := range b {
		if c == 0 {
			return false
		}
	}
	return true
}

// runArgv lance la commande d'une action et rend sa sortie, secrets masqués. La sortie est
// bornée : un scan bavard ne doit pas noyer le modèle ni la mémoire.
func (a *Agent) runArgv(ctx context.Context, act *Action, out func(string)) (string, error) {
	if len(act.Argv) == 0 {
		return "", errors.New("rien à exécuter")
	}
	if act.Needs != "" {
		return "", errOf("« %s » n'est pas installé sur ce PC. La personne l'installe, puis réessaie", act.Needs)
	}
	cmd := exec.Command(act.Argv[0], act.Argv[1:]...)
	cmd.Dir = act.Dir
	lw := &limitWriter{max: 60 << 10, emit: out}
	err := engine.Run(ctx, cmd, lw)
	text := Hide(lw.String())
	if text == "" && err == nil {
		text = "(aucune sortie)"
	}
	return text, err
}

type limitWriter struct {
	b    strings.Builder
	max  int
	emit func(string)
	full bool
}

func (w *limitWriter) Write(p []byte) (int, error) {
	if w.emit != nil {
		w.emit(Hide(string(p)))
	}
	if n := w.max - w.b.Len(); !w.full && n > 0 {
		if len(p) > n {
			w.b.Write(p[:n])
			w.b.WriteString("\n[…] sortie tronquée")
			w.full = true
		} else {
			w.b.Write(p)
		}
	}
	return len(p), nil
}

func (w *limitWriter) String() string { return strings.TrimSpace(w.b.String()) }

// Do exécute une action déjà approuvée (ou en lecture seule). ctx permet de l'arrêter.
func (a *Agent) Do(ctx context.Context, act *Action, out func(string)) (string, error) {
	if act.read != nil {
		return act.read()
	}
	if act.do != nil {
		return act.do()
	}
	return a.runArgv(ctx, act, out)
}

// OS rend le système, pour l'afficher dans la page.
func OS() string { return runtime.GOOS }
