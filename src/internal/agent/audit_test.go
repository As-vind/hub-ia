package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// webAudit et tlsAudit ne doivent faire que des lectures (GET, handshake TLS) : jamais d'écriture.
func TestWebAuditReadOnly(t *testing.T) {
	var mu sync.Mutex
	var methods []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		methods = append(methods, r.Method)
		mu.Unlock()
		if r.URL.Path == "/robots.txt" {
			w.WriteHeader(200)
			w.Write([]byte("User-agent: *"))
			return
		}
		w.Write([]byte("<html>bonjour</html>")) // aucune en-tête de sécurité posée
	}))
	defer srv.Close()

	host, port := hostPort(t, srv.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := webAudit(ctx, host, port)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "en-têtes de sécurité absents") {
		t.Errorf("devrait signaler des en-têtes de sécurité manquants :\n%s", out)
	}
	if !strings.Contains(out, "/robots.txt") {
		t.Errorf("devrait signaler /robots.txt accessible :\n%s", out)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, m := range methods {
		if m != "GET" {
			t.Errorf("requête non lecture : %s", m)
		}
	}
	if len(methods) == 0 {
		t.Error("aucune requête faite")
	}
}

func TestTLSAuditReadsCert(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	host, port := hostPort(t, srv.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := tlsAudit(ctx, host, port)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, host+":") || !strings.Contains(out, "TLS 1.") {
		t.Errorf("devrait rendre une ligne TLS pour l'hôte :\n%s", out)
	}
}

func hostPort(t *testing.T, raw string) (string, string) {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u.Hostname(), u.Port()
}
