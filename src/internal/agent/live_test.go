package agent

import (
	"context"
	"os"
	"strings"
	"testing"
)

// Essai réel : balaie 127.0.0.1 avec le scanner natif, et écrit dans le dossier.
func TestLiveScanAndFile(t *testing.T) {
	if os.Getenv("AGENT_LIVE") == "" {
		t.Skip("mettre AGENT_LIVE=1 pour l'essai réel")
	}
	a := &Agent{Data: t.TempDir()}
	work := t.TempDir()
	if err := a.Save(Settings{Folder: work, Zones: []Zone{{Addr: "127.0.0.1"}}, Auto: true}); err != nil {
		t.Fatal(err)
	}
	for _, quoi := range []string{"machines", "ports", "versions", "failles"} {
		act, err := a.Plan("reseau", map[string]any{"cible": "127.0.0.1", "quoi": quoi, "ports": "1-1024"})
		if err != nil {
			t.Fatal(err)
		}
		out, err := a.Do(context.Background(), act, nil)
		t.Logf("%s -> %s", act.Title, firstLines(out, 3))
		if err != nil {
			t.Errorf("%s : %v", quoi, err)
		}
	}
	w, _ := a.Plan("fichier", map[string]any{"action": "ecrire", "chemin": "sous/notes.txt", "contenu": "secret password=abc12345"})
	if _, err := a.Do(context.Background(), w, nil); err != nil {
		t.Fatal(err)
	}
	r, _ := a.Plan("fichier", map[string]any{"action": "lire", "chemin": "sous/notes.txt"})
	out, err := a.Do(context.Background(), r, nil)
	if err != nil || strings.Contains(out, "abc12345") {
		t.Errorf("relecture : %q %v (le mot de passe aurait dû être masqué)", out, err)
	}
	if _, err := a.Plan("fichier", map[string]any{"action": "lire", "chemin": "../x"}); err == nil {
		t.Error("sortie du dossier acceptée")
	}
}

func firstLines(s string, n int) string {
	l := strings.SplitN(s, "\n", n+1)
	if len(l) > n {
		l = l[:n]
	}
	return strings.Join(l, " / ")
}
