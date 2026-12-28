package main

import (
	"fmt"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
)

func TestJournal(t *testing.T) {
	out, errs := os.Stdout, os.Stderr
	defer func() {
		os.Stdout, os.Stderr = out, errs
		log.SetOutput(errs)
		debug.SetCrashOutput(nil, debug.CrashOptions{})
	}()
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "journal.txt"), make([]byte, journalMax+1), 0o644)
	p, err := openJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Println("une ligne")
	slog.Info("moteur prêt")
	os.Stdout.Close()
	b, _ := os.ReadFile(p)
	if s := string(b); !strings.HasPrefix(s, "\ufeffune ligne\n") || !strings.Contains(s, "moteur prêt") {
		t.Errorf("journal : %q", s)
	}
	if st, err := os.Stat(filepath.Join(dir, "journal-avant.txt")); err != nil || st.Size() != journalMax+1 {
		t.Error("ancien journal perdu", err)
	}
}
