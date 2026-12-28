package registry

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hub-ia/internal/hw"
)

// tiny écrit un GGUF minuscule mais valide.
func tiny() []byte {
	var b bytes.Buffer
	n := func(v any) { binary.Write(&b, binary.LittleEndian, v) }
	s := func(x string) { n(uint64(len(x))); b.WriteString(x) }
	b.WriteString("GGUF")
	n(uint32(3))
	n(uint64(1))
	n(uint64(1))
	s("general.architecture")
	n(uint32(8))
	s("llama")
	s("token_embd.weight")
	n(uint32(1))
	n(uint64(64))
	n(uint32(0))
	n(uint64(0))
	b.Write(make([]byte, (32-b.Len()%32)%32))
	b.Write(bytes.Repeat([]byte{1}, 256))
	return b.Bytes()
}

func write(t *testing.T, p string, b []byte) {
	t.Helper()
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func registry(t *testing.T) *Registry {
	r := &Registry{Dir: t.TempDir(), Old: []string{t.TempDir()}, Data: t.TempDir(), LlamaOK: true}
	r.models, r.pending = map[string]*Model{}, map[string]waiting{}
	r.speeds, r.tuned = map[string]map[string]float64{}, map[string]map[string]bool{}
	r.machine, r.kick = hw.Machine{OS: "linux", RAM: 16e9, DiskReal: true}, make(chan struct{}, 1)
	r.look, r.Places, r.Drives = make(chan struct{}, 1), []string{}, []string{}
	return r
}

func (r *Registry) why(name string) string {
	for _, n := range r.Copying() {
		if n.Name == name {
			return n.Why
		}
	}
	return ""
}

// old vieillit un fichier en attente, pour ne pas attendre 30 s.
func (r *Registry) old() {
	for p, w := range r.pending {
		w.since = w.since.Add(-10 * time.Minute)
		r.pending[p] = w
	}
}

func TestReasons(t *testing.T) {
	r, full := registry(t), tiny()
	cutFile, part := filepath.Join(r.Dir, "coupe.gguf"), filepath.Join(r.Dir, "gros-00001-of-00003.gguf")
	write(t, cutFile, full[:len(full)-100])
	write(t, part, full)
	write(t, filepath.Join(r.Dir, "seul-00002-of-00002.gguf"), full)
	write(t, filepath.Join(r.Dir, "poids.bin"), nil)
	os.Truncate(filepath.Join(r.Dir, "poids.bin"), 60e6)
	write(t, filepath.Join(r.Dir, "sans-extension"), full)
	os.Truncate(filepath.Join(r.Dir, "sans-extension"), 60e6)
	r.scan(false)
	if !r.scan(false) {
		t.Error("un fichier récent doit être revu vite")
	}
	for name, want := range map[string]string{"coupe.gguf": whyCopy, "gros-00001-of-00003.gguf": "partie 2 sur 3", "seul-00002-of-00002.gguf": "partie 1 sur 2",
		"poids.bin": "GGUF", "sans-extension": "renommez"} {
		if got := r.why(name); !strings.Contains(got, want) {
			t.Errorf("%s : %q", name, got)
		}
	}
	r.old()
	if r.scan(false) || r.why("coupe.gguf") != whyCut {
		t.Errorf("fichier coupé : %q", r.why("coupe.gguf"))
	}
	write(t, cutFile, full) // téléchargement repris, partie ajoutées : pris sans redémarrage
	for _, n := range []string{"gros-00002-of-00003.gguf", "gros-00003-of-00003.gguf"} {
		write(t, filepath.Join(r.Dir, n), full)
	}
	r.scan(false)
	r.scan(false)
	if r.Get("coupe") == nil || r.Get("gros") == nil {
		t.Errorf("non repris : %v", r.Copying())
	}
}

func TestLocked(t *testing.T) {
	locked = func(string) bool { return true }
	defer func() { locked = beingWritten }()
	r, p := registry(t), ""
	p = filepath.Join(r.Dir, "m.gguf")
	hole := append(tiny(), make([]byte, 1<<20)...)
	write(t, p, hole)
	r.scan(false)
	r.scan(false)
	if r.why("m.gguf") != whyCopy {
		t.Error(r.Copying())
	}
	r.old()
	if r.scan(false); r.why("m.gguf") != whyOpen || r.Get("m") != nil {
		t.Error("fin pas encore écrite :", r.Copying())
	}
	write(t, p, append(tiny(), bytes.Repeat([]byte{7}, 1<<20)...))
	r.scan(false)
	r.old()
	if r.scan(false); r.Get("m") == nil {
		t.Error("complet mais gardé ouvert :", r.Copying())
	}
}

func TestOldFolder(t *testing.T) {
	r := registry(t)
	write(t, filepath.Join(r.Old[0], "ancien.gguf"), tiny())
	write(t, filepath.Join(r.Dir, "neuf.gguf"), tiny())
	r.scan(true)
	m := r.Get("ancien")
	if m == nil || m.Link || r.Get("neuf") == nil {
		t.Fatalf("%+v %v", m, r.List())
	}
	if err := r.Remove(m); err != nil {
		t.Error(err)
	}
	if !exists(filepath.Join(r.Dir, "neuf.gguf")) || exists(m.Path) {
		t.Error("mauvais fichier effacé")
	}
	if _, err := os.Stat(r.Old[0]); err != nil {
		t.Error("le dossier lui-même est effacé")
	}
}

// Un téléchargement voisin qui écrit sans arrêt ne doit pas cacher un modèle.
func TestNoisyFolder(t *testing.T) {
	r := registry(t)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	if err := r.Start(ctx, r.machine); err != nil {
		t.Fatal(err)
	}
	noise, err := os.Create(filepath.Join(r.Dir, "bruit.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer noise.Close()
	write(t, filepath.Join(r.Dir, "m.gguf"), tiny())
	for end := time.Now().Add(12 * time.Second); r.Get("m") == nil; time.Sleep(100 * time.Millisecond) {
		noise.WriteString("x")
		if time.Now().After(end) {
			t.Fatal("jamais vu")
		}
	}
}
