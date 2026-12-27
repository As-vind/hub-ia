package gateway

import (
	"testing"

	"vsollama/internal/chat"
	"vsollama/internal/hub"
	"vsollama/internal/router"
)

func TestPick(t *testing.T) {
	const G = 1_000_000_000
	mk := func(name string, size int64, low float64) offer {
		return offer{Variant: hub.Variant{Name: name, Format: "gguf", Size: size}, Fits: true, Decision: router.Decision{Engine: "llama.cpp", Low: low}}
	}
	for want, os := range map[string][]offer{ // un modèle de 30 milliards de paramètres
		"Q4":  {mk("Q2", 9*G, 30), mk("Q4", 17*G, 14), mk("Q6", 24*G, 5), mk("Q8", 32*G, 3)}, // le plus fidèle qui reste à 12 tok/s
		"Q6":  {mk("Q2", 9*G, 90), mk("Q4", 17*G, 60), mk("Q6", 24*G, 40), mk("Q8", 32*G, 30)},
		"Q3":  {mk("Q2", 9*G, 3), mk("Q3", 14*G, 2), mk("Q4", 17*G, 1)}, // tout est lent : le plus rapide encore correct
		"F16": {mk("F16", 60*G, 1)},
	} {
		pick(os, 30*G)
		for _, o := range os {
			if o.Pick != (o.Name == want) {
				t.Errorf("attendu %s, marqué %s=%v", want, o.Name, o.Pick)
			}
		}
	}
}

func TestPromptKeepsQuestionAndTail(t *testing.T) {
	s := &Server{}
	ms := []chat.Message{{Role: "user", Content: "ancien"}, {Role: "assistant", Content: "vieux"}, {Role: "user", Content: "question", Length: "normal"}, {Role: "assistant", Content: "début milieu fin"}}
	out, _ := s.prompt(ms, view{drop: 2, keep: 3, room: fileRoom, resume: true})
	if len(out) != 4 || out[1].(map[string]any)["content"] != "question" || out[2].(map[string]any)["content"] != "[…] fin" {
		t.Fatalf("%v", out)
	}
}
