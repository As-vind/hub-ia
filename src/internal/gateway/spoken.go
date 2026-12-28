package gateway

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// spoken prépare un texte Markdown à la lecture : une voix de synthèse lit mal « ** »,
// « 14 h 10 » ou « 7,5 km/h ». Ce qui ne s'écoute pas (code, adresses) est passé.
func spoken(md string) string {
	var out []string
	fence := ""
	for line := range strings.Lines(md) {
		line = strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(line, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			fence = line[:3]
			continue
		}
		if line == "" || rule.MatchString(line) {
			continue
		}
		title := strings.HasPrefix(line, "#")
		line = lead.ReplaceAllString(line, "$1")
		if strings.HasPrefix(line, "|") {
			line = strings.Join(strings.FieldsFunc(line, func(r rune) bool { return r == '|' }), ", ")
		}
		line = link.ReplaceAllString(line, "$1")
		line = cite.ReplaceAllString(line, "")
		line = address.ReplaceAllString(line, "")
		line = strings.NewReplacer("**", "", "__", "", "`", "", "~~", "", `\(`, "", `\)`, "", `\[`, "", `\]`, "", "$$", "").Replace(line)
		line = star.ReplaceAllString(line, "$1")
		line = strings.TrimSpace(figures(line))
		if !strings.ContainsFunc(line, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) {
			continue
		}
		if last := line[len(line)-1]; title || !strings.ContainsRune(".!?:;,", rune(last)) {
			line = strings.TrimRight(line, ":;, ") + "."
		}
		out = append(out, line)
	}
	return strings.Join(out, " ")
}

const (
	gap    = `[ \x{a0}\x{202f}]`
	number = `\d{1,3}(?:` + gap + `\d{3})+(?:,\d+)?|\d+(?:[.,]\d+)?`
)

var (
	rule    = regexp.MustCompile(`^\|?[\s:|=*_-]+\|?$`)
	lead    = regexp.MustCompile(`^(?:#{1,6}|>|[-*+•]|\d{1,3}[.)])\s+(.*)$`)
	link    = regexp.MustCompile(`!?\[([^\]]*)\]\([^)]*\)`)
	cite    = regexp.MustCompile(`\s?\[\d{1,2}(?:, ?\d{1,2})*\]`) // renvois aux sources
	address = regexp.MustCompile(`https?://\S+`)
	star    = regexp.MustCompile(`\*([^*\s][^*]*)\*`)

	date    = regexp.MustCompile(`\b(\d{1,2})/(\d{1,2})/(\d{4})\b`)
	clock   = regexp.MustCompile(`\b([01]?\d|2[0-3])(?:` + gap + `?h` + gap + `?|:)([0-5]\d)\b`)
	hour    = regexp.MustCompile(`\b([01]?\d|2[0-4])` + gap + `?h\b`)
	ordinal = regexp.MustCompile(`\b(\d+)(er|ère|re|e|ème)\b`)
	span    = regexp.MustCompile(`(\d)` + gap + `?[–—-]` + gap + `?(\d)`)
	minus   = regexp.MustCompile(`(^|[\s(])[-−](\d)`)
	digits  = regexp.MustCompile(number)
	amount  = regexp.MustCompile(`(` + number + `)` + gap + `?(km/h|tok/s|Go/s|m²|m³|km²|km|kg|cm|mm|ml|mL|Go|Mo|Ko|To|kWh|kW|GHz|MHz|Hz|°C|min|€|\$|%|°|m|g|s|W|L)(?:[^\pL\d]|$)`)
	months  = []string{"janvier", "février", "mars", "avril", "mai", "juin", "juillet", "août", "septembre", "octobre", "novembre", "décembre"}
	units   = map[string]string{"km/h": "kilomètres heure", "tok/s": "tokens par seconde", "Go/s": "gigaoctets par seconde", "m²": "mètres carrés", "m³": "mètres cubes",
		"km²": "kilomètres carrés", "km": "kilomètres", "kg": "kilogrammes", "cm": "centimètres", "mm": "millimètres", "ml": "millilitres", "mL": "millilitres", "Go": "gigaoctets",
		"Mo": "mégaoctets", "Ko": "kilooctets", "To": "téraoctets", "kWh": "kilowattheures", "kW": "kilowatts", "GHz": "gigahertz", "MHz": "mégahertz", "Hz": "hertz", "°C": "degrés",
		"min": "minutes", "€": "euros", "$": "dollars", "%": "pour cent", "°": "degrés", "m": "mètres", "g": "grammes", "s": "secondes", "W": "watts", "L": "litres"}
	signs = strings.NewReplacer(" = ", " égale ", " + ", " plus ", " × ", " fois ", " x ", " fois ", " ÷ ", " divisé par ", " / ", " sur ", " ≈ ", " environ ", " < ", " inférieur à ", " > ", " supérieur à ",
		" → ", ", ", "→", ", ", "–", ",", "—", ",", "…", "...", "&", " et ", "«\u00a0", "", "\u00a0»", "", "«", "", "»", "", "\u00a0", " ", "\u202f", " ")
)

