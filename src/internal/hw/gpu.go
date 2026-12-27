package hw

import (
	"context"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// reserve : ce qui reste libre sur chaque carte pour le pilote, l'affichage et les tampons de calcul.
const reserve = 1e9

func (g GPU) usable() uint64 {
	if g.Why != "" || g.VRAM <= reserve {
		return 0
	}
	return g.VRAM - reserve
}

// Active rend les cartes que le moteur sait utiliser.
func (m Machine) Active() (out []GPU) {
	for _, g := range m.GPUs {
		if g.usable() > 0 {
			out = append(out, g)
		}
	}
	return
}

// UsableVRAM additionne la mémoire des cartes utilisables, moins la réserve de chacune.
func (m Machine) UsableVRAM() (t uint64) {
	for _, g := range m.GPUs {
		t += g.usable()
	}
	return
}

// Several : au moins deux cartes, que llama.cpp sait nommer. On peut alors choisir qui fait quoi.
func (m Machine) Several() bool {
	a := m.Active()
	return len(a) > 1 && !slices.ContainsFunc(a, func(g GPU) bool { return g.Device == "" })
}

// Uneven : des cartes de vitesses différentes, donc une répartition à soigner.
func (m Machine) Uneven() bool {
	lo, hi := 0.0, 0.0
	for _, g := range m.Active() {
		if lo == 0 || g.GBs < lo {
			lo = g.GBs
		}
		hi = max(hi, g.GBs)
	}
	return hi > lo*1.15
}

// GPUGBs est le débit d'ensemble quand les cartes travaillent l'une après l'autre,
// chacune sur une part du modèle proportionnelle à sa mémoire.
func (m Machine) GPUGBs() float64 {
	var t float64
	total := float64(m.UsableVRAM())
	for _, g := range m.Active() {
		if g.GBs > 0 {
			t += float64(g.usable()) / total / g.GBs
		}
	}
	if t == 0 {
		return 0
	}
	return 1 / t
}

// Alone cherche la carte la plus rapide qui peut porter need à elle seule.
func (m Machine) Alone(need uint64) (best GPU, ok bool) {
	for _, g := range m.Active() {
		if g.usable() >= need && (!ok || g.GBs > best.GBs) {
			best, ok = g, true
		}
	}
	return
}

// ShareBySpeed partage need pour un calcul en même temps : chaque carte reçoit une part
// proportionnelle à sa vitesse, pour qu'elles finissent ensemble, sans dépasser sa mémoire.
// Les parts suivent l'ordre d'Active et font 1 ; nil si l'ensemble ne tient pas.
func (m Machine) ShareBySpeed(need uint64) []float64 {
	a := m.Active()
	out := make([]float64, len(a))
	full := make([]bool, len(a))
	left := float64(need)
	if need == 0 || need > m.UsableVRAM() {
		return nil
	}
	for left > 0 {
		var rate float64
		for i, g := range a {
			if !full[i] {
				rate += max(g.GBs, 1)
			}
		}
		if rate == 0 {
			break
		}
		capped := false
		for i, g := range a {
			if room := float64(g.usable()); !full[i] && left*max(g.GBs, 1)/rate > room {
				out[i], full[i], capped = room, true, true
			}
		}
		if capped { // la part refusée par une carte pleine se répartit sur les autres
			left = float64(need)
			for i := range a {
				if full[i] {
					left -= out[i]
				}
			}
			continue
		}
		for i, g := range a {
			if !full[i] {
				out[i] = left * max(g.GBs, 1) / rate
			}
		}
		left = 0
	}
	for i := range out {
		out[i] /= float64(need)
	}
	return out
}

// ShareFastFirst remplit la carte la plus rapide d'abord : quand les cartes travaillent
// l'une après l'autre, chaque couche gagne à être sur la plus rapide.
func (m Machine) ShareFastFirst(need uint64) []float64 {
	a := m.Active()
	if need == 0 || need > m.UsableVRAM() {
		return nil
	}
	order := make([]int, len(a))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(x, y int) int { return int(a[y].GBs - a[x].GBs) })
	fill := 0.95 // une couche ne se coupe pas : on garde de quoi arrondir
	if float64(need) > fill*float64(m.UsableVRAM()) {
		fill = 1
	}
	out, left := make([]float64, len(a)), float64(need)
	for _, i := range order {
		v := min(left, fill*float64(a[i].usable()))
		out[i] = v / float64(need)
		left -= v
	}
	return out
}

