package router

import (
	"strings"

	"hub-ia/internal/gguf"
	"hub-ia/internal/hw"
)

// Profils de llama-server. Aucun n'est le plus rapide partout : les mesures publiées
// se contredisent d'une carte à l'autre. Le premier de la liste sert tout de suite,
// les autres sont essayés pendant que le PC est au repos, et le plus rapide est gardé.
const (
	ProfileFit      = "fit"       // --fit : partie dense et autant d'experts que possible sur la carte
	ProfileMTP      = "mtp"       // le même, avec prédiction de 2 tokens d'avance
	ProfileMTP1     = "mtp1"      // 1 seul token d'avance : moins d'essais perdus
	ProfileCache    = "cache"     // experts en RAM (ou sur SSD), les plus demandés gardés sur la carte
	ProfileCacheMTP = "cache-mtp" // le même, avec prédiction
	ProfileFFN      = "ffn"       // dense : attention et contexte sur la carte, une partie des FFN en RAM
	ProfileFFNMTP   = "ffn-mtp"
	ProfileFlux     = "flux"     // plus gros que la mémoire : le surplus est lu sur le SSD juste avant le calcul
	ProfileFluxMTP  = "flux-mtp" // le même, avec prédiction : un passage sur le disque donne plusieurs tokens
)

var profileLabel = map[string]string{
	ProfileFit:      "répartition automatique",
	ProfileMTP:      "répartition automatique, 2 tokens prédits d'avance",
	ProfileMTP1:     "répartition automatique, 1 token prédit d'avance",
	ProfileCache:    "cache d'experts sur la carte",
	ProfileCacheMTP: "cache d'experts sur la carte, 1 token prédit d'avance",
	ProfileFFN:      "attention sur la carte, calculs denses partagés avec le processeur",
	ProfileFlux:     "mémoire par séquences, le surplus lu d'avance sur le SSD",
	ProfileFluxMTP:  "mémoire par séquences, plusieurs tokens prédits par passage sur le SSD",
	ProfileFFNMTP:   "attention sur la carte, calculs partagés, 1 token prédit d'avance",
}

// Placements sur les cartes, ajoutés au profil : « mtp+par ». Sans suffixe, toutes les
// cartes servent, chacune avec un groupe de couches proportionnel à sa mémoire.
const (
	PlaceAlone    = "seule" // le modèle tient sur une carte : la plus rapide le prend entier
	PlaceTogether = "par"   // chaque couche est calculée par toutes les cartes à la fois
	PlaceFast     = "vite"  // couches sur la carte la plus rapide d'abord, le reste sur les autres
	PlaceShared   = "puce"  // puce graphique du processeur, faute de carte
)

var placeLabel = map[string]string{
	PlaceAlone:    "une seule carte, la plus rapide",
	PlaceTogether: "calcul en parallèle sur toutes les cartes",
	PlaceFast:     "carte la plus rapide remplie d'abord",
	PlaceShared:   "avec la puce graphique du processeur",
}

// Split sépare un profil de son placement.
func Split(profile string) (base, place string) {
	base, place, _ = strings.Cut(profile, "+")
	return
}

func label(profile string) string {
	base, place := Split(profile)
	l := profileLabel[base]
	if place != "" { // le placement est choisi : la répartition n'est plus automatique
		l = strings.TrimPrefix(strings.TrimPrefix(l, profileLabel[ProfileFit]), ", ")
	}
	if l == "" {
		return placeLabel[place]
	}
	return join(l, placeLabel[place])
}

// Key est la clé de mesure d'un moteur et d'un profil.
func Key(engine, profile string) string {
	if engine == LlamaCpp && profile != "" {
		return engine + "/" + profile
	}
	return engine
}

// Profiles liste les réglages utiles à ce modèle sur cette machine, le plus sûr de
// bien marcher en premier.
func Profiles(f Facts, m hw.Machine) []string {
	f = compact(f, m)
	vram, ram := m.UsableVRAM(), m.FreeRAM()
	need := f.Total + f.KV + Overhead
	mtp := f.MTP && f.CanMTP
	gpu := vram > 0
	var out, flux []string
	if f.CanFlux {
		if mtp {
			flux = append(flux, ProfileFluxMTP)
		}
		flux = append(flux, ProfileFlux)
	}
	add := func(ok bool, p ...string) {
		if ok {
			out = append(out, p...)
		}
	}
	switch {
	case need > vram+ram && f.moe() && gpu && f.CanCache:
		// Plus gros que la mémoire : --fit laisserait Windows paginer le fichier.
		out = append(out, ProfileCache)
		add(FluxLayers(f, m) > 0 || dense(f) <= vram, flux...)
	case need > vram+ram && f.CanFlux:
		out = append(out, flux...)
		// Mémoire prise par d'autres applications : « fit » a pu être mesuré rapide quand elle
		// était libre, et paginerait maintenant en boucle. Il ne doit être ni choisi ni essayé.
		add(!short(f, m), ProfileFit)
	case need > vram && gpu && f.moe():
		add(mtp, ProfileMTP)
		out = append(out, ProfileFit)
		add(f.CanCache, ProfileCache)
		add(f.CanCache && mtp, ProfileCacheMTP)
		add(mtp, ProfileMTP1)
	case need > vram && gpu && need <= vram+ram:
		n := NCPUFFN(f, m)
		if len(m.Active()) > 1 {
			n = 0 // couches inégales : le partage entre cartes, fait par couche, tomberait faux
		}
		add(mtp, ProfileMTP)
		out = append(out, ProfileFit)
		add(n > 0, ProfileFFN)
		add(n > 0 && mtp, ProfileFFNMTP)
	case gpu && m.Several():
		both := func(place string) {
			add(mtp, ProfileMTP+place)
			out = append(out, ProfileFit+place)
		}
		_, alone := m.Alone(need)
		if alone { // pas d'échange entre cartes : le départ le plus sûr
			both("+" + PlaceAlone)
		} else {
			both("")
			if m.Uneven() {
				both("+" + PlaceFast)
			}
		}
		if need+Overhead*uint64(len(m.Active())-1) <= vram {
			both("+" + PlaceTogether)
		}
	default:
		add(mtp, ProfileMTP)
		out = append(out, ProfileFit)
		add(!gpu && m.Shared != "", ProfileFit+"+"+PlaceShared)
	}
	return out
}

