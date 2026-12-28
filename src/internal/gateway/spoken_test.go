package gateway

import "testing"

func TestSpoken(t *testing.T) {
	for in, want := range map[string]string{
		"Ils se croisent à **15 h 16**.":           "Ils se croisent à quinze heures seize.",
		"## Résultat\n\n- 71 km\n- 1 234,5 €":      "Résultat. soixante et onze kilomètres. mille deux cent trente-quatre virgule cinq euros.",
		"À 240 km/h, soit 7,05 % de plus":          "À deux cent quarante kilomètres heure, soit sept virgule zéro cinq pour cent de plus.",
		"Voir [la doc](https://x.fr/a) `ok`":       "Voir la doc ok.",
		"```go\nx := 1\n```\nFini.":                "Fini.",
		"Le 25/12/2026 et le 01/05/1999":           "Le vingt-cinq décembre deux mille vingt-six et le premier mai mille neuf cent quatre-vingt-dix-neuf.",
		"| Nom | Prix |\n|---|---|\n| A | 80 |":    "Nom , Prix. A , quatre-vingts.",
		"17 × 23 = 391 🎉":                          "dix-sept fois vingt-trois égale trois cent quatre-vingt-onze.",
		"1er, 2e, 3e, 4e, 5e, 9e et 21e siècle":    "premier, deuxième, troisième, quatrième, cinquième, neuvième et vingt et unième siècle.",
		"De 7 à 10 ou 7-10 ; -5 °C ; 21 min":       "De sept à dix ou sept à dix ; moins cinq degrés ; vingt et une minutes.",
		"200 000 et 80 000 et 3 000 000":           "deux cent mille et quatre-vingt mille et trois millions.",
		"1 km, 14:00, 06 12":                       "un kilomètre, quatorze heures, zéro six douze.",
		"1. Iran – Israël [3]\n2. **Gaza** [1, 3]": "Iran , Israël. Gaza.",
		"---": "",
	} {
		if got := spoken(in); got != want {
			t.Errorf("%q\n obtenu  %q\n attendu %q", in, got, want)
		}
	}
}
