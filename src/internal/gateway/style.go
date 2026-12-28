package gateway

import (
	"cmp"
	"math"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"hub-ia/internal/chat"
)

// Répondre plus vite sans rien perdre d'utile : moins de tokens écrits (consigne de
// longueur, réflexion seulement si la question la mérite), moins de tokens lus (passages
// utiles d'un long document). Jamais de limite de tokens : elle couperait la réponse.
// Tout cela ne concerne que les conversations de la page, pas les applications de l'API.

const (
	plainly = "Écris seulement l'information : pas de formule de politesse, de compliment, de phrase bienveillante, d'annonce, de conclusion, de proposition d'aide ni de question de relance à la fin. "
	exact   = "Ne perds et n'altère aucune information utile : faits, chiffres, unités, noms, dates, conditions, exceptions, avertissements et étapes restent exacts. " +
		"Code et textes demandés (lettre, article, traduction) : toujours en entier, avec leurs formules d'usage."
	short0 = "Réponds dans la langue de la question, en phrases courtes et naturelles : d'abord la réponse, puis ce qui est utile pour la comprendre ou s'en servir. " +
		plainly + "Ne répète rien. Raccourcis les formulations, jamais le fond. " + exact
	mid0  = "Réponds dans la langue de la question. Adapte la longueur au sujet : une question simple reçoit une réponse directe ; une actualité, une explication, une analyse ou une comparaison reçoit une réponse complète et structurée, où chaque point est expliqué en phrases entières. " + plainly + exact
	long0 = "Réponds dans la langue de la question, de façon développée : le résultat d'abord, puis les explications, les exemples et les réserves utiles. " + plainly + exact
)

// tone rend la consigne de longueur choisie pour la conversation.
func tone(length string) string {
	switch length {
	case "short":
		return short0
	case "long":
		return long0
	}
	return mid0 // y compris les conversations d'avant, dont le réglage « Court » était celui d'office
}

// Ces consignes suivent la question au lieu d'être dans le message système : un petit modèle
// obéit mieux à ce qu'il lit en dernier, et le début de la conversation, inchangé, n'est pas relu.
const (
	fuller = "[Réponse développée attendue. Traite tous les points importants. Pour chacun : son nom en gras, puis deux à quatre phrases entières qui disent les faits, les dates, les lieux, le contexte et où on en est. Un nom ou un titre seul n'est pas une réponse. Mais n'invente rien pour remplir : sur un point mal connu, une phrase suffit.]"
	aloud  = "[Ta réponse sera écoutée, pas lue : phrases entières et naturelles qui s'enchaînent, sans liste, sans titre, sans tableau et sans gras. Une question simple reçoit une ou deux phrases.]"
	told   = "[Ta réponse sera écoutée, pas lue : phrases entières et naturelles qui s'enchaînent, sans liste, sans titre, sans tableau et sans gras. Traite tous les points importants, du plus important au moins important, avec pour chacun deux ou trois phrases qui disent les faits, les dates, le contexte et où on en est. Citer un nom ne suffit pas. Mais n'invente rien pour remplir : sur un point mal connu, une phrase suffit.]"
)

var (
	// Comparés à la question sans accent ni majuscule.
	deep  = regexp.MustCompile(`\b(?:actualites?|actus?|infos?|informations?|nouvelles|guerres?|conflits?|situation|evenements?|expli(?:qu|ca)\w*|analys\w*|compar\w*|develop\w*|detail\w*|presente\w*|decri\w*|pourquoi|comment|differences?|avantages?|inconvenients?|histoire d\w*|causes?|consequences?|parle[- ]?(?:moi|nous)|parlez[- ]moi|conseils?|fonctionne\w*|que se passe|qui se passe\w*|news|explain|describe|why|how|overview|tell me about)\b`)
	brief = regexp.MustCompile(`\b(?:bref|brieve\w*|en (?:une?|deux|trois|quelques) (?:phrases?|mots?|lignes?)|rapidement|courte?s?|resum\w*|oui ou non|briefly|short|in one sentence)\b`)
	// made : un texte ou du code à produire, qui a déjà sa forme et sa longueur.
	made = regexp.MustCompile(`^\W*(?:(?:peux-tu|pouvez-vous|tu peux|can you)\s+(?:m')?)?(?:ecri\w*|redige\w*|tradui\w*|corrig\w*|reformul\w*|reecri\w*|code\w*|programm\w*|write|translate|fix|rewrite)\b`)
	talk = regexp.MustCompile(`\b(?:comment (?:ca va|vas|allez|va[- ]t|tu vas|vous allez|tu t'app\w*|t'app\w*)|how are you)\b|^\W*(?:bonjour|bonsoir|salut|coucou|merci|hello|hi|thanks)\b[^?]{0,20}$`)
)

