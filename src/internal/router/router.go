// Package router choisit le moteur d'un modèle et estime son placement et sa vitesse.
//
// La décision est une fonction pure (Facts, Machine) -> Decision : elle se teste
// sans moteur ni carte graphique.
package router

import (
	"fmt"
	"math"
	"strings"

	"hub-ia/internal/gguf"
	"hub-ia/internal/hw"
)

const (
	LlamaCpp = "llama.cpp"
	Colibri  = "colibri"
	Ollama   = "ollama"
)

// Modes de placement, du plus rapide au plus lent.
const (
	ModeGPU    = "gpu"    // tout sur la carte
	ModeHybrid = "hybrid" // carte + RAM
	ModeRAM    = "ram"    // tout en RAM
	ModeStream = "stream" // colibrì : dense en mémoire, experts lus sur le disque
	ModeMmap   = "mmap"   // llama.cpp : le système pagine le fichier, sans cache d'experts
	ModeNone   = "none"
)

// Facts est tout ce que le routeur sait d'un modèle.
type Facts struct {
	Format      string // "gguf", "safetensors", ou une clé de foreign
	Quant       string
	Arch        string
	Total       uint64
	Experts     uint64  // octets d'experts routés
	Embedding   uint64  // table d'entrée
	ActiveShare float64 // part des experts lue par token (experts_used / experts)
	KV          uint64  // cache KV pour le contexte demandé
	ColibriOK   bool
	ColibriWhy  string // pourquoi colibrì ne peut pas le lire
	LlamaWhy    string // pourquoi llama.cpp ne peut pas le lire ; vide : il peut
	Forced      string // moteur imposé par la configuration
	MTP         bool   // couches de prédiction multi-tokens dans le fichier
	FFN         uint64 // octets de FFN denses
	Layers      uint64
	CanMTP      bool               // ce llama-server connaît --spec-type draft-mtp
	CanCache    bool               // ... et --moe-cache-fit
	CanFlux     bool               // le module « mémoire par séquences » est là et va avec ce llama-server
	CanKV8      bool               // ... et --cache-type-k : contexte sur 8 bits
	KV8         bool               // KV est déjà compté compressé, voir compact
	saved       uint64             // octets gagnés ainsi
	Measured    map[string]float64 // tok/s mesurés ici, par « moteur » ou « moteur/profil » ; négatif : échec
}

// FactsOf extrait les faits d'un en-tête GGUF.
func FactsOf(i *gguf.Info, ctx uint64) Facts {
	f := Facts{Format: "gguf", Arch: i.Arch, Total: i.TotalBytes, Embedding: i.EmbeddingBytes, MTP: i.MTP > 0, FFN: i.FFNBytes, Layers: i.Layers}
	if i.ContextLength > 0 {
		ctx = min(ctx, i.ContextLength)
	}
	f.KV = i.KVBytes(ctx)
	if i.IsMoE() {
		f.Experts = i.ExpertBytes
		f.ActiveShare = float64(i.ExpertsUsed) / float64(i.Experts)
	}
	return f
}

func (f Facts) moe() bool { return f.Experts > 0 && f.ActiveShare > 0 }

type Placement struct {
	GPU  uint64 `json:"gpu"`
	RAM  uint64 `json:"ram"`
	Disk uint64 `json:"disk"`
}

type Decision struct {
	Engine      string    `json:"engine"`
	Profile     string    `json:"profile,omitempty"` // réglage de llama-server, voir profiles.go
	Setting     string    `json:"setting,omitempty"` // le même, en clair
	NCPUFFN     uint64    `json:"n_cpu_ffn,omitempty"`
	FluxRAM     uint64    `json:"flux_ram,omitempty"`     // « flux » : mémoire donnée aux poids
	FluxGPU     uint64    `json:"flux_layers,omitempty"`  // « flux » : couches sur la carte
	FluxExperts bool      `json:"flux_experts,omitempty"` // « flux » : seuls les experts restent hors de la carte
	KV8         bool      `json:"kv8,omitempty"`          // contexte compressé sur 8 bits
	CacheRAM    uint64    `json:"cache_ram,omitempty"`    // Mio pour d'anciennes conversations
	Need        uint64    `json:"need,omitempty"`         // poids, contexte et tampons
	Mode        string    `json:"mode"`
	Reason      string    `json:"reason"`
	Warning     string    `json:"warning,omitempty"`
	Placement   Placement `json:"placement"`
	// Débit estimé en tokens/s, bas et haut ; Measured le remplace dès qu'il existe.
	Low      float64 `json:"low,omitempty"`
	High     float64 `json:"high,omitempty"`
	Measured float64 `json:"measured,omitempty"`
}

