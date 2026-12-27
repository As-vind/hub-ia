package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Un serveur qui laisse lire /etc/passwd via une traversée de chemin doit être CONFIRMÉ.
func TestProveApacheTraversal(t *testing.T) {
	var methods []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method)
		if strings.Contains(r.RequestURI, "passwd") {
			w.WriteHeader(200)
			w.Write([]byte("root:x:0:0:root:/root:/bin/bash\ndaemon:x:1:1:"))
			return
		}
		w.WriteHeader(404)
	}))
	defer srv.Close()
	host, portStr := hostPort(t, srv.URL)
	port, _ := strconv.Atoi(portStr)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if !proveApacheTraversal(ctx, host, port) {
		t.Fatal("la traversée aurait dû être prouvée")
	}
	for _, m := range methods {
		if m != "GET" {
			t.Errorf("requête non lecture : %s", m)
		}
	}
	// confirmVulns doit marquer la trouvaille comme confirmée.
	s := &svc{port: port, name: "http", product: "Apache", version: "2.4.49",
		vulns: []string{"CVE-2021-41773 / CVE-2021-42013 — risque critique — version correspondante, à confirmer ; correction : mettre Apache httpd en 2.4.51 ou plus récent"}}
	confirmVulns(ctx, host, s)
	if !strings.Contains(s.vulns[0], proveMark) {
		t.Errorf("devrait être marqué confirmé :\n%s", s.vulns[0])
	}
}

// Un serveur sain (pas de traversée) ne doit PAS être confirmé.
func TestProveApacheTraversalSafe(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(404) // rien ne ressort
	}))
	defer srv.Close()
	host, portStr := hostPort(t, srv.URL)
	port, _ := strconv.Atoi(portStr)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if proveApacheTraversal(ctx, host, port) {
		t.Fatal("un serveur sain ne doit pas être confirmé vulnérable")
	}
}