func gpus() []GPU {
	out := nvidia()
	return dropIntegrated(append(out, otherGPUs(len(out) > 0)...))
}

// Puces intégrées au processeur : « Radeon 780M », « Radeon(TM) Graphics », « Iris Xe », « UHD »...
var integrated = regexp.MustCompile(`(?i)\bu?hd graphics|\biris\b|\bradeon(\(tm\))?( rx)?( vega)?( \d+)? graphics$|\b[678]\d0m\b|\b8[0-9]{2}s\b|arc\(tm\) (\d+[tv] )?(gpu|graphics)`)

// dropIntegrated écarte la puce du processeur quand une vraie carte est là : elle est
// bien plus lente et sa mémoire est prise sur la RAM.
func dropIntegrated(all []GPU) []GPU {
	real := slices.DeleteFunc(slices.Clone(all), func(g GPU) bool { return integrated.MatchString(g.Name) })
	if len(real) == 0 {
		return all
	}
	return real
}

func nvidia() []GPU {
	for _, fields := range []string{"index,name,memory.total,memory.free,utilization.gpu,driver_version,compute_cap",
		"index,name,memory.total,memory.free"} { // un vieux pilote refuse toute la question pour un champ inconnu
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		cmd := exec.CommandContext(ctx, "nvidia-smi", "--query-gpu="+fields, "--format=csv,noheader,nounits")
		HideWindow(cmd)
		b, err := cmd.Output()
		cancel()
		if err == nil {
			return ParseNvidiaSMI(string(b))
		}
	}
	return nil
}

// ParseNvidiaSMI lit une carte par ligne, dans l'ordre des champs demandés ; [N/A] donne 0.
func ParseNvidiaSMI(s string) (out []GPU) {
	for line := range strings.Lines(s) {
		f := strings.Split(strings.TrimSpace(line), ",")
		if len(f) < 4 {
			continue
		}
		for len(f) < 7 {
			f = append(f, "")
		}
		for i := range f {
			f[i] = strings.TrimSpace(f[i])
		}
		mib := func(s string) uint64 { v, _ := strconv.ParseUint(s, 10, 64); return v << 20 }
		g := GPU{Name: f[1], Vendor: "NVIDIA", VRAM: mib(f[2]), Free: mib(f[3])}
		g.Index, _ = strconv.Atoi(f[0])
		g.Load, _ = strconv.Atoi(f[4])
		if p := strings.SplitN(f[5], ".", 3); len(p) > 1 { // 580.65.06 sous Linux
			g.Driver, _ = strconv.ParseFloat(p[0]+"."+p[1], 64)
		}
		g.Cap, _ = strconv.ParseFloat(f[6], 64)
		g.GBs = cardGBs(g.Name, g.VRAM)
		out = append(out, g)
	}
	return
}

// Card est l'état d'une carte à un instant donné.
type Card struct {
	Index int    `json:"index"`
	Free  uint64 `json:"free"`
	Load  int    `json:"load"`
}

// Cards relève les cartes NVIDIA : mémoire libre et activité. Vide sans nvidia-smi.
func Cards() (out []Card) {
	for _, g := range nvidia() {
		out = append(out, Card{g.Index, g.Free, g.Load})
	}
	return
}

// FreeVRAM additionne la mémoire libre des cartes NVIDIA (0 sans nvidia-smi).
func FreeVRAM() (n uint64) {
	for _, c := range Cards() {
		n += c.Free
	}
	return n
}

// Describe complète une carte dont on ne connaît que le nom et la mémoire.
func Describe(g GPU) GPU {
	if g.GBs == 0 {
		g.GBs = cardGBs(g.Name, g.VRAM)
	}
	return g
}
