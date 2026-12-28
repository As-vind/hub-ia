package gateway

import (
	"regexp"

	"hub-ia/internal/registry"
)

// coder reconnaît un modèle entraîné pour programmer : ses auteurs le disent dans son nom.
var coder = regexp.MustCompile(`(?i)(?:^|[^a-z])(?:(?:star|wizard|open|magi|deepseek|granite)?coder|code|codestral|devstral|codellama|codegemma|codeqwen)(?:[^a-z]|$)`)

// traits dit en quelques mots à quoi un modèle est bon, à côté de son nom. Seulement ce que
// ses fichiers ou une mesure permettent d'affirmer : un modèle ajouté demain les reçoit aussi.
func traits(m *registry.Model) []string {
	out := []string{}
	if m.Speech {
		return append(out, "lit à voix haute")
	}
	if m.Vision {
		out = append(out, "voit les photos")
	}
	if coder.MatchString(m.ID) || m.GGUF != nil && coder.MatchString(m.GGUF.Name) {
		out = append(out, "fait pour programmer")
	}
	if m.GGUF != nil && m.GGUF.Thinks {
		out = append(out, "sait réfléchir")
	}
	v := m.Decision.Measured
	if v == 0 {
		v = m.Decision.Low // une estimation : la plus prudente
	}
	switch {
	case v >= 15: // plus vite qu'on ne lit
		out = append(out, "rapide")
	case v >= 6:
		out = append(out, "vitesse moyenne")
	case v > 0:
		out = append(out, "lent sur ce PC")
	}
	return out
}
