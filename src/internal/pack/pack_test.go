package pack

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"vsollama/internal/hw"
)

func TestChoose(t *testing.T) {
	nv := func(cap, driver float64) hw.GPU { return hw.GPU{Vendor: "NVIDIA", Cap: cap, Driver: driver} }
	for _, c := range []struct {
		name  string
		cards []hw.GPU
		want  string
		why   bool
	}{
		{"deux RTX 30", []hw.GPU{nv(8.6, 591.44), nv(8.6, 591.44)}, "13.5", false},
		{"RTX 50 et GTX 10", []hw.GPU{nv(12, 591.44), nv(6.1, 591.44)}, "12.4", false},
		{"RTX 20", []hw.GPU{nv(7.5, 591.44)}, "12.4", false},
		{"RTX 40, pilote 566", []hw.GPU{nv(8.9, 566.36)}, "12.4", false},
		{"pilote 531", []hw.GPU{nv(8.9, 531.18)}, "", true},
		{"pilote muet", []hw.GPU{nv(0, 0)}, "", true},
		{"AMD", []hw.GPU{{Vendor: "AMD"}}, "", false},
		{"NVIDIA et AMD", []hw.GPU{nv(8.9, 591.44), {Vendor: "AMD"}}, "13.5", false},
	} {
		if b, why := Choose(c.cards); b.Kind != c.want || (why != "") != c.why {
			t.Errorf("%s : %q %q", c.name, b.Kind, why)
		}
	}
}

func TestResumeAndInstall(t *testing.T) {
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, n := range []string{"coli_cuda.dll", "colibri.exe", "../../dehors.dll"} {
		w, _ := z.Create(n)
		w.Write(bytes.Repeat([]byte(n), 50000))
	}
	z.Close()
	h := sha256.Sum256(buf.Bytes())
	cut := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if cut { // première connexion coupée au milieu
			cut = false
			w.Header().Set("Content-Length", "999999")
			w.Write(buf.Bytes()[:200])
			return
		}
		if r.Header.Get("Range") != "bytes=200-" {
			t.Error("pas de reprise :", r.Header.Get("Range"))
		}
		http.ServeContent(w, r, "x.zip", time.Time{}, bytes.NewReader(buf.Bytes()))
	}))
	defer srv.Close()
	d := t.TempDir()
	os.MkdirAll(filepath.Join(d, "colibri"), 0o755)
	os.WriteFile(filepath.Join(d, "colibri", "coli"), []byte("lanceur"), 0o644)
	os.WriteFile(filepath.Join(d, "colibri", "colibri.exe"), []byte("vulkan"), 0o644)
	i := &Installer{Drop: d}
	s := step{File: File{Name: "x.zip", URL: srv.URL, SHA: hex.EncodeToString(h[:]), Size: int64(buf.Len())}, dest: filepath.Join(d, "colibri-cuda"), copy: filepath.Join(d, "colibri")}
	if err := i.run(context.Background(), []step{s}); err == nil {
		t.Fatal("la coupure est passée inaperçue")
	}
	if err := i.run(context.Background(), []step{s}); err != nil {
		t.Fatal(err)
	}
	if !has(s.dest, "coli", 7) || !has(s.dest, "coli_cuda.dll", 0) || has(s.dest, "colibri.exe", 6) || !has(s.copy, "colibri.exe", 6) {
		t.Error("dossier incomplet, ou l'original modifié")
	}
	if left, _ := filepath.Glob(filepath.Join(d, "*.part")); len(left) > 0 {
		t.Error("archive laissée sur le disque")
	}
	s.SHA, s.dest = "00", filepath.Join(d, "autre")
	cut = false
	os.WriteFile(filepath.Join(d, "x.zip.part"), buf.Bytes(), 0o644)
	if err := i.run(context.Background(), []step{s}); err == nil || has(s.dest, "coli_cuda.dll", 0) {
		t.Error("empreinte fausse acceptée")
	}
}