// Overhead : tampons de calcul d'un moteur, hors poids et cache KV.
const Overhead = 600e6

// foreign : formats reconnus dans le dossier, mais écrits pour un autre logiciel.
var foreign = map[string]string{
	"onnx":       "format ONNX, fait pour être intégré dans une application. Prenez le même modèle en GGUF",
	"mlx":        "format MLX, réservé aux Mac. Prenez le même modèle en GGUF",
	"exl2":       "format EXL2, dont le moteur n'est plus développé. Prenez le même modèle en GGUF",
	"exl3":       "format EXL3 : demande une carte NVIDIA et TabbyAPI, à déclarer dans « extra_engines ». Sinon, prenez le même modèle en GGUF",
	"checkpoint": "fichier safetensors seul, sans config.json : c'est en général un modèle d'images pour ComfyUI, que Hub-IA ne fait pas tourner",
}

// Decide applique la règle de routage :
//
//  1. un moteur imposé est respecté s'il sait lire le modèle ;
//  2. le modèle tient en VRAM + RAM : llama.cpp, sauf si colibrì a été mesuré
//     plus rapide ici ;
//  3. il déborde, c'est un MoE que colibrì sait lire et sa partie dense tient en
//     mémoire : colibrì en streaming ;
//  4. sinon llama.cpp en mmap, avec un avertissement (jamais colibrì).
//
// Un modèle « tient » d'après la mémoire réellement libre (hw.Machine.FreeRAM) : un modèle
// dense relit sinon le disque en boucle, même quand la RAM totale paraît suffisante.
func Decide(f Facts, m hw.Machine) Decision {
	d := decide(compact(f, m), m)
	if d.Engine != LlamaCpp { // colibrì gère son contexte à sa façon
		f.CanKV8 = false
		return decide(f, m)
	}
	return d
}