// develops dit si la question mérite une réponse développée. Le choix « Court » l'emporte.
func develops(q *chat.Message) bool {
	t := plain.Replace(strings.ToLower(strings.ReplaceAll(q.Content, "’", "'")))
	if q.Length == "short" || brief.MatchString(t) || made.MatchString(t) || talk.MatchString(t) {
		return false
	}
	return q.Length == "long" || deep.MatchString(t)
}

// wish est la consigne qui suit la question ; vide, le message système suffit. Elle ne dépend
// que de la question : au tour suivant, elle est identique et le moteur ne relit rien.
func wish(q *chat.Message) string {
	switch more := develops(q); {
	case more && q.Voice:
		return "\n\n" + told
	case more:
		return "\n\n" + fuller
	case q.Voice:
		return "\n\n" + aloud
	}
	return ""
}

var (
	hard = regexp.MustCompile(`(?i)\b(?:calcul\w*|combien de (?:fois|temps|fa[çc]ons|mani[èe]res)|probabilit\w*|[ée]quation\w*|d[ée]montr\w*|prouv\w*|prove|solve|r[ée]sou\w*|r[ée]soudre|th[ée]or[èe]me|int[ée]grale|d[ée]riv[ée]e|optimis\w*|algorithm\w*|bug\w*|debug\w*|d[ée]bogu\w*|[ée]nigme|puzzle|logique|strat[ée]gie|analyse[rz]?|analys\w*|compar\w*|diagnosti\w*|pourquoi (?:ça|cela|mon|ma|mes) .{0,40}(?:marche|fonctionne|plante)|[ée]tape par [ée]tape|step by step|r[ée]fl[ée]chi\w*)\b`)
	sums = regexp.MustCompile(`\d\s*[-+*/×÷^=<>]\s*\d`)
)

// thinks dit si le modèle réfléchit avant de répondre. En automatique, seulement quand la
// question paraît difficile et que le modèle est assez rapide : à 2 tokens par seconde, une
// réflexion de 1 000 tokens fait attendre 8 minutes.
func thinks(q *chat.Message, speed float64) bool {
	switch {
	case q == nil:
		return false
	case q.Think || q.Reflect == "always":
		return true
	case q.Reflect != "auto" || speed > 0 && speed < 5:
		return false
	}
	return hard.MatchString(q.Content) || sums.MatchString(q.Content) || strings.Count(q.Content, "?") >= 3
}

const (
	fileRoom = 24000 // caractères d'un fichier lus en entier, environ 6 000 tokens
	slowRoom = 8000
)

var whole = regexp.MustCompile(`(?i)\b(?:r[ée]sum\w*|synth[èe]\w*|tradui\w*|translat\w*|summar\w*|corrig\w*|relis\w*|relecture|r[ée][ée]cri\w*|reformul\w*|int[ée]gral\w*|tout|toute|tous|toutes|entier|enti[èe]re\w*|chaque|liste[rz]?|compte[rz]?|combien|whole|every|all)\b`)

// reads rend ce que le modèle lira d'un fichier joint : tout, ou les passages utiles à la
// question quand il est long. Une demande qui porte sur l'ensemble le lit toujours en entier.
func reads(text, ask string, room int, full bool) (string, bool) {
	if full || len(text) <= room || strings.TrimSpace(ask) == "" || whole.MatchString(ask) {
		return text, false
	}
	out := passages(text, ask, room)
	return out, len(out) < len(text)
}

// words découpe un texte en mots comparables : minuscules, sans accent ni pluriel.
func words(s string) (out []string) {
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		w = plain.Replace(w)
		if len(w) > 3 || strings.ContainsAny(w, "0123456789") {
			out = append(out, strings.TrimRight(w, "sx"))
		}
	}
	return
}

var plain = strings.NewReplacer("à", "a", "â", "a", "ä", "a", "é", "e", "è", "e", "ê", "e", "ë", "e", "î", "i", "ï", "i", "ô", "o", "ö", "o", "ù", "u", "û", "u", "ü", "u", "ç", "c")

