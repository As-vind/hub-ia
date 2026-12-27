package update

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"2.1.0", "2.0.9", true}, {"2.10.0", "2.9.0", true}, {"2.0.0", "2.0.0", false}, {"1.9.9", "2.0.0", false}, {"2.2.0-beta", "2.1.0", false}, {"", "2.0.0", false}} {
		if Newer(c.a, c.b) != c.want {
			t.Error(c)
		}
	}
}

func TestUpdate(t *testing.T) {
	body := []byte("nouveau programme")
	h := sha256.Sum256(body)
	good := "sha256:" + hex.EncodeToString(h[:])
	for _, c := range []struct{ name, tag, digest, err string }{
		{"bonne", "v2.1.0", good, ""},
		{"abîmée", "v2.1.0", "sha256:" + strings.Repeat("0", 64), "pas celui publié"},
		{"sans empreinte", "v2.1.0", "", "vérifiable"},
		{"déjà à jour", "v2.0.0", good, "aucune mise à jour"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var srv *httptest.Server
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasPrefix(r.URL.Path, "/moi/hub-ia/releases/download/") {
					w.Write(body)
					return
				}
				json.NewEncoder(w).Encode(map[string]any{"tag_name": c.tag, "assets": []asset{{Asset, int64(len(body)), c.digest, srv.URL + "/moi/hub-ia/releases/download/" + c.tag + "/hub-ia.exe"}}})
			}))
			defer srv.Close()
			exe := filepath.Join(t.TempDir(), "hub-ia.exe")
			os.WriteFile(exe, []byte("ancien"), 0o755)
			again := make(chan bool, 1)
			u := &Updater{Repo: "moi/hub-ia", Version: "2.0.0", Exe: exe, API: srv.URL, Site: srv.URL, Restart: func() { again <- true }}
			if err := u.Check(t.Context()); err != nil {
				t.Fatal(err)
			}
			err := u.Apply()
			msg := ""
			if err != nil {
				msg = err.Error()
			} else {
				for end := time.Now().Add(5 * time.Second); u.State().Status == "downloading" && time.Now().Before(end); {
					time.Sleep(10 * time.Millisecond)
				}
				msg = u.State().Error
			}
			got, _ := os.ReadFile(exe)
			if c.err != "" {
				if !strings.Contains(msg, c.err) || string(got) != "ancien" {
					t.Errorf("%q %q", msg, got)
				}
				return
			}
			if msg != "" || string(got) != string(body) {
				t.Errorf("%q %q", msg, got)
			}
			select {
			case <-again:
			case <-time.After(5 * time.Second):
				t.Error("pas de redémarrage")
			}
		})
	}
}

func TestLocal(t *testing.T) {
	for in, want := range map[string]string{"0.0.0.0:1": "127.0.0.1:1", ":1": "127.0.0.1:1", "192.168.1.2:1": "192.168.1.2:1"} {
		if Local(in) != want {
			t.Error(in, Local(in))
		}
	}
}
