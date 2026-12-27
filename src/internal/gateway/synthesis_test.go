package gateway

import (
	"strings"
	"testing"
)

func TestFaithful(t *testing.T) {
	src := "\nPersonne : Bonjour ! Mon chien Biscuit a 7 ans. Il est allergique au poulet. Budget 1 200 euros." +
		"\nAssistant : Le vaccin est prévu le 14 mars chez le docteur Petit. Ne donnez jamais de chocolat. Les promenades font du bien."
	got := faithful(src, "- Le chien Biscuit a 3 ans.\n- Budget de 1200 euros.\n- Vaccin le 14 mars.\n- Vaccin le 14 mars.\n- Il habite à Lyon.")
	for _, w := range []string{"a 7 ans", "allergique au poulet", "docteur Petit", "jamais de chocolat", "Budget de 1200 euros"} {
		if !strings.Contains(got, w) {
			t.Errorf("perdu : %s\n%s", w, got)
		}
	}
	for _, w := range []string{"3 ans", "Lyon", "Bonjour", "« Budget"} {
		if strings.Contains(got, w) {
			t.Errorf("en trop : %s\n%s", w, got)
		}
	}
	if strings.Count(got, "14 mars") != 2 { // la synthèse, puis la phrase d'origine pour le docteur
		t.Error(got)
	}
}