// passages garde le début du texte et les morceaux qui partagent le plus de mots rares
// avec la question, dans leur ordre, dans la limite de n octets.
func passages(text, ask string, n int) string {
	if len(text) <= n {
		return text
	}
	parts := split(text)
	order := ranked(parts, ask)
	keep := map[int]bool{0: true}
	used := len(parts[0])
	for _, i := range order {
		if !keep[i] && used+len(parts[i]) <= n {
			keep[i] = true
			used += len(parts[i])
		}
	}
	var b strings.Builder
	gap := false
	for i, p := range parts {
		if !keep[i] {
			gap = true
			continue
		}
		if gap {
			b.WriteString("\n[…]\n")
			gap = false
		}
		b.WriteString(p)
	}
	if gap {
		b.WriteString("\n[…]")
	}
	return strings.ToValidUTF8(b.String(), "")
}

// split découpe un texte en morceaux d'environ 700 octets, aux fins de ligne ou de phrase.
func split(text string) (parts []string) {
	buf := ""
	for _, line := range strings.SplitAfter(text, "\n") {
		for len(line) > 1200 { // texte sans retour à la ligne
			cut := strings.LastIndexAny(line[:1000], ".!?; ") + 1
			if cut < 200 {
				for cut = 1000; !utf8.RuneStart(line[cut]); cut-- {
				}
			}
			parts = append(parts, buf+line[:cut])
			line, buf = line[cut:], ""
		}
		if buf += line; len(buf) > 700 {
			parts, buf = append(parts, buf), ""
		}
	}
	if buf != "" {
		parts = append(parts, buf)
	}
	return parts
}

// ranked range les morceaux du plus utile à la question au moins utile.
func ranked(parts []string, ask string) []int {
	in := map[string]int{}
	sets := make([]map[string]int, len(parts))
	for i, p := range parts {
		sets[i] = map[string]int{}
		for _, w := range words(p) {
			if sets[i][w]++; sets[i][w] == 1 {
				in[w]++
			}
		}
	}
	score := make([]float64, len(parts))
	for _, w := range slices.Compact(slices.Sorted(slices.Values(words(ask)))) {
		for i := range parts {
			if c := sets[i][w]; c > 0 {
				score[i] += math.Log(1+float64(len(parts))/float64(in[w])) * (1 + math.Log(float64(c)))
			}
		}
	}
	near := func(i int) float64 { // le voisin d'un bon passage le complète souvent
		if i > 0 {
			return max(score[i], score[i-1]*0.6)
		}
		return score[i]
	}
	order := make([]int, len(parts))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return cmp.Compare(near(b), near(a)) })
	return order
}

// looping rend la longueur utile d'un texte dont la fin se répète mot pour mot, ou -1.
// Le seuil est haut : un tableau ou un refrain se répète aussi, mais jamais autant.
func looping(s string) int {
	const span, times = 600, 6
	if len(s) < span {
		return -1
	}
	tail := s[max(0, len(s)-6000):]
	for unit := 12; unit <= len(tail)/times; unit++ {
		last := tail[len(tail)-unit:]
		if tail[len(tail)-2*unit:len(tail)-unit] != last {
			continue
		}
		n := 1
		for (n+1)*unit <= len(tail) && tail[len(tail)-(n+1)*unit:len(tail)-n*unit] == last {
			n++
		}
		letters := 0
		for _, r := range last {
			if unicode.IsLetter(r) {
				letters++
			}
		}
		if n >= times && n*unit >= span && letters >= 10 {
			return len(s) - (n-1)*unit
		}
	}
	return -1
}

// dedupe retire des pages trouvées les passages déjà lus dans une autre, et les lignes de
// menus et de bandeaux.
func dedupe(list []chat.Source) {
	seen := map[string]bool{}
	for i := range list {
		var out []string
		for _, line := range strings.Split(list[i].Text, "\n") {
			t := strings.Join(strings.Fields(line), " ")
			k := strings.ToLower(t)
			if t == "" || len(t) < 200 && menus.MatchString(t) || len(t) > 40 && seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, line)
		}
		list[i].Text = strings.Join(out, "\n")
	}
}

var menus = regexp.MustCompile(`(?i)(?:accepter? (?:tous les |les )?cookies|politique de (?:confidentialit[ée]|cookies)|mentions l[ée]gales|se connecter|s'inscrire|abonnez-vous|newsletter|partager sur|tous droits r[ée]serv[ée]s|accept (?:all )?cookies|privacy policy|cookie policy|sign (?:in|up)|log in|subscribe|all rights reserved|skip to content|publicit[ée]$|advertisement$)`)
