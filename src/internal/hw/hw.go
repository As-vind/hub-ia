// Package hw décrit la machine : RAM, cartes graphiques, débits mesurés.
package hw

import (
	"math/rand/v2"
	"os"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
)

const GB = 1e9

type GPU struct {
	Name   string  `json:"name"`
	Vendor string  `json:"vendor"`
	VRAM   uint64  `json:"vram"`
	Free   uint64  `json:"free,omitempty"`
	GBs    float64 `json:"gbs"` // débit mémoire crête, d'après le nom de la carte

	Index  int     `json:"index"`            // numéro donné par nvidia-smi
	Cap    float64 `json:"cap,omitempty"`    // génération CUDA (8.6 : RTX 30, 8.9 : RTX 40...)
	Driver float64 `json:"driver,omitempty"` // version du pilote NVIDIA
	Load   int     `json:"-"`                // part du temps où la carte calcule, en %
	Device string  `json:"device,omitempty"` // nom chez llama.cpp : CUDA0, Vulkan1...
	Vulkan string  `json:"vulkan,omitempty"` // son nom Vulkan, s'il en a un
	Why    string  `json:"why,omitempty"`    // pourquoi elle ne sert pas ; vide : elle sert
}

type Machine struct {
	OS       string  `json:"os"`
	CPU      string  `json:"cpu,omitempty"`
	Cores    int     `json:"cores"`     // processeurs logiques
	Physical int     `json:"physical"`  // cœurs physiques performants : le bon nombre de threads
	DiskFree uint64  `json:"disk_free"` // place libre là où sont les modèles
	RAM      uint64  `json:"ram"`
	RAMAvail uint64  `json:"ram_avail"`
	RAMGBs   float64 `json:"ram_gbs"` // mesuré
	GPUs     []GPU   `json:"gpus"`
	DiskGBs  float64 `json:"disk_gbs"` // mesuré sur le plus gros modèle présent, sinon supposé
	DiskReal bool    `json:"disk_measured"`
	Forced   bool    `json:"forced,omitempty"` // valeurs imposées par la configuration
	Shared   string  `json:"shared,omitempty"` // puce graphique du processeur, quand il n'y a pas de carte
}

// DefaultDiskGBs est supposé tant qu'aucun fichier assez gros n'a pu être lu.
const DefaultDiskGBs = 1.0

// Detect mesure la machine (moins d'une seconde, disque exclu).
func Detect() Machine {
	total, avail := memory()
	name, phys := cpu()
	return Machine{OS: runtime.GOOS, CPU: name, Cores: runtime.NumCPU(), Physical: max(1, min(phys, runtime.NumCPU())), RAM: total, RAMAvail: avail,
		RAMGBs: ramBandwidth(300 * time.Millisecond), GPUs: gpus(), DiskGBs: DefaultDiskGBs}
}

// Available relit la mémoire vive disponible.
func Available() uint64 { _, a := memory(); return a }

// UsableRAM retire la part du système : 12 % ou 3 Go (4 Go sous Windows), le plus grand des deux.
func (m Machine) UsableRAM() uint64 {
	keep := uint64(3e9)
	if m.OS == "windows" {
		keep = 4e9
	}
	keep = max(keep, m.RAM/100*12)
	if m.RAM <= keep {
		return 0
	}
	return m.RAM - keep
}

// FreeRAM est la mémoire utilisable maintenant : la part du système est retirée, et ce que
// les autres applications occupent aussi. Sans relevé, c'est UsableRAM.
func (m Machine) FreeRAM() uint64 {
	if m.RAMAvail > 0 {
		return min(m.RAMAvail, m.UsableRAM())
	}
	return m.UsableRAM()
}

var sink atomic.Uint64

// ramBandwidth : un goroutine par cœur additionne un tampon de 64 Mo, bien plus
// grand que les caches. Mesure un plancher : le noyau AVX d'un moteur fait un peu mieux.
func ramBandwidth(d time.Duration) float64 {
	n := runtime.NumCPU()
	if _, a := memory(); a > 0 {
		n = max(1, min(n, int(a/4/(64<<20))))
	}
	bufs := make([][]uint64, n)
	var wg sync.WaitGroup
	for i := range bufs {
		wg.Go(func() {
			b := make([]uint64, 8<<20)
			for j := range b {
				b[j] = uint64(j)
			}
			bufs[i] = b
		})
	}
	wg.Wait()
	var bytes atomic.Uint64
	start := time.Now()
	for _, b := range bufs {
		wg.Go(func() {
			var s0, s1, s2, s3 uint64
			for time.Since(start) < d {
				for j := 0; j+32 <= len(b); j += 32 { // une ligne de cache sur quatre suffit à la charger
					s0 += b[j]
					s1 += b[j+8]
					s2 += b[j+16]
					s3 += b[j+24]
				}
				bytes.Add(uint64(len(b)) * 8)
			}
			sink.Add(s0 + s1 + s2 + s3)
		})
	}
	wg.Wait()
	bw := float64(bytes.Load()) / time.Since(start).Seconds() / GB
	bufs = nil
	runtime.GC()
	return round1(bw)
}

