package gateway

import (
	"context"
	"testing"

	"hub-ia/internal/agent"
	"hub-ia/internal/chat"
	"hub-ia/internal/config"
)

// Une demande d'action va à l'agent sur ce PC, jamais quand elle vient d'un autre appareil.
func TestAwayNeverActs(t *testing.T) {
	store, err := chat.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ag, err := agent.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Chats: store, Agent: ag, Cfg: &config.Config{}}
	id, err := store.Begin("", "m", &chat.Message{Role: "user", Content: "scanne mon réseau", Agent: true}, false, func() {})
	if err != nil {
		t.Fatal(err)
	}
	ask := func(ctx context.Context) bool { return s.research(ctx, id, "m", nil, func(func(*chat.Message)) {}) }
	if !ask(t.Context()) || ask(away(t.Context())) {
		t.Error("sur place :", ask(t.Context()), "d'ailleurs :", ask(away(t.Context())))
	}
}
