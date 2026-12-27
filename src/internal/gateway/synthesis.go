package gateway

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
)

// Synthèse des anciens messages. Un modèle qui résume oublie ou déforme : chaque synthèse est
// donc comparée à l'original. Une ligne qui contient un chiffre ou un nom absent de l'original
// est retirée ; une phrase d'origine dont un fait manque est remise mot pour mot.

const condense = "Synthétise cet extrait de conversation. Garde toutes les informations : faits, chiffres avec leurs unités, noms, dates, conditions, exceptions, avertissements, décisions, demandes et préférences de la personne, points encore ouverts. " +
	"Enlève seulement le superflu : politesses, compliments, phrases bienveillantes, annonces, répétitions, relances. N'invente rien, ne déduis rien, ne commente pas. Une information par ligne, en précisant de qui ou de quoi il s'agit."

// synthesize complète la synthèse jusqu'au message to exclu. Les parties déjà faites ne sont
// jamais refaites : une synthèse de synthèse s'éloignerait de l'original.
func (s *Server) synthesize(ctx context.Context, id, model string, to int, window uint64) error {
	c, _, err := s.Chats.Get(id)
	if err != nil {
		return err
	}
	to = min(to, len(c.Messages))
	if c.Synthed >= to {
		return nil
	}
	room := max(int(window)*3/2, 2000) // la moitié du contexte environ
	var blocks []string
	block := ""
	for _, m := range c.Messages[c.Synthed:to] {
		who, text := "Personne : ", strings.TrimSpace(m.Content)
		if m.Role == "assistant" {
			who, text = "Assistant : ", tidy(m.Content)
		}
		if text == "" {
			continue
		}
		for _, p := range split(text) {
			if block != "" && len(block)+len(p) > room {
				blocks, block = append(blocks, block), ""
			}
			if block == "" || p == text || strings.HasPrefix(text, p) {
				block += "\n" + who
			}
			block += p
		}
	}
	if block != "" {
		blocks = append(blocks, block)
	}
	out := c.Synthesis
	for _, b := range blocks {
		run := &call{s: s, name: model, body: map[string]any{"temperature": 0, "max_tokens": max(300, min(1200, int(window)/5)), "chat_template_kwargs": map[string]any{"enable_thinking": false},
			"messages": []any{map[string]any{"role": "system", "content": condense}, map[string]any{"role": "user", "content": strings.TrimSpace(b)}}}}
		res, err := run.run(ctx, func(delta) {})
		if err != nil {
			return err
		}
		out = strings.TrimSpace(out + "\n" + faithful(b, res.content))
	}
	if out == "" {
		return errors.New("synthèse vide")
	}
	s.Chats.Synthesize(id, out, to)
	return nil
}

var (
	numeral   = regexp.MustCompile(`\d+(?:[.,\x{a0}\x{202f} ]\d+)*`)
	name      = regexp.MustCompile(`[\p{L}\d,;:'’)«"] ?[«"(]?(\p{Lu}[\p{L}\d]+)`)
	sentence  = regexp.MustCompile(`[^.!?\n]*(?:[.!?]+[^\s.!?][^.!?\n]*)*[.!?]*\s*`)
	hello     = regexp.MustCompile(`(?i)^(?:bonjour|bonsoir|salut|coucou|merci|merci beaucoup|bonne journée|au revoir|hello|hi|thanks|thank you)\W*$`)
	blank     = strings.NewReplacer(" ", "", "\u00a0", "", "\u202f", "", ",", ".")
	talker    = regexp.MustCompile(`^(?:Personne|Assistant) : `)
	important = regexp.MustCompile(`(?i)\b(?:ne |n'|jamais|sauf|sans|seulement|uniquement|interdit\w*|allergi\w*|attention|danger\w*|obligatoire\w*|si |except|not|never|only|unless)`)
)

// facts : chiffres et noms propres d'un texte.
func facts(s string) (out []string) {
	for _, n := range numeral.FindAllString(s, -1) {
		out = append(out, strings.TrimRight(blank.Replace(n), "."))
	}
	for _, m := range name.FindAllStringSubmatch(s, -1) {
		out = append(out, words(m[1])...)
	}
	return
}

func faithful(source, synthesis string) string {
	has := func(set map[string]bool, list []string) bool {
		return !slices.ContainsFunc(list, func(f string) bool { return !set[f] })
	}
	index := func(s string) map[string]bool {
		set := map[string]bool{}
		for _, f := range slices.Concat(facts(s), words(s)) {
			set[f] = true
		}
		return set
	}
	origin, seen := index(source), map[string]bool{}
	var lines []string
	for _, l := range strings.Split(synthesis, "\n") {
		l = strings.TrimSpace(l)
		k := strings.Join(words(l), " ")
		if k == "" || seen[k] || !has(origin, facts(strings.TrimLeft(bullet.ReplaceAllString(l, ""), "*#-• "))) {
			continue
		}
		seen[k] = true
		lines = append(lines, l)
	}
	kept := index(strings.Join(lines, "\n"))
	who := ""
	for _, l := range strings.Split(source, "\n") {
		if w := talker.FindString(l); w != "" {
			who, l = w, l[len(w):]
		}
		for _, p := range sentence.FindAllString(l, -1) {
			p = strings.TrimSpace(p)
			ws := words(p)
			if len(ws) == 0 || hello.MatchString(p) {
				continue
			}
			miss := 0
			for _, w := range ws {
				if !kept[w] {
					miss++
				}
			}
			// Les mots de la personne et les réserves comptent même sans chiffre ni nom.
			lost := !has(kept, facts(p)) || miss*2 > len(ws) && (who == "Personne : " || important.MatchString(p))
			if lost && !seen[strings.Join(ws, " ")] {
				seen[strings.Join(ws, " ")] = true
				lines = append(lines, "« "+p+" »")
			}
		}
	}
	return strings.Join(lines, "\n")
}

var bullet = regexp.MustCompile(`^\W*\d{1,2}[.)]\s+`)