func decide(f Facts, m hw.Machine) Decision {
	vram, ram := m.UsableVRAM(), m.FreeRAM()
	need := f.Total + f.KV + Overhead
	fits := need <= vram+ram

	switch f.Format {
	case "gguf":
	case "safetensors":
		if !f.ColibriOK {
			if q := strings.ToUpper(f.Quant); q == "AWQ" || q == "GPTQ" {
				return Decision{Mode: ModeNone, Reason: "compression " + q + ", faite pour les serveurs à carte NVIDIA. Prenez le même modèle en GGUF, qui utilise aussi le processeur et la RAM"}
			}
			return Decision{Mode: ModeNone, Reason: "dossier safetensors : llama.cpp ne lit que le GGUF, et colibrì le refuse : " + orUnknown(f.ColibriWhy)}
		}
		return finish(colibri(f, m, fits, "dossier safetensors d'une famille prise en charge par colibrì"), f, m)
	case "onnx", "mlx", "exl2", "exl3", "checkpoint":
		return Decision{Mode: ModeNone, Reason: foreign[f.Format]}
	default:
		return Decision{Mode: ModeNone, Reason: "format " + f.Format + " : demande un moteur externe (ex. TabbyAPI) déclaré dans la configuration"}
	}

	if f.Forced == Colibri {
		if f.ColibriOK {
			return finish(colibri(f, m, fits, "moteur imposé par la configuration"), f, m)
		}
		d := llama(f, m, fits)
		d.Warning = join("colibrì était imposé mais ne lit pas ce modèle : "+orUnknown(f.ColibriWhy), d.Warning)
		return finish(d, f, m)
	}
	if f.Forced == LlamaCpp && f.LlamaWhy == "" {
		d := llama(f, m, fits)
		d.Reason = "moteur imposé par la configuration ; " + d.Reason
		return finish(d, f, m)
	}
	if f.LlamaWhy != "" {
		if f.ColibriOK {
			return finish(colibri(f, m, fits, f.LlamaWhy+", colibrì lit ce modèle"), f, m)
		}
		return Decision{Mode: ModeNone, Reason: f.LlamaWhy + ", et colibrì ne lit pas ce modèle : " + orUnknown(f.ColibriWhy)}
	}
	_, l := best(f, m)
	c := f.Measured[Colibri]
	if fits {
		if f.ColibriOK && l > 0 && c > l*1.1 {
			return finish(colibri(f, m, fits, fmt.Sprintf("tient en mémoire, et colibrì est mesuré plus rapide ici (%.1f contre %.1f tok/s)", c, l)), f, m)
		}
		return finish(llama(f, m, fits), f, m)
	}
	if f.moe() && f.ColibriOK {
		if dense := f.Total - f.Experts + f.KV + Overhead; dense <= vram+ram && c >= 0 {
			if c > 0 && l > c*1.1 {
				d := llama(f, m, fits)
				d.Reason += fmt.Sprintf(", mais llama.cpp est mesuré plus rapide ici (%.1f contre %.1f tok/s)", l, c)
				return finish(d, f, m)
			}
			return finish(colibri(f, m, fits, fmt.Sprintf("MoE de %s, plus le contexte et les tampons, pour %s de mémoire utilisable : experts lus sur le disque à la demande", gb(f.Total), gb(vram+ram))), f, m)
		}
		d := llama(f, m, fits)
		d.Warning = join("même la partie dense ("+gb(f.Total-f.Experts)+") dépasse la mémoire : le streaming d'experts n'y peut rien", d.Warning)
		return finish(d, f, m)
	}
	d := llama(f, m, fits)
	if f.moe() {
		d.Warning = join("MoE trop gros, mais colibrì ne lit pas ce modèle : "+orUnknown(f.ColibriWhy), d.Warning)
	}
	return finish(d, f, m)
}

// Prepare calcule ce dont le profil de la décision a besoin pour démarrer.
func Prepare(d *Decision, f Facts, m hw.Machine) {
	f = compact(f, m)
	d.KV8, d.CacheRAM = f.KV8, cacheRAM(*d, f, m)
	switch d.Profile {
	case ProfileFFN, ProfileFFNMTP:
		d.NCPUFFN = NCPUFFN(f, m)
	case ProfileFlux, ProfileFluxMTP:
		flux(d, f, m)
	}
}

// flux complète une décision « mémoire par séquences ».
func flux(d *Decision, f Facts, m hw.Machine) {
	d.Mode, d.FluxRAM = ModeStream, FluxRAM(m, f)
	d.Warning = "plus gros que la mémoire : le SSD fixe la vitesse"
	if short(f, m) {
		d.Warning = busyRAM(f, m)
	}
	if f.moe() { // même principe que colibrì, donc même estimation
		c := colibri(f, m, false, "")
		d.Placement, d.Low, d.High = c.Placement, c.Low, c.High
		if dense(f) <= m.UsableVRAM() {
			d.FluxGPU, d.FluxExperts = f.Layers+1, true
		}
		return
	}
	d.FluxGPU = FluxLayers(f, m)
	total := float64(f.Total)
	onCard := total * float64(d.FluxGPU) / float64(max(f.Layers, 1))
	inRAM := math.Min(total-onCard, float64(d.FluxRAM))
	disk := total - onCard - inRAM
	d.Placement = Placement{GPU: uint64(onCard), RAM: uint64(inRAM), Disk: uint64(disk)}
	// Le disque lit pendant que le processeur calcule : le plus lent des deux compte.
	pass := math.Max(1/speed(m, onCard, 0, disk), 1/speed(m, onCard, total-onCard, 0))
	d.Low, d.High = 0.6/pass, 1/pass
	if d.Profile == ProfileFluxMTP { // tokens prédits et acceptés à chaque passage
		d.High = 1.6 / pass
	}
}

