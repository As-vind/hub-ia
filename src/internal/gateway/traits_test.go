package gateway

import (
	"strings"
	"testing"

	"hub-ia/internal/gguf"
	"hub-ia/internal/registry"
	"hub-ia/internal/router"
)

func TestTraits(t *testing.T) {
	for _, c := range []struct {
		m    registry.Model
		want string
	}{
		{registry.Model{ID: "Qwen3-Coder-30B-Q4", Vision: true, Decision: router.Decision{Measured: 30, High: 2}}, "voit les photos, fait pour programmer, rapide"},
		{registry.Model{ID: "Qwen3.5-4B", GGUF: &gguf.Info{Thinks: true}, Decision: router.Decision{Low: 6, High: 10}}, "sait réfléchir, vitesse moyenne"},
		{registry.Model{ID: "modele", GGUF: &gguf.Info{Name: "StarCoder2 7B"}, Decision: router.Decision{Measured: 1}}, "fait pour programmer, lent sur ce PC"},
		{registry.Model{ID: "Decoder-unicode-7B"}, ""},
		{registry.Model{ID: "voix", Speech: true}, "lit à voix haute"},
	} {
		if got := strings.Join(traits(&c.m), ", "); got != c.want {
			t.Errorf("%s : %q au lieu de %q", c.m.ID, got, c.want)
		}
	}
}
