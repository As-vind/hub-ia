package chat

import (
	"os"
	"path/filepath"
	"testing"
)

func reopen(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestArchive(t *testing.T) {
	dir := t.TempDir()
	s := reopen(t, dir)
	id, err := s.Begin("", "m", &Message{Role: "user", Content: "bonjour"}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	s.Update(id, func(m *Message) { m.Status = Done })
	for _, on := range []bool{true, false, true} {
		if err := s.SetArchived(id, on); err != nil {
			t.Fatal(err)
		}
		s = reopen(t, dir)
		if l := s.List(); len(l) != 1 || l[0].Archived != on {
			t.Fatalf("après redémarrage, voulu %v : %+v", on, l)
		}
	}
	if _, err := s.Begin(id, "m", &Message{Role: "user", Content: "suite"}, false, nil); err != nil {
		t.Fatal(err)
	}
	if s.List()[0].Archived {
		t.Error("une conversation reprise doit revenir dans la liste")
	}
	if s.SetArchived("absente", true) != ErrMissing {
		t.Error("conversation absente acceptée")
	}
}

func TestDelete(t *testing.T) {
	dir := t.TempDir()
	s := reopen(t, dir)
	img, err := s.AddImage([]byte("x"), "png")
	if err != nil {
		t.Fatal(err)
	}
	stopped := false
	id, _ := s.Begin("", "m", &Message{Role: "user", Images: []string{img}}, false, func() { stopped = true })
	if err := s.Delete(id); err != nil {
		t.Fatal(err)
	}
	s.Update(id, func(m *Message) { m.Content = "réponse tardive" })
	if !stopped {
		t.Error("la réponse en cours continue")
	}
	for _, p := range []string{filepath.Join(dir, id), filepath.Join(dir, "images", img)} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Error("reste sur le disque :", p)
		}
	}
	if l := reopen(t, dir).List(); len(l) != 0 {
		t.Errorf("revenue après redémarrage : %+v", l)
	}
	if s.Delete(id) != ErrMissing {
		t.Error("deuxième suppression acceptée")
	}
}
