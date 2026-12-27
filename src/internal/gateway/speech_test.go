package gateway

import (
	"strings"
	"testing"
)

func TestPhrases(t *testing.T) {
	in := strings.Repeat("Une première phrase assez courte. Une autre, avec une virgule, et qui dure plus longtemps ! ", 8) + strings.Repeat("é", 700)
	out := phrases(in, 280)
	for _, p := range out {
		if len(p) > 280 || p == "" || strings.ContainsRune(p, '\uFFFD') {
			t.Errorf("morceau de %d octets : %q", len(p), p)
		}
	}
	squash := func(s string) string { return strings.ReplaceAll(s, " ", "") }
	if squash(strings.Join(out, "")) != squash(in) {
		t.Error("du texte a été perdu")
	}
	if !strings.HasSuffix(out[0], "!") && !strings.HasSuffix(out[0], ".") {
		t.Errorf("coupé hors d'une fin de phrase : %q", out[0])
	}
}

func TestWavHeader(t *testing.T) {
	if h := wavHeader(10, 24000, 1); len(h) != 44 || h[40] != 10 {
		t.Errorf("en-tête WAV : %v", h)
	}
}
