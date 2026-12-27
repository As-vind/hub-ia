package gateway

import (
	"fmt"
	"strings"
	"testing"

	"vsollama/internal/chat"
	"vsollama/internal/config"
)

// Rien n'est reformulé : chaque passage rendu existe tel quel, le fait demandé y est, et la
// part annoncée est juste.
func TestRecall(t *testing.T) {
	filler := strings.Repeat("Le toilettage demande une brosse douce et de la patience. ", 60)
	fact := "Le rappel du vaccin contre la rage est prévu le 14 mars 2027 chez le docteur Petit."
	ms := []chat.Message{
		{Role: "user", Content: "Mon chien Biscuit a 7 ans, allergique au poulet."}, {Role: "assistant", Content: filler + "\n" + fact + "\n" + filler},
		{Role: "user", Content: "Et le brossage ?"}, {Role: "assistant", Content: filler}}
	text, read, total := recall(ms, "Quand est le rappel du vaccin ?", 3000)
	if !strings.Contains(text, fact) || !strings.Contains(text, "7 ans, allergique au poulet") || !strings.Contains(text, "[…]") {
		t.Error(text)
	}
	if read > 3000 || read >= total || percent(read, total) != read*100/total {
		t.Errorf("%d lus sur %d", read, total)
	}
	src := ms[1].Content + ms[0].Content + ms[2].Content + ms[3].Content
	for _, part := range strings.Split(text, "[…]") {
		for _, l := range strings.Split(part, "\n") {
			l = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(l, "Personne : "), "Assistant : "))
			if !strings.Contains(src, l) {
				t.Errorf("altéré : %q", l)
			}
		}
	}
	if all, read, total := recall(ms, "", 1e6); read != total || strings.Contains(all, "[…]") {
		t.Error("tout tenait")
	}
}

func TestTidy(t *testing.T) {
	for in, want := range map[string]string{
		"Bien sûr ! Il pèse 12 kg.\n\nN'hésitez pas à me poser d'autres questions !": "Il pèse 12 kg.",
		"Absolument aucun risque : 3 mg suffisent.":                                  "Absolument aucun risque : 3 mg suffisent.",
		"Madame,\nN'hésitez pas à me contacter.\nCordialement, Zoé":                  "Madame,\nN'hésitez pas à me contacter.\nCordialement, Zoé",
		"Bien sûr que non ! Jamais.":                                                 "Bien sûr que non ! Jamais.",
		"Certainement pas ! C'est toxique.":                                          "Certainement pas ! C'est toxique.",
		"Prenez 2 cachets.\nSi vous avez des douleurs, arrêtez.":                     "Prenez 2 cachets.\nSi vous avez des douleurs, arrêtez.",
	} {
		if got := tidy(in); got != want {
			t.Errorf("%q", got)
		}
	}
}

func TestPromptPast(t *testing.T) {
	s := &Server{Cfg: &config.Config{DataDir: t.TempDir()}}
	ms := []chat.Message{{Role: "user", Content: "ancien"}, {Role: "assistant", Content: "vieux"}, {Role: "user", Content: "question"}, {Role: "assistant"}}
	out, got := s.prompt(ms, view{drop: 2, past: 1000, room: fileRoom})
	q := fmt.Sprint(out[1])
	if len(out) != 2 || !strings.Contains(q, "Personne : ancien\nAssistant : vieux") || !strings.Contains(q, "Question : question") || got.past != got.pasts {
		t.Errorf("%v %+v", out, got)
	}
}

// Une question sur une autre partie d'un fichier donné plus haut la retrouve, et le manque se voit.
func TestPromptLaterFileQuestion(t *testing.T) {
	line := strings.Repeat("Article ordinaire sans intérêt particulier. ", 20) + "\n"
	text := strings.Repeat(line, 20) + "La caution est de 742 euros.\n" + strings.Repeat(line, 20) + "Le préavis dure trois mois.\n" + strings.Repeat(line, 20)
	ms := []chat.Message{{Role: "user", Content: "Quel préavis ?", Files: []chat.File{{Name: "bail.txt", Text: text}}}, {Role: "assistant", Content: "Trois mois."}, {Role: "user", Content: "Et la caution ?"}, {Role: "assistant"}}
	out, got := (&Server{}).prompt(ms, view{room: 4000})
	if !strings.Contains(fmt.Sprint(out), "742 euros") || !got.cut || percent(got.file, got.files) >= 100 {
		t.Errorf("%+v", got)
	}
}

func TestOlder(t *testing.T) {
	var ms []chat.Message
	for range 6 {
		ms = append(ms, chat.Message{Role: "user", Content: strings.Repeat("a", 100)}, chat.Message{Role: "assistant", Content: strings.Repeat("b", 900)})
	}
	if a, b, c := older(ms, 0, 0, 1e6), older(ms, 0, 0, 2500), older(ms, 0, 0, 10); a != 0 || b != 6 || c != 10 {
		t.Error(a, b, c)
	}
}

func TestStrays(t *testing.T) {
	long := strings.Repeat("Le vélo a besoin d'un entretien régulier de la chaîne. ", 40)
	var ms []chat.Message
	for range 4 {
		ms = append(ms, chat.Message{Role: "user", Content: "Mon vélo grince"}, chat.Message{Role: "assistant", Content: long})
	}
	ask := func(s string) bool {
		return strays(append(append([]chat.Message{}, ms...), chat.Message{Role: "user", Content: s}, chat.Message{Role: "assistant"}))
	}
	if !ask("Quelle recette de gâteau au chocolat facile ?") {
		t.Error("nouveau sujet non vu")
	}
	for _, s := range []string{"Et pour la pluie, quelle huile prendre ?", "Comment nettoyer la chaîne rapidement ?", "Merci beaucoup !"} {
		if ask(s) {
			t.Errorf("%q suit la conversation", s)
		}
	}
	ms = ms[:4]
	if ask("Quelle recette de gâteau au chocolat facile ?") {
		t.Error("conversation courte : rien à gagner")
	}
}