// figures écrit en toutes lettres les nombres, heures, dates et unités.
func figures(t string) string {
	atoi := func(s string) int { n, _ := strconv.Atoi(s); return n }
	each := func(re *regexp.Regexp, f func(m []string) string) {
		t = re.ReplaceAllStringFunc(t, func(s string) string { return f(re.FindStringSubmatch(s)) })
	}
	each(date, func(m []string) string {
		d, k := atoi(m[1]), atoi(m[2])
		if d < 1 || d > 31 || k < 1 || k > 12 {
			return m[0]
		}
		day := cardinal(int64(d))
		if d == 1 {
			day = "premier"
		}
		return day + " " + months[k-1] + " " + m[3]
	})
	hours := func(s string) string {
		if n := atoi(s); n > 1 {
			return feminine(cardinal(int64(n))) + " heures"
		}
		return map[int]string{0: "zéro heure", 1: "une heure"}[atoi(s)]
	}
	each(clock, func(m []string) string {
		if atoi(m[2]) == 0 {
			return hours(m[1])
		}
		return hours(m[1]) + " " + cardinal(int64(atoi(m[2])))
	})
	each(hour, func(m []string) string { return hours(m[1]) })
	each(ordinal, func(m []string) string { return nth(atoi(m[1]), m[2]) })
	each(span, func(m []string) string { return m[1] + " à " + m[2] })
	each(minus, func(m []string) string { return m[1] + "moins " + m[2] })
	each(amount, func(m []string) string {
		rest := m[0][strings.LastIndex(m[0], m[2])+len(m[2]):] // la ponctuation qui suit
		unit, n := units[m[2]], m[1]
		if whole, _, _ := strings.Cut(n, ","); whole == "0" || whole == "1" {
			unit = strings.ReplaceAll(unit, "s par", " par")
			unit = strings.ReplaceAll(strings.TrimSuffix(unit, "s"), "s ", " ")
		}
		if said := say(n); strings.HasPrefix(unit, "minute") || strings.HasPrefix(unit, "seconde") {
			return feminine(said) + " " + unit + rest
		} else {
			return said + " " + unit + rest
		}
	})
	t = digits.ReplaceAllStringFunc(t, say)
	t = signs.Replace(t)
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.In(r, unicode.So, unicode.Sk, unicode.Co, unicode.Cf) || r == '*' || r == '#' || r == '_' || r == 0xfe0f {
			return -1 // émojis et restes de mise en forme
		}
		return r
	}, t)), " ")
}

// say lit un nombre écrit à la française, ou avec un point décimal.
func say(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == ' ' || r == 0xa0 || r == 0x202f {
			return -1
		}
		return r
	}, s)
	whole, dec, _ := strings.Cut(strings.Replace(s, ".", ",", 1), ",")
	n, err := strconv.ParseInt(whole, 10, 64)
	if err != nil || n >= 1e15 || len(whole) > 1 && whole[0] == '0' { // référence, téléphone : chiffre par chiffre
		return spell(whole + dec)
	}
	t := cardinal(n)
	if dec == "" {
		return t
	}
	zeros := len(dec) - len(strings.TrimLeft(dec, "0"))
	t += " virgule" + strings.Repeat(" zéro", zeros)
	if rest := dec[zeros:]; rest != "" {
		if d, err := strconv.ParseInt(rest, 10, 64); err == nil && len(rest) <= 3 {
			return t + " " + cardinal(d)
		}
		t += " " + spell(rest)
	}
	return t
}

func spell(s string) string {
	out := []string{}
	for _, c := range s {
		if c >= '0' && c <= '9' {
			out = append(out, small[c-'0'])
		}
	}
	return strings.Join(out, " ")
}

var small = strings.Fields("zéro un deux trois quatre cinq six sept huit neuf dix onze douze treize quatorze quinze seize dix-sept dix-huit dix-neuf")
var tens = strings.Fields("- - vingt trente quarante cinquante soixante soixante quatre-vingt quatre-vingt")

func cardinal(n int64) string {
	switch {
	case n < 20:
		return small[n]
	case n < 100:
		d, u := n/10, n%10
		if d == 7 || d == 9 {
			u += 10
		}
		switch {
		case u == 0 && d == 8:
			return "quatre-vingts"
		case u == 0:
			return tens[d]
		case (u == 1 || u == 11) && d < 8:
			return tens[d] + " et " + small[u]
		}
		return tens[d] + "-" + small[u]
	case n < 1000:
		h, r := n/100, n%100
		t := "cent"
		if h > 1 {
			t = small[h] + " cent"
			if r == 0 {
				return t + "s"
			}
		}
		return join(t, r)
	case n < 1e6:
		k := n / 1000
		if k == 1 {
			return join("mille", n%1000)
		}
		t := cardinal(k)
		if strings.HasSuffix(t, "cents") || strings.HasSuffix(t, "vingts") {
			t = t[:len(t)-1]
		}
		return join(t+" mille", n%1000)
	}
	for _, x := range []struct {
		v    int64
		name string
	}{{1e12, "billion"}, {1e9, "milliard"}, {1e6, "million"}} {
		if q := n / x.v; q > 0 {
			t := cardinal(q) + " " + x.name
			if q > 1 {
				t += "s"
			}
			return join(t, n%x.v)
		}
	}
	return ""
}

func join(t string, rest int64) string {
	if rest == 0 {
		return t
	}
	return t + " " + cardinal(rest)
}

func feminine(t string) string {
	if t == "un" || strings.HasSuffix(t, " un") || strings.HasSuffix(t, "-un") {
		return t + "e"
	}
	return t
}

func nth(n int, suffix string) string {
	switch {
	case n == 1 && suffix == "er":
		return "premier"
	case n == 1:
		return "première"
	}
	t := cardinal(int64(n))
	switch {
	case strings.HasSuffix(t, "cinq"):
		return t + "uième"
	case strings.HasSuffix(t, "neuf"):
		return t[:len(t)-1] + "vième"
	}
	return strings.TrimRight(t, "es") + map[bool]string{true: "s", false: ""}[strings.HasSuffix(t, "trois")] + "ième"
}
