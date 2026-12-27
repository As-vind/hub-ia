package gateway

import (
	"strings"
	"testing"

	"hub-ia/internal/squeeze"
)

func TestPaper(t *testing.T) {
	good := []string{"Canberra.", "43", "84", "15 - 6 = 9, puis 9 + 4 = 13", "Il arrive à 15 h 30.", "The cat is sleeping on the chair.", "Lent", "Victor Hugo", "Bleu",
		"```json\n{\"ville\": \"Lyon\"}\n```", "```python\ndef carre(x):\n    return x ** 2\n```", "2, 4, 7, 9"}
	for i, a := range good {
		if !paper[i].want.MatchString(strings.ReplaceAll(a, "`", "")) {
			t.Errorf("bonne réponse refusée : %s", a)
		}
		if paper[i].want.MatchString("Je ne sais pas, 143 ou 5.") {
			t.Errorf("mauvaise réponse acceptée : %s", paper[i].ask)
		}
	}
}

func TestSqueezeName(t *testing.T) {
	for in, want := range map[string]string{"qwen-0.5b-fp16": "qwen-0.5b-Q4_K_M", "Mistral-7B.Q8_0": "Mistral-7B-Q4_K_M", "phi": "phi-Q4_K_M"} {
		if got := squeeze.Name(in, "Q4_K_M"); got != want {
			t.Errorf("%s : %s", in, got)
		}
	}
}
