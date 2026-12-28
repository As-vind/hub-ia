package gateway

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"hub-ia/internal/chat"
	"hub-ia/internal/engine"
)

// Longues conversations : quand tout ne tient plus dans la mémoire du modèle, il relit les
// derniers échanges en entier, et des anciens les passages utiles à la question, mot pour mot.
// S'y ajoute une synthèse contrôlée (synthesis.go). La page dit la part relue.

type piece struct {
	msg       int
	who, text string
	mine      bool // écrit par la personne
}

// recall rend, dans l'ordre et sans rien reformuler, ce qui tient dans n octets : d'abord les
// mots de la personne, puis les passages les plus proches de la question, puis les plus récents.
func recall(ms []chat.Message, ask string, n int) (out string, read, total int) {
	var ps []piece
	add := func(i int, who, text string, mine bool) {
		for _, p := range split(strings.TrimSpace(text)) {
			ps = append(ps, piece{i, who, p, mine})
			total += len(p)
		}
	}
	for i, m := range ms {
		if m.Role == "user" {
			add(i, "Personne", m.Content, true)
			for _, f := range m.Files {
				add(i, "Fichier « "+f.Name+" »", f.Text, false)
			}
			if len(m.Images) > 0 {
				add(i, "Personne", "[photo jointe, non revue]", true)
			}
			continue
		}
		add(i, "Assistant", tidy(m.Content), false)
		for _, f := range m.Sources {
			add(i, "Page « "+f.Title+" »", f.Text, false)
		}
	}
	if len(ps) == 0 || n <= 0 {
		return "", 0, total
	}
	texts := make([]string, len(ps))
	for i, p := range ps {
		texts[i] = p.text
	}
	order := ranked(texts, ask)
	keep := map[int]bool{}
	take := func(i, limit int) {
		if !keep[i] && read+len(ps[i].text) <= limit {
			keep[i] = true
			read += len(ps[i].text)
		}
	}
	for _, i := range order {
		if ps[i].mine {
			take(i, n*6/10)
		}
	}
	for _, i := range order {
		take(i, n)
	}
	var b strings.Builder
	last, who := -1, ""
	for i, p := range ps {
		if !keep[i] {
			continue
		}
		if last != i-1 {
			b.WriteString("\n[…]")
		}
		if last < 0 || ps[last].msg != p.msg || who != p.who {
			b.WriteString("\n" + p.who + " : ")
		}
		b.WriteString(p.text)
		last, who = i, p.who
	}
	if last != len(ps)-1 {
		b.WriteString("\n[…]")
	}
	return strings.TrimSpace(b.String()), read, total
}

var (
	greets = regexp.MustCompile(`(?i)^(?:bien sûr|avec plaisir|(?:quelle )?(?:excellente|très bonne|bonne) question|merci pour (?:votre|ta) question|of course|great question)\s*!\s+`)
	offers = regexp.MustCompile(`(?i)^\W*(?:n'hésite[sz]? pas à (?:me |poser|revenir)|si (?:vous avez|tu as) (?:d'autres|la moindre|des) questions?|j'espère que (?:cela|ça|cette réponse)|(?:voulez-vous|souhaitez-vous|veux-tu|souhaites-tu|aimeriez-vous) que je|je reste à (?:votre|ta) disposition|let me know if|feel free to|i hope this helps|would you like me to)[^\n]*$`)
)

// tidy retire d'une ancienne réponse la formule d'ouverture et la relance finale, rien d'autre.
// Le texte affiché et enregistré ne change pas.
func tidy(s string) string {
	s = strings.TrimSpace(s)
	s = s[len(greets.FindString(s)):]
	if i := strings.LastIndex(s, "\n"); i > 0 && offers.MatchString(s[i+1:]) {
		s = strings.TrimSpace(s[:i])
	}
	return s
}

// older dit combien d'anciens messages ne sont plus donnés en entier pour que la suite tienne
// dans budget octets. La question, avant-dernier message, reste toujours.
func older(ms []chat.Message, from, room, budget int) int {
	n := len(ms) - 2
	for _, f := range ms[n+1].Sources { // les pages trouvées pour la question
		budget -= len(f.Text)
	}
	for i := n; i >= from; i-- {
		budget -= len(ms[i].Content)
		for _, f := range ms[i].Files {
			budget -= min(len(f.Text), room)
		}
		for _, f := range ms[i].Sources {
			budget -= len(f.Text)
		}
		if budget < 0 {
			return max(from, min((i+2)/2*2, n))
		}
	}
	return from
}

// Préférences : quelques lignes que la personne écrit une fois, jointes à chaque conversation.

const prefsMax = 800

func (s *Server) prefsFile() string { return filepath.Join(s.Cfg.DataDir, "preferences.txt") }

func (s *Server) prefs() string {
	if s.Cfg == nil {
		return ""
	}
	b, _ := os.ReadFile(s.prefsFile())
	return string(b)
}

func (s *Server) setPrefs(w http.ResponseWriter, r *http.Request) {
	var q struct{ Text string }
	err := readJSON(w, r, &q)
	if err == nil {
		q.Text = strings.TrimSpace(q.Text)
		if len([]rune(q.Text)) > prefsMax {
			err = &httpError{400, fmt.Sprintf("%d caractères au plus : ces lignes sont relues à chaque conversation", prefsMax)}
		}
	}
	if err == nil {
		err = os.WriteFile(s.prefsFile(), []byte(q.Text), 0o600)
	}
	if err != nil {
		s.failErr(w, r, err)
		return
	}
	reply(w, 200, ok)
}

// opening est le message système d'une conversation : longueur et préférences.
func (s *Server) opening(length string) string {
	var out []string
	if t := tone(length); t != "" {
		out = append(out, t)
	}
	if p := s.prefs(); p != "" {
		out = append(out, "Préférences de la personne, à respecter :\n"+p)
	}
	return strings.Join(out, "\n\n")
}

var follows = regexp.MustCompile(`(?i)^\W*(?:et|mais|donc|alors|ok|oui|non|merci|pourquoi|comment ça|c'est|ça|cela|il|elle|ils|elles|ce|cet|cette|ces|celui|celle|le même|la même|encore|continue|refais|plus|moins|autre|and|but|so|it|this|that)\b`)

// strays dit si la question quitte le sujet d'une longue conversation : aucun mot commun,
// aucune tournure de suite. Une conversation neuve répondrait alors plus vite.
func strays(ms []chat.Message) bool {
	n := len(ms) - 2 // la question
	if n < 8 || len(ms[n].Images)+len(ms[n].Files) > 0 || follows.MatchString(ms[n].Content) {
		return false
	}
	ask := words(ms[n].Content)
	if len(ask) < 3 {
		return false
	}
	size := 0
	for _, m := range ms[:n] {
		size += len(m.Content)
		w := words(m.Content)
		if slices.ContainsFunc(ask, func(a string) bool { return !common[a] && slices.Contains(w, a) }) {
			return false
		}
	}
	return size > 6000
}

var common = map[string]bool{}

func init() {
	for _, w := range words("quel quelle quels quelles comment combien pourquoi quand dans avec sans pour plus moins tout toute tous être avoir fait faire peut peux veux veut dois doit cela cette entre comme aussi très bien donne donner explique expliquer écris écrire what which when where with from about does have make please") {
		common[w] = true
	}
}

// forget efface l'état gardé par llama-server sur le SSD quand une conversation est supprimée : il contient son
// texte sous une autre forme. Les autres conversations seront seulement relues une fois.
func (s *Server) forget() {
	s.Engines.Forget(engine.StatesDir(s.Cfg))
}