// short : le modèle tiendrait sur ce PC, mais d'autres applications occupent la mémoire.
func short(f Facts, m hw.Machine) bool {
	need := f.Total + f.KV + Overhead
	return need > m.UsableVRAM()+m.FreeRAM() && need <= m.UsableVRAM()+m.UsableRAM()
}

func busyRAM(f Facts, m hw.Machine) string {
	return "il manque " + gb(f.Total+f.KV+Overhead-m.UsableVRAM()-m.FreeRAM()) + " de mémoire libre : une partie du modèle sera lue sur le SSD, bien plus lentement. Fermez des applications (navigateur, jeux) avant de le lancer"
}

const slowPaging = "ce modèle dense ne tient pas dans la mémoire libre : le système relira le fichier depuis le disque à chaque token (très lent). Prenez un modèle plus léger (7-8B en Q4), un quant plus bas (IQ2), ou un modèle MoE."

func finish(d Decision, f Facts, m hw.Machine) Decision {
	d.Need = f.Total + f.KV + Overhead
	if d.Engine == LlamaCpp {
		p, v := best(f, m)
		d.Profile, d.Measured = p, max(v, 0)
		d.Setting = label(p)
		if f.KV8 {
			d.Setting += ", contexte compressé (" + gb(f.saved) + " gagnés)"
		}
		Prepare(&d, f, m)
		if d.Mode == ModeMmap && (p == ProfileCache || p == ProfileCacheMTP) {
			// Le cache d'experts de llama.cpp lit les experts manquants sur le disque sans
			// passer par la pagination : même principe, donc même estimation que colibrì.
			c := colibri(f, m, false, "")
			d.Mode, d.Placement, d.Low, d.High = ModeStream, c.Placement, c.Low, c.High
			d.Warning = ""
		}
	} else {
		d.Measured = max(f.Measured[d.Engine], 0)
	}
	if d.Warning == slowPaging {
		switch {
		case short(f, m): // une vitesse mesurée mémoire libre ne prouve rien ici
			d.Warning, d.Measured = busyRAM(f, m), 0
		case d.Measured >= 3:
			d.Warning = "" // la mesure dit le contraire
		}
	}
	d.Low, d.High = round(d.Low), round(d.High)
	return d
}

// Rendements : part du débit crête (carte) ou mesuré (RAM) qu'un décodage atteint.
// Valeurs ajustées par le projet colibrì sur ses propres mesures (c/model_fit.py).
const (
	gpuEff = 0.65
	cpuEff = 0.80
)

// speed convertit en tok/s les octets lus par token sur chaque étage.
func speed(m hw.Machine, onGPU, onRAM, onDisk float64) float64 {
	t := 0.002 // coût fixe par token : échantillonnage, petites opérations
	if onGPU > 0 {
		t += onGPU / (m.GPUGBs() * hw.GB * gpuEff)
	}
	ramBW := m.RAMGBs
	if ramBW <= 0 {
		ramBW = 30
	}
	t += onRAM / (ramBW * hw.GB * cpuEff)
	disk := m.DiskGBs
	if disk <= 0 {
		disk = hw.DefaultDiskGBs
	}
	return 1 / (t + onDisk/(disk*hw.GB))
}

