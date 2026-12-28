package gateway

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHome(t *testing.T) {
	_, lan, _ := net.ParseCIDR("198.51.100.0/24")
	for ip, want := range map[string]bool{"127.0.0.1": true, "192.168.1.7": true, "10.0.0.2": true, "fe80::1": true, "198.51.100.9": true, "8.8.8.8": false, "2001:4860::1": false} {
		if home(net.ParseIP(ip), []*net.IPNet{lan}) != want {
			t.Error(ip)
		}
	}
}

// Depuis un autre appareil : la page oui, ce qui touche à ce PC non.
func TestOtherDevice(t *testing.T) {
	h := (&Server{}).Handler()
	ask := func(method, path, from string) int {
		r := httptest.NewRequest(method, path, strings.NewReader("{}"))
		r.Host, r.RemoteAddr = "192.168.1.20:8888", from
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if c := ask("GET", "/", "10.254.253.252:5000"); c != http.StatusOK {
		t.Error("page :", c)
	}
	if c := ask("GET", "/", "8.8.8.8:5000"); c != http.StatusForbidden {
		t.Error("Internet :", c)
	}
	for _, p := range []string{"POST /vs/agent", "GET /vs/agent", "POST /vs/agent/keyscan", "POST /vs/models/remove", "POST /vs/hub/token", "POST /vs/savoir/clear", "POST /vs/chats/x/approve", "POST /vs/chats/x/delete", "POST /vs/folder", "POST /vs/quit", "POST /vs/journal", "POST /vs/update/apply"} {
		m, path, _ := strings.Cut(p, " ")
		if c := ask(m, path, "10.254.253.252:5000"); c != http.StatusForbidden {
			t.Error(p, c)
		}
	}
}

func TestVacant(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(l.Addr().String())
	if vacant("0.0.0.0:"+port) == nil {
		t.Error("port pris sur ce PC, vu libre")
	}
	l.Close()
	if err := vacant("0.0.0.0:" + port); err != nil {
		t.Error(err)
	}
}
