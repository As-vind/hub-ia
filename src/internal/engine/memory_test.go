package engine

import (
	"runtime"
	"testing"
	"time"
)

// La RAM du moteur en marche doit compter comme libre pour le modèle suivant.
func TestHeld(t *testing.T) {
	m := New(t.TempDir(), time.Minute, 20*time.Second)
	defer m.Unload()
	if m.Held() != 0 || m.Serves("a") {
		t.Error("aucun moteur : rien à rendre")
	}
	_, rel := must(t, m, spec("a", "ok"))
	defer rel(nil)
	if !m.Serves("a") || m.Serves("b") {
		t.Error("le modèle chargé n'est pas reconnu")
	}
	if n := m.Held(); (runtime.GOOS == "linux" || runtime.GOOS == "windows") && (n < 1e6 || n > 1e9) {
		t.Errorf("%d octets pour un petit processus Go", n)
	}
}