func llama(f Facts, m hw.Machine, fits bool) Decision {
	vram, ram := m.UsableVRAM(), m.FreeRAM()
	d := Decision{Engine: LlamaCpp}
	dense := float64(f.Total - f.Experts - min(f.Embedding, f.Total-f.Experts))
	active := dense + float64(f.Experts)*f.ActiveShare
	switch {
	case f.Total+f.KV+Overhead <= vram:
		d.Mode, d.Reason = ModeGPU, "tient entièrement en VRAM"
		if g, ok := m.Alone(f.Total + f.KV + Overhead); ok {
			m.GPUs = []hw.GPU{g}
		} else if n := len(m.Active()); n > 1 {
			d.Reason = fmt.Sprintf("tient sur %d cartes réunies (%s utilisables)", n, gb(vram))
		}
		d.Placement = Placement{GPU: f.Total}
		d.High = speed(m, active, 0, 0)
	case fits && vram > 0:
		onCard := min(f.Total, vram-min(vram, f.KV+Overhead))
		share := float64(onCard) / float64(f.Total)
		d.Mode, d.Reason = ModeHybrid, "tient en VRAM + RAM"
		d.Placement = Placement{GPU: onCard, RAM: f.Total - onCard}
		if f.moe() { // llama.cpp garde d'abord les tenseurs denses sur la carte
			denseOn := min(1, float64(onCard)/float64(f.Total-f.Experts))
			left := math.Max(0, float64(onCard)-float64(f.Total-f.Experts)) / float64(f.Experts)
			ex := float64(f.Experts) * f.ActiveShare
			d.High = speed(m, dense*denseOn+ex*left, dense*(1-denseOn)+ex*(1-left), 0)
		} else {
			d.High = speed(m, active*share, active*(1-share), 0)
		}
	case fits:
		d.Mode, d.Reason = ModeRAM, "tient en RAM"
		d.Placement = Placement{RAM: f.Total}
		d.High = speed(m, 0, active, 0)
	default:
		inMem := min(f.Total, vram+ram-min(vram+ram, f.KV+Overhead))
		onCard := min(inMem, vram-min(vram, f.KV+Overhead))
		d.Mode, d.Reason = ModeMmap, "dépasse la mémoire libre ("+gb(vram+ram)+")"
		d.Placement = Placement{GPU: onCard, RAM: inMem - onCard, Disk: f.Total - inMem}
		d.Warning = slowPaging
		miss := 1 - float64(inMem)/float64(f.Total)
		d.High = speed(m, 0, active*(1-miss), active*miss)
		// Un modèle dense est lu en boucle : un cache LRU peut alors tout rater.
		d.Low = speed(m, 0, 0, active)
		return d
	}
	d.Low = d.High * 0.7
	return d
}

func colibri(f Facts, m hw.Machine, fits bool, why string) Decision {
	d := llama(f, m, true)
	d.Engine, d.Reason, d.Warning = Colibri, why, ""
	if fits {
		return d
	}
	vram, ram := m.UsableVRAM(), m.FreeRAM()
	budget := vram + ram
	resident := f.Total - f.Experts
	cache := budget - min(budget, resident+f.KV+Overhead)
	frac := math.Min(1, float64(cache)/float64(max(f.Experts, 1)))
	// Les routeurs choisissent certains experts bien plus souvent que d'autres :
	// un cache qui en tient une fraction p sert environ racine(p) des lectures
	// (ajustement de c/model_fit.py sur les exécutions mesurées par colibrì).
	hit := math.Sqrt(frac)
	ex := float64(f.Experts) * f.ActiveShare
	dense := float64(resident - min(f.Embedding, resident))
	onCard := math.Min(dense, float64(vram))
	d.Mode = ModeStream
	d.Placement.GPU = min(vram, resident+cache)
	d.Placement.RAM = resident + cache - d.Placement.GPU
	d.Placement.Disk = f.Total - resident - cache
	d.High = speed(m, onCard, dense-onCard+ex*hit, ex*(1-hit))
	d.Low = d.High / 2 // le taux de succès du cache dépend des questions posées
	return d
}

func round(x float64) float64 {
	switch {
	case x >= 10:
		return math.Round(x)
	case x >= 1:
		return math.Round(x*10) / 10
	}
	return math.Round(x*100) / 100
}

func gb(b uint64) string { return fmt.Sprintf("%.1f Go", float64(b)/1e9) }

func orUnknown(s string) string {
	if s == "" {
		return "raison inconnue"
	}
	return s
}

func join(a, b string) string {
	if b == "" {
		return a
	}
	return a + " ; " + b
}
