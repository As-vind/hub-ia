package gateway

import (
	"strings"
	"testing"

	"hub-ia/internal/chat"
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
		{"NON", "Donne-moi les actualités", "Donne-moi les actualités"},
		{"NON", "Quelles sont les guerres en cours ?", "Quelles sont les guerres en cours ?"},
		{"NON", "Raconte la guerre de Cent Ans", ""},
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

func TestOrders(t *testing.T) {
	for q, want := range map[string]bool{
		"Lance la commande ipconfig":                           true,
		"Peux-tu lancer un script dans mon dossier ?":          true,
		"scanne mon réseau":                                    true,
		"Exécute ping 192.168.1.1":                             true,
		"Comment lancer une commande PowerShell ?":             false,
		"Explique ce que fait le script qui lance le serveur":  false,
		"Lance-toi dans une histoire de pirates":               false,
		"Raconte la vie d'un serveur de restaurant à la plage": false,
	} {
		if got := orders.MatchString(q); got != want {
			t.Errorf("%q : %v", q, got)
		}
	}
	for q, want := range map[string]bool{"Comment vider la corbeille de Windows ?": true, "Explique-moi comment on peut changer mon IP": true, "comment faire pour scanner un réseau": true,
		"Vide la corbeille": false, "Comment va mon disque ?": false} {
		if got := howto.MatchString(q); got != want {
			t.Errorf("%q : %v", q, got)
		}
	}
	for said, want := range map[string]bool{"AGIR": true, "**AGIR**": true, "NON": false, "Il faut agir vite": false, "CHERCHER: agir": false} {
		if got := acts.MatchString(said); got != want {
			t.Errorf("%q : %v", said, got)
		}
	}
}

// L'agent relit les échanges précédents, sans la réponse qu'il est en train de faire.
func TestAgentHistory(t *testing.T) {
	out := agentHistory([]chat.Message{{Role: "user", Content: "liste mes fichiers"}, {Role: "assistant", Content: "a.txt, b.txt"},
		{Role: "user", Content: "lis le deuxième", Files: []chat.File{{Name: "n.txt", Text: "joint"}}}, {Role: "assistant", Content: "début"}})
	if len(out) != 3 || out[1]["content"] != "a.txt, b.txt" || !strings.Contains(out[2]["content"].(string), "joint") {
		t.Fatalf("%v", out)
	}
}