// best rend le profil mesuré le plus rapide ; sans mesure, le premier qui n'a pas échoué.
func best(f Facts, m hw.Machine) (string, float64) {
	ps := Profiles(f, m)
	top, v := "", 0.0
	for _, p := range ps {
		if s := f.Measured[Key(LlamaCpp, p)]; s > v {
			top, v = p, s
		}
	}
	if top != "" {
		return top, v
	}
	for _, p := range ps {
		if f.Measured[Key(LlamaCpp, p)] >= 0 {
			return p, 0
		}
	}
	return ProfileFit, 0
}

// NCPUFFN : combien de couches doivent laisser leur FFN en RAM pour que tout le
// reste (attention, cache KV) tienne sur la carte. 0 : inutile ou insuffisant.
func NCPUFFN(f Facts, m hw.Machine) uint64 {
	need, vram := f.Total+f.KV+Overhead, m.UsableVRAM()
	if f.moe() || f.Layers == 0 || f.FFN == 0 || need <= vram || need-f.FFN > vram {
		return 0
	}
	per := f.FFN / f.Layers
	return min(f.Layers, (need-vram)/max(per, 1)+1)
}

// dense : tout ce qui sert à chaque token, avec le contexte et les tampons.
func dense(f Facts) uint64 { return f.Total - f.Experts + f.KV + Overhead }

// FluxLayers : combien de couches entières la carte peut prendre, le reste passant par
// la mémoire en séquences.
func FluxLayers(f Facts, m hw.Machine) uint64 {
	vram := m.UsableVRAM()
	if f.Layers == 0 || vram <= f.KV+Overhead {
		return 0
	}
	return min(f.Layers, (vram-f.KV-Overhead)/max(f.Total/f.Layers, 1))
}

// FluxRAM : mémoire laissée aux poids lus par séquences, contexte et tampons retirés.
func FluxRAM(m hw.Machine, f Facts) uint64 {
	keep := uint64(Overhead)
	if m.UsableVRAM() <= f.KV+Overhead {
		keep += f.KV
	}
	return m.FreeRAM() - min(m.FreeRAM(), keep)
}

// ContextFor choisit la taille du contexte : la plus grande dont le cache KV reste
// petit devant la mémoire et ne fait pas déborder le modèle. Un contexte trop court
// coupe une longue analyse avant sa fin. La mémoire libre compte, pas la totale : quand elle
// manque, un grand contexte vide prendrait la place des poids. Grow l'agrandit au besoin.
func ContextFor(i *gguf.Info, m hw.Machine) uint64 {
	vram, all := m.UsableVRAM(), m.UsableVRAM()+m.FreeRAM()
	const least = 8192
	place := func(ctx uint64) int { // 0 : carte, 1 : carte + RAM, 2 : déborde
		switch need := i.TotalBytes + i.KVBytes(ctx) + Overhead; {
		case need <= vram:
			return 0
		case need <= all:
			return 1
		}
		return 2
	}
	limit := i.ContextLength
	if limit == 0 {
		return least
	}
	for _, c := range []uint64{65536, 32768, 16384} {
		if c <= limit && i.KVBytes(c) <= all/8 && place(c) == place(least) {
			return c
		}
	}
	return min(least, limit)
}

// Larger rend un contexte deux fois plus grand s'il laisse le modèle à la même place (carte,
// carte et RAM, ou SSD) et si son cache KV reste sous le quart de la mémoire.
func Larger(i *gguf.Info, ctx uint64, m hw.Machine) (uint64, bool) {
	n := min(ctx*2, i.ContextLength)
	vram, all := m.UsableVRAM(), m.UsableVRAM()+m.UsableRAM()
	need := func(c uint64) uint64 { return i.TotalBytes + i.KVBytes(c) + Overhead }
	if n <= ctx || i.KVBytes(n) > all/4 || (need(ctx) <= vram) != (need(n) <= vram) || (need(ctx) <= all) != (need(n) <= all) {
		return ctx, false
	}
	return n, true
}
