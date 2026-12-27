package hw

import (
	"cmp"
	"slices"
)

// App est un programme ouvert, avec toute la RAM que ses processus gardent pour eux.
type App struct {
	Name string `json:"name"`
	RAM  uint64 `json:"ram"`
}

// Apps rend les programmes qui occupent le plus de RAM. Hub-IA n'en ferme aucun : c'est à la
// personne de choisir.
func Apps(n int) []App {
	sum := map[string]uint64{}
	processes(func(name string, ram uint64) { sum[name] += ram })
	out := []App{}
	for name, ram := range sum {
		if ram >= 100e6 {
			out = append(out, App{name, ram})
		}
	}
	slices.SortFunc(out, func(a, b App) int { return cmp.Or(cmp.Compare(b.RAM, a.RAM), cmp.Compare(a.Name, b.Name)) })
	return out[:min(n, len(out))]
}
