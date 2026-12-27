package router

import "hub-ia/internal/hw"

// KV8 est la clé de mesure du contexte compressé : négative, ce modèle ne le supporte pas ici.
const KV8 = LlamaCpp + "/kv8"

// compact passe la mémoire de la conversation de 16 à 8 bits par valeur quand le modèle ne tient
// pas entièrement sur la carte (ou en RAM, sans carte) : elle prend presque moitié moins de
// place, et la place rendue sert aux poids. Quand tout tient, rien n'est changé.
func compact(f Facts, m hw.Machine) Facts {
	if !f.CanKV8 || f.KV8 || f.Measured[KV8] < 0 {
		return f
	}
	room := m.UsableVRAM()
	if room == 0 {
		room = m.FreeRAM()
	}
	if f.Total+f.KV+Overhead <= room {
		return f
	}
	f.saved = f.KV - f.KV/32*17 // blocs q8_0 : 34 octets pour 32 valeurs, au lieu de 64
	f.KV -= f.saved
	f.KV8 = true
	return f
}

// cacheRAM : llama-server garde d'anciennes conversations en RAM, jusqu'à 8 Go par défaut.
// Sur un PC modeste, ce serait autant de moins pour le modèle et les autres applications.
func cacheRAM(d Decision, f Facts, m hw.Machine) uint64 {
	used := d.Placement.RAM + Overhead
	if m.UsableVRAM() < f.KV+Overhead {
		used += f.KV
	}
	left := m.FreeRAM() - min(m.FreeRAM(), used)
	return min(8192, max(256, left/2>>20))
}

// Level est un niveau de compression proposé pour un modèle.
type Level struct {
	Name string  `json:"name"`
	Bits float64 `json:"-"` // bits par poids, en moyenne
	Note string  `json:"note"`
	Size uint64  `json:"size"`
	Fits string  `json:"fits"` // "gpu", "ram" (carte et RAM), "" : déborde encore
	Best bool    `json:"best,omitempty"`
}

var levels = []Level{
	{Name: "Q8_0", Bits: 8.5, Note: "qualité presque identique"},
	{Name: "Q6_K", Bits: 6.6, Note: "très bonne qualité"},
	{Name: "Q5_K_M", Bits: 5.7, Note: "bonne qualité"},
	{Name: "Q4_K_M", Bits: 4.9, Note: "le meilleur compromis"},
	{Name: "Q3_K_M", Bits: 4.0, Note: "qualité réduite, en dernier recours"},
}

// Levels liste les compressions qui font vraiment gagner de la place. Un modèle déjà compressé
// à 6 bits ou moins n'en a pas : le recompresser l'abîmerait trop, mieux vaut télécharger la
// bonne version. Best est la plus fidèle qui tienne sur la carte, sinon en mémoire ; jamais
// moins de 4 bits.
func Levels(f Facts, params uint64, m hw.Machine) (out []Level) {
	if f.Format != "gguf" || params == 0 {
		return nil
	}
	bits := float64(f.Total) * 8 / float64(params)
	if bits < 7.5 {
		return nil
	}
	rank := map[string]int{"gpu": 2, "ram": 1, "": 0}
	best := -1
	for _, l := range levels {
		if l.Bits > bits*0.85 {
			continue
		}
		l.Size = uint64(float64(params) * l.Bits / 8)
		switch need := l.Size + f.KV + Overhead; {
		case need <= m.UsableVRAM():
			l.Fits = "gpu"
		case need <= m.UsableVRAM()+m.UsableRAM():
			l.Fits = "ram"
		}
		out = append(out, l)
		if l.Bits > 4.5 && (best < 0 || rank[l.Fits] > rank[out[best].Fits]) {
			best = len(out) - 1
		}
	}
	if best >= 0 {
		if out[best].Fits == "" { // rien ne tient : autant prendre le plus léger des bons
			for i := range out {
				if out[i].Bits > 4.5 {
					best = i
				}
			}
		}
		out[best].Best = true
	}
	return out
}
