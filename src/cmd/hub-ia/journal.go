package main

import (
	"log"
	"os"
	"path/filepath"
	"runtime/debug"
)

const journalMax = 5 << 20

// openJournal envoie dans un fichier tout ce que la console affichait, y compris un plantage.
// Le précédent est gardé sous le nom « journal-avant.txt » quand il devient long.
func openJournal(dir string) (string, error) {
	p := filepath.Join(dir, "journal.txt")
	if st, err := os.Stat(p); err == nil && st.Size() > journalMax {
		os.Rename(p, filepath.Join(dir, "journal-avant.txt"))
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return "", err
	}
	if st, err := f.Stat(); err == nil && st.Size() == 0 {
		f.WriteString("\ufeff") // sans cette marque, un ancien Bloc-notes abîme les accents
	}
	os.Stdout, os.Stderr = f, f
	log.SetOutput(f) // slog passe par là
	debug.SetCrashOutput(f, debug.CrashOptions{})
	return p, nil
}
