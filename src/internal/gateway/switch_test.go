package gateway

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"hub-ia/internal/chat"
	"hub-ia/internal/config"
	"hub-ia/internal/engine"
	"hub-ia/internal/registry"
)

// Changer de modèle dans une conversation : le moteur reçoit bien le nouveau nom, avec tout
// l'historique, et la réponse porte le nom de celui qui l'a écrite.
func TestSwitchModel(t *testing.T) {
	var mu sync.Mutex
	var asked []string
	var bodies []string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			io.WriteString(w, "{}")
			return
		}
		b, _ := io.ReadAll(r.Body)
		var q struct{ Model string }
		json.Unmarshal(b, &q)
		mu.Lock()
		asked, bodies = append(asked, q.Model), append(bodies, string(b))
		mu.Unlock()
		fmt.Fprintf(w, "data: {\"model\":%q,\"choices\":[{\"delta\":{\"content\":\"ici %s\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", q.Model, q.Model)
	}))
	defer up.Close()
	store, err := chat.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{OllamaURL: up.URL, DataDir: t.TempDir()}
	s := &Server{Chats: store, Cfg: cfg, Reg: &registry.Registry{}, Engines: engine.New(cfg.DataDir, time.Minute, 0)}
	h := s.Handler()
	id := ""
	for i, model := range []string{"ollama/ancien", "ollama/nouveau", "ollama/ancien"} {
		b, _ := json.Marshal(map[string]any{"chat": id, "model": model, "text": fmt.Sprint("question ", i)})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", "http://localhost/vs/send", strings.NewReader(string(b))))
		var o struct{ Chat string }
		if json.Unmarshal(w.Body.Bytes(), &o); w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
		id = o.Chat
		s.runs.Wait()
		_, m, _ := store.Last(id)
		want := strings.TrimPrefix(model, "ollama/")
		if m.Status != chat.Done || m.Model != model || m.Engine == "" || m.Content != "ici "+want || asked[len(asked)-1] != want {
			t.Errorf("%s : %+v, demandés au moteur %v", model, m, asked)
		}
	}
	if last := bodies[len(bodies)-1]; !strings.Contains(last, "question 0") || !strings.Contains(last, "ici nouveau") {
		t.Error("historique perdu :", last)
	}
}

// Poursuivre avec un autre modèle garde le nom de celui qui a écrit le début.
func TestResumeWithAnother(t *testing.T) {
	store, _ := chat.Open(t.TempDir())
	id, _ := store.Begin("", "a", &chat.Message{Role: "user", Content: "q"}, false, func() {})
	store.Update(id, func(m *chat.Message) { m.Content, m.Status = "début", chat.Stopped })
	store.Begin(id, "b", nil, true, func() {})
	if _, m, _ := store.Last(id); m.Model != "b" || m.Before != "a" {
		t.Errorf("%+v", m)
	}
}

// Le compte de tokens de l'ancien modèle ne sert plus après un changement.
func TestExpected(t *testing.T) {
	ms := []chat.Message{{Role: "user", Content: strings.Repeat("a", 300)}, {Role: "assistant", Content: strings.Repeat("b", 300), Used: 5000},
		{Role: "user", Content: strings.Repeat("c", 300)}, {Role: "assistant", Sources: []chat.Source{{Text: strings.Repeat("d", 3000)}}}}
	if a, b := expected(ms, fileRoom, false), expected(ms, fileRoom, true); a != 6100 || b != 1300 {
		t.Error(a, b)
	}
}
