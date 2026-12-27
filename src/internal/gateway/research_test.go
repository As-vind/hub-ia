package gateway

import (
	"strings"
	"testing"

	"vsollama/internal/chat"
)

func TestQueryFrom(t *testing.T) {
	for _, c := range []struct{ said, question, want string }{
		{"NON", "Raconte une histoire", ""},
		{"CHERCHER: météo Lyon demain", "et demain ?", "météo Lyon demain"},
		{"**CHERCHER :** « prix RTX 6090 »", "combien ?", "prix RTX 6090"},
		{"CHERCHER: NON", "Bonjour", ""},
		{"NON", "Cherche sur Internet le nom du maire de Lyon", "Cherche sur Internet le nom du maire de Lyon"},
		{"NON", "Quelle est la météo aujourd'hui ?", ""},
		{"Bien sûr, voici", "Quelle est la météo aujourd'hui ?", "Quelle est la météo aujourd'hui ?"},
		{"", "Qui est le Premier ministre français ?", "Qui est le Premier ministre français ?"},
		{"", "Raconte la vie d'un roi", ""},
		{"Bien sûr, voici", "Traduis « chat » en anglais", ""},
		{"CHERCHER: les mots à chercher, compréhensibles", "Bonjour", ""},
	} {
		if got := queryFrom(c.said, c.question); got != c.want {
			t.Errorf("%q, %q : %q au lieu de %q", c.said, c.question, got, c.want)
		}
	}
}

// Les pages suivent leur question dans la conversation, jamais une autre.
func TestPromptSources(t *testing.T) {
	ms := []chat.Message{{Role: "user", Content: "a", Length: "normal"}, {Role: "assistant", Content: "b", Sources: []chat.Source{{Title: "T", Text: "extrait"}}},
		{Role: "user", Content: "c", Length: "normal"}, {Role: "assistant"}}
	out, _ := (&Server{}).prompt(ms, view{room: fileRoom})
	first, last := out[1].(map[string]any)["content"].(string), out[3].(map[string]any)["content"].(string)
	if !strings.Contains(first, "extrait") || last != "c" {
		t.Errorf("%q / %q", first, last)
	}
}
