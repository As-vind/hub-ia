package gateway

import (
	"fmt"
	"strings"
	"testing"

	"hub-ia/internal/chat"
)

func TestThinks(t *testing.T) {
	q := func(s, r string) *chat.Message { return &chat.Message{Content: s, Reflect: r} }
	for _, c := range []struct {
		m     *chat.Message
		speed float64
		want  bool
	}{
		{q("Bonjour", "auto"), 20, false},
		{q("Capitale de la France ?", "auto"), 20, false},
		{q("Résous cette équation : 3x + 2 = 11", "auto"), 20, true},
		{q("Pourquoi mon script plante ?", "auto"), 20, true},
		{q("Pourquoi le ciel est bleu ?", "auto"), 20, false},
		{q("Résous cette équation : 3x + 2 = 11", "auto"), 2, false},
		{q("Résous cette équation : 3x + 2 = 11", "never"), 20, false},
		{q("Bonjour", "always"), 2, true},
		{nil, 0, false},
	} {
		if got := thinks(c.m, c.speed); got != c.want {
			t.Errorf("%+v à %.0f tok/s : %v", c.m, c.speed, got)
		}
	}
}

func TestReads(t *testing.T) {
	var b strings.Builder
	b.WriteString("Contrat de location, en-tête.\n")
	for i := range 2000 {
		fmt.Fprintf(&b, "Clause %d : texte ordinaire sans intérêt particulier pour la question.\n", i)
		if i == 1500 {
			b.WriteString("Le dépôt de garantie s'élève à 742 euros, restitué sous deux mois.\n")
		}
	}
	text := b.String()
	got, cut := reads(text, "Quel est le montant de la garantie ?", 8000, false)
	if !cut || len(got) > 8300 || !strings.Contains(got, "742 euros") || !strings.HasPrefix(got, "Contrat") || !strings.Contains(got, "[…]") {
		t.Errorf("passages : %d octets, coupé %v", len(got), cut)
	}
	for _, ask := range []string{"Résume ce contrat", "Liste les clauses", ""} {
		if got, cut := reads(text, ask, 8000, false); cut || got != text {
			t.Errorf("%q doit tout lire", ask)
		}
	}
	if _, cut := reads(text, "garantie ?", 8000, true); cut {
		t.Error("« Tout lire » ignoré")
	}
	long := strings.Repeat("mot sans fin de ligne ", 3000)
	if got := passages(long, "autre", 5000); len(got) > 5100 || !strings.HasPrefix(long, got[:200]) {
		t.Errorf("texte d'un seul tenant : %d", len(got))
	}
}

func TestLooping(t *testing.T) {
	ok := "Voici la réponse. "
	if at := looping(ok + strings.Repeat("Je ne sais pas quoi dire de plus. ", 40)); at < 0 || at > len(ok)+80 {
		t.Errorf("boucle non vue : %d", at)
	}
	var table strings.Builder
	for i := range 200 {
		fmt.Fprintf(&table, "| ligne %d | valeur %d |\n", i, i*7)
	}
	for _, s := range []string{table.String(), strings.Repeat("-", 3000), strings.Repeat("| 0 | 0 |\n", 300), "court", strings.Repeat("Refrain de la chanson, bis. ", 4)} {
		if at := looping(s); at >= 0 {
			t.Errorf("fausse boucle dans %.40q", s)
		}
	}
}

func TestDedupe(t *testing.T) {
	same := "La même phrase assez longue pour compter dans deux pages différentes."
	l := []chat.Source{{Text: "Accepter les cookies\n" + same}, {Text: same + "\nUn fait nouveau."}}
	dedupe(l)
	if l[0].Text != same || l[1].Text != "Un fait nouveau." {
		t.Errorf("%q", l)
	}
}

// Un même fichier joint deux fois n'est donné qu'une fois, et la consigne suit le réglage.
func TestPromptOnce(t *testing.T) {
	f := []chat.File{{Name: "a.txt", Text: "contenu unique"}}
	ms := []chat.Message{{Role: "user", Content: "un", Files: f}, {Role: "assistant", Content: "r"}, {Role: "user", Content: "deux", Files: f}, {Role: "assistant"}}
	out, _ := (&Server{}).prompt(ms, view{room: fileRoom})
	all := fmt.Sprint(out)
	if strings.Count(all, "contenu unique") != 1 || out[0].(map[string]any)["role"] != "system" {
		t.Error(all)
	}
}

func TestDevelops(t *testing.T) {
	for _, c := range []struct {
		text, length string
		want         bool
	}{
		{"justement il faut que tu me donnes les guerres en cours et ceux qui se passent cette nuit", "", true},
		{"Peux-tu me donner des infos du jour ?", "", true},
		{"Quelles sont les actualités ?", "normal", true},
		{"Explique-moi l’inflation", "", true},
		{"Décris la situation au Soudan", "", true},
		{"Quelles sont les actualités ?", "short", false},
		{"Les actualités en deux phrases", "", false},
		{"Bonjour, comment ça va ?", "", false},
		{"Bonjour, comment ça va ?", "long", false},
		{"Quelle est la capitale du Pérou ?", "", false},
		{"Quelle est la capitale du Pérou ?", "long", true},
		{"Traduis : pourquoi pas demain", "", false},
		{"Écris un poème sur la guerre", "", false},
	} {
		if got := develops(&chat.Message{Content: c.text, Length: c.length}); got != c.want {
			t.Errorf("%q (%s) : %v", c.text, c.length, got)
		}
	}
	for _, w := range []string{wish(&chat.Message{Content: "les infos du jour", Voice: true}), wish(&chat.Message{Content: "quelle heure est-il", Voice: true})} {
		if !strings.Contains(w, "écoutée") {
			t.Error(w)
		}
	}
}