// MeasureDisk lit pendant d des blocs de 1 Mo au hasard dans un fichier, 16 à la
// fois et sans passer par le cache du système : le motif d'accès des experts streamés.
func MeasureDisk(path string, d time.Duration) (float64, bool) {
	v, ok := measureDisk(path, d)
	if ok && v < 0.5 { // un disque qui sort de veille, ou un antivirus qui passe : on lui laisse une seconde chance
		w, _ := measureDisk(path, d)
		v = max(v, w)
	}
	return v, ok
}

func measureDisk(path string, d time.Duration) (float64, bool) {
	const block = 1 << 20
	st, err := os.Stat(path)
	if err != nil || st.Size() < 256<<20 {
		return 0, false
	}
	blocks := st.Size() / block
	var bytes atomic.Uint64
	var wg sync.WaitGroup
	start := time.Now()
	for range 16 {
		wg.Go(func() {
			f, err := openDirect(path)
			if err != nil {
				return
			}
			defer f.Close()
			raw := make([]byte, block+4096)
			off := (4096 - int(uintptr(unsafe.Pointer(&raw[0]))%4096)) % 4096
			buf := raw[off : off+block]
			for time.Since(start) < d {
				n, err := f.ReadAt(buf, rand.Int64N(blocks)*block)
				if err != nil {
					return
				}
				bytes.Add(uint64(n))
			}
		})
	}
	wg.Wait()
	if bytes.Load() == 0 {
		return 0, false
	}
	return round2(float64(bytes.Load()) / time.Since(start).Seconds() / GB), true
}

// ProbeDisk mesure le disque de dir quand aucun modèle n'y est encore : un fichier
// d'essai de 512 Mo est écrit, relu hors cache, puis effacé.
func ProbeDisk(dir string) (float64, bool) {
	const size = 512 << 20
	if FreeSpace(dir) < 4*size {
		return 0, false
	}
	f, err := os.CreateTemp(dir, ".vsollama-essai-*")
	if err != nil {
		return 0, false
	}
	defer os.Remove(f.Name())
	b := make([]byte, 8<<20)
	r := rand.NewChaCha8([32]byte{1}) // données incompressibles : certains SSD trichent sur les zéros
	r.Read(b)
	for range size / len(b) {
		if _, err := f.Write(b); err != nil {
			f.Close()
			return 0, false
		}
	}
	f.Sync()
	f.Close()
	return MeasureDisk(f.Name(), 700*time.Millisecond)
}

// Débits crête de cartes grand public (Go/s), valeurs constructeur.
var cards = []struct {
	re  *regexp.Regexp
	gbs float64
}{
	{regexp.MustCompile(`5090 laptop|5080 laptop`), 896}, {regexp.MustCompile(`5070 ti laptop`), 672},
	{regexp.MustCompile(`50[67]0 laptop`), 384}, {regexp.MustCompile(`4090 laptop`), 576}, {regexp.MustCompile(`4080 laptop`), 432},
	{regexp.MustCompile(`40[67]0 laptop`), 256}, {regexp.MustCompile(`4050 laptop|3050.* laptop`), 192},
	{regexp.MustCompile(`30[78]0.* laptop`), 448}, {regexp.MustCompile(`3060 laptop`), 336},
	{regexp.MustCompile(`5090`), 1792}, {regexp.MustCompile(`5080`), 960}, {regexp.MustCompile(`5070 ti`), 896},
	{regexp.MustCompile(`5070`), 672}, {regexp.MustCompile(`5060`), 448}, {regexp.MustCompile(`4090`), 1008},
	{regexp.MustCompile(`4080|4070 ti super`), 717}, {regexp.MustCompile(`4070`), 504}, {regexp.MustCompile(`4060`), 272},
	{regexp.MustCompile(`3090|3080 ti`), 912}, {regexp.MustCompile(`3080`), 760}, {regexp.MustCompile(`3070|3060 ti`), 448},
	{regexp.MustCompile(`3060`), 360}, {regexp.MustCompile(`2080 ti`), 616}, {regexp.MustCompile(`20[78]0`), 448},
	{regexp.MustCompile(`2060`), 336}, {regexp.MustCompile(`gtx 16`), 192},
	{regexp.MustCompile(`9070`), 640}, {regexp.MustCompile(`9060`), 320}, {regexp.MustCompile(`7900 xt`), 800},
	{regexp.MustCompile(`7800`), 624}, {regexp.MustCompile(`7[67]00`), 288}, {regexp.MustCompile(`6[89]00`), 512},
}

func cardGBs(name string, vram uint64) float64 {
	n := strings.ToLower(name)
	for _, c := range cards {
		if c.re.MatchString(n) {
			return c.gbs
		}
	}
	switch gb := float64(vram) / GB; { // carte inconnue : débit usuel pour cette taille
	case gb < 7:
		return 192
	case gb < 14:
		return 300
	default:
		return 450
	}
}

func round1(f float64) float64 { return float64(int(f*10+.5)) / 10 }
func round2(f float64) float64 { return float64(int(f*100+.5)) / 100 }
