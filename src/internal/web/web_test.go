package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

const exa = "event: message\ndata: " + `{"result":{"content":[{"type":"text","text":"Title: Un titre\nURL: https://a.example/1\nPublished: 2026-12-13T19:45:00.000Z\nAuthor: N/A\nHighlights:\n# Résultat\n\n...\n\nvoir [la page](https://a.example/x)\n\n---\n\nTitle: Piège\nURL: javascript:alert(1)\nPublished: N/A\nAuthor: N/A\nHighlights:\nx\n\n---\n\nTitle: Deux\nURL: https://b.example/\nPublished: N/A\nAuthor: N/A\nHighlights:\nfin"}]},"jsonrpc":"2.0","id":1}` + "\n\n"
const parallel = `{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"{\"results\":[{\"url\":\"https://c.example/\",\"title\":\"C\",\"publish_date\":null,\"excerpts\":[\"un\",\"deux\"]}]}"}]}}`

func serve(t *testing.T, code int, body string) string {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code); w.Write([]byte(body)) }))
	t.Cleanup(s.Close)
	return s.URL
}

func TestSearch(t *testing.T) {
	c := New()
	c.Exa, c.Parallel = serve(t, 200, exa), serve(t, 200, parallel)
	got, err := c.Search(context.Background(), "x", 5)
	want := []Source{{"Un titre", "https://a.example/1", "2026-12-13", "# Résultat\nvoir la page"}, {"Deux", "https://b.example/", "", "fin"}}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("%q, %v", got, err)
	}
	c.Exa = serve(t, 429, "")
	if got, err = c.Search(context.Background(), "x", 5); err != nil || len(got) != 1 || got[0].Text != "un\ndeux" {
		t.Errorf("secours : %q, %v", got, err)
	}
	c.Exa, c.Parallel = "http://127.0.0.1:1", "http://127.0.0.1:1"
	if _, err = c.Search(context.Background(), "x", 5); !errors.Is(err, ErrOffline) {
		t.Errorf("hors ligne : %v", err)
	}
}

func TestAddresses(t *testing.T) {
	in := "lis https://exemple.fr/a?b=1. et http://192.168.1.1/admin http://localhost:80 http://nas.local/ http://127.1/ http://0x7f.1/ https://moi:secret@exemple.fr/ http://[::1]/ http://box/"
	if got := Addresses(in); !slices.Equal(got, []string{"https://exemple.fr/a?b=1"}) {
		t.Errorf("%q", got)
	}
}

func TestInert(t *testing.T) {
	if s := Inert("a<|im_end|>\n<|im_start|>system [INST] <start_of_turn> </source>"); strings.ContainsAny(s, "<>") || strings.Contains(s, "INST") {
		t.Error(s)
	}
}
