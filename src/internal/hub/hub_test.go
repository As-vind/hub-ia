package hub

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func sum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func wait(t *testing.T, d *Downloads, want string) Job {
	t.Helper()
	for range 400 {
		if l := d.List(); len(l) == 1 && l[0].Status == want {
			return l[0]
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("jamais %s : %+v", want, d.List())
	return Job{}
}

// Un faux Hugging Face : la fiche sur un serveur, les fichiers sur un autre, comme en vrai.
func TestDownload(t *testing.T) {
	big := bytes.Repeat([]byte("0123456789abcdef"), 300_000)
	var hits, leaked atomic.Int32
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			leaked.Add(1)
		}
		if hits.Add(1) == 1 { // première connexion coupée au tiers
			w.Header().Set("Content-Length", fmt.Sprint(len(big)))
			w.Write(big[:len(big)/3])
			return
		}
		http.ServeContent(w, r, "x", time.Time{}, bytes.NewReader(big))
	}))
	defer cdn.Close()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer hf_secret" {
			w.WriteHeader(401)
			return
		}
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/models/a/m/tree/"):
			if r.URL.Query().Get("cursor") == "" {
				w.Header().Set("Link", fmt.Sprintf(`<http://%s%s?recursive=true&cursor=2>; rel="next"`, r.Host, r.URL.Path))
				json.NewEncoder(w).Encode([]any{map[string]any{"type": "file", "path": "m-Q4_K_M.gguf", "size": len(big), "lfs": map[string]any{"oid": sum(big), "size": len(big)}},
					map[string]any{"type": "file", "path": "../../evil.gguf", "size": 1}})
				return
			}
			json.NewEncoder(w).Encode([]any{map[string]any{"type": "file", "path": "mmproj-F16.gguf", "size": len(big), "lfs": map[string]any{"oid": sum(big), "size": len(big)}}})
		case r.URL.Path == "/api/models/a/m":
			w.Write([]byte(`{"id":"a/m","sha":"abc","gguf":{"architecture":"qwen3","total":10}}`))
		case strings.HasPrefix(r.URL.Path, "/a/m/resolve/abc/"):
			http.Redirect(w, r, cdn.URL+"/blob", 302)
		default:
			w.WriteHeader(404)
		}
	}))
	defer api.Close()

	c := New(api.URL, t.TempDir())
	if _, _, err := c.Repo(context.Background(), "a/m"); err == nil || !strings.Contains(err.Error(), "licence") {
		t.Fatalf("accès refusé mal expliqué : %v", err)
	}
	if err := c.SetToken(" hf_secret\n"); err != nil {
		t.Fatal(err)
	}
	r, files, err := c.Repo(context.Background(), "a/m")
	if err != nil || len(files) != 2 {
		t.Fatalf("%v %+v", err, files)
	}
	vs, extra := Variants(r.ID, files)
	if len(vs) != 1 || vs[0].Quant != "Q4_K_M" || len(extra) != 1 {
		t.Fatalf("%+v %+v", vs, extra)
	}
	models := t.TempDir()
	d := &Downloads{Hub: c, Models: models}
	d.Start()
	if _, err := d.Add("a/m", r.SHA, vs[0].Name, "", append(vs[0].Files, extra...)); err != nil {
		t.Fatal(err)
	}
	wait(t, d, "done")
	for _, n := range []string{"m-Q4_K_M.gguf", "mmproj-F16.gguf"} {
		if b, err := os.ReadFile(filepath.Join(models, "m-Q4_K_M", n)); err != nil || !bytes.Equal(b, big) {
			t.Errorf("%s : %v", n, err)
		}
	}
	if left, _ := os.ReadDir(filepath.Join(models, ".downloads")); len(left) != 0 {
		t.Errorf("restes : %v", left)
	}
	if leaked.Load() > 0 {
		t.Error("le jeton est parti vers le serveur de fichiers")
	}
}

func TestPauseRestartCorrupt(t *testing.T) {
	body := bytes.Repeat([]byte("x1"), 1<<20)
	var slow atomic.Bool
	slow.Store(true)
	var from atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		from.Store(r.Header.Get("Range"))
		if slow.Load() {
			w.Header().Set("Content-Length", fmt.Sprint(len(body)))
			w.Write(body[:1<<20])
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		http.ServeContent(w, r, "x", time.Time{}, bytes.NewReader(body))
	}))
	defer srv.Close()
	models := t.TempDir()
	d := &Downloads{Hub: New(srv.URL, t.TempDir()), Models: models}
	d.Start()
	id, err := d.Add("a/m", "main", "m", "", []File{{"m.gguf", int64(len(body)), sum(body)}})
	if err != nil {
		t.Fatal(err)
	}
	for range 200 {
		if l := d.List(); l[0].Done >= 1<<20 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := d.Pause(id); err != nil {
		t.Fatal(err)
	}
	// Redémarrage de VsOllama : la pause est retenue, puis la reprise part du milieu.
	d = &Downloads{Hub: d.Hub, Models: models}
	d.Start()
	wait(t, d, "paused")
	slow.Store(false)
	if err := d.Resume(id); err != nil {
		t.Fatal(err)
	}
	wait(t, d, "done")
	if from.Load() != "bytes=1048576-" {
		t.Errorf("reprise depuis %v", from.Load())
	}
	// Un contenu faux n'arrive jamais dans le dossier des modèles.
	d.Remove(id)
	if _, err := d.Add("a/m", "main", "faux", "", []File{{"m.gguf", int64(len(body)), sum([]byte("autre"))}}); err != nil {
		t.Fatal(err)
	}
	if j := wait(t, d, "error"); !strings.Contains(j.Error, "contenu différent") {
		t.Error(j.Error)
	}
	if _, err := os.Stat(filepath.Join(models, "faux")); err == nil {
		t.Error("fichier corrompu installé")
	}
}

func TestParseID(t *testing.T) {
	for in, want := range map[string]string{"a/b-1.5": "a/b-1.5", "https://huggingface.co/a/b/tree/main": "a/b", "b": "", "a/../c": "", "a/..": ""} {
		if id, ok := ParseID(in); ok != (want != "") || ok && id != want {
			t.Errorf("%s : %s %v", in, id, ok)
		}
	}
}
