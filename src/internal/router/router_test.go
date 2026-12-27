package router

import (
	"strings"
	"testing"

	"vsollama/internal/gguf"
	"vsollama/internal/hw"
)

func TestDecide(t *testing.T) {
	const G = 1_000_000_000
	pc := hw.Machine{OS: "windows", RAM: 32 * G, RAMGBs: 50, DiskGBs: 3, GPUs: []hw.GPU{{VRAM: 8 * G, GBs: 270}}}
	noGPU := pc
	noGPU.GPUs = nil
	moe := func(total, experts uint64, ok bool) Facts {
		return Facts{Format: "gguf", Total: total, Experts: experts, ActiveShare: 8.0 / 256, KV: G, ColibriOK: ok, ColibriWhy: "architecture absente"}
	}
	dense := func(total uint64) Facts { return Facts{Format: "gguf", Total: total, KV: G / 2} }
	with := func(f Facts, g func(*Facts)) Facts { g(&f); return f }

	for _, c := range []struct {
		name         string
		f            Facts
		m            hw.Machine
		engine, mode string
		warn         bool
	}{
		{"dense en VRAM", dense(5 * G), pc, LlamaCpp, ModeGPU, false},
		{"dense hybride", dense(18 * G), pc, LlamaCpp, ModeHybrid, false},
		{"dense en RAM", dense(18 * G), noGPU, LlamaCpp, ModeRAM, false},
		{"dense trop gros : colibrì n'aide pas", with(dense(60*G), func(f *Facts) { f.ColibriOK = true }), pc, LlamaCpp, ModeMmap, true},
		{"MoE qui tient", moe(20*G, 17*G, true), pc, LlamaCpp, ModeHybrid, false},
		{"MoE qui déborde", moe(85*G, 75*G, true), pc, Colibri, ModeStream, false},
		{"MoE qui déborde, illisible par colibrì", moe(85*G, 75*G, false), pc, LlamaCpp, ModeMmap, true},
		{"MoE dont le dense déborde", moe(400*G, 330*G, true), pc, LlamaCpp, ModeMmap, true},
		{"colibrì mesuré plus rapide", with(moe(20*G, 17*G, true), func(f *Facts) { f.Measured = map[string]float64{"llama.cpp/fit": 20, Colibri: 30} }), pc, Colibri, ModeHybrid, false},
		{"colibrì mesuré, pas llama.cpp", with(moe(20*G, 17*G, true), func(f *Facts) { f.Measured = map[string]float64{Colibri: 30} }), pc, LlamaCpp, ModeHybrid, false},
		{"MoE qui déborde, llama.cpp mesuré plus rapide", with(moe(85*G, 75*G, true), func(f *Facts) { f.Measured = map[string]float64{"llama.cpp/fit": 4, Colibri: 3} }), pc, LlamaCpp, ModeMmap, false},
		{"colibrì imposé mais illisible", with(moe(20*G, 17*G, false), func(f *Facts) { f.Forced = Colibri }), pc, LlamaCpp, ModeHybrid, true},
		{"safetensors reconnu", Facts{Format: "safetensors", Total: 160 * G, Experts: 145 * G, ActiveShare: .03, ColibriOK: true}, pc, Colibri, ModeStream, false},
		{"safetensors inconnu", Facts{Format: "safetensors", Total: 10 * G}, pc, "", ModeNone, false},
		{"exl2 sans moteur", Facts{Format: "exl2", Total: 5 * G}, pc, "", ModeNone, false},
	} {
		d := Decide(c.f, c.m)
		if d.Engine != c.engine || d.Mode != c.mode || (d.Warning != "") != c.warn {
			t.Errorf("%s : %+v, attendu %s/%s", c.name, d, c.engine, c.mode)
		}
		if p := d.Placement; d.Engine != "" && p.GPU+p.RAM+p.Disk != c.f.Total {
			t.Errorf("%s : placement %+v ne couvre pas %d octets", c.name, p, c.f.Total)
		}
		if d.Engine != "" && (d.Low <= 0 || d.Low > d.High) {
			t.Errorf("%s : estimation %v-%v", c.name, d.Low, d.High)
		}
	}
}

func TestProfiles(t *testing.T) {
	const G = 1_000_000_000
	pc := hw.Machine{OS: "windows", RAM: 64 * G, RAMGBs: 60, DiskGBs: 5, GPUs: []hw.GPU{{VRAM: 12 * G, GBs: 360}}}
	noGPU := pc
	noGPU.GPUs = nil
	moe := Facts{Format: "gguf", Total: 21 * G, Experts: 18 * G, ActiveShare: 8.0 / 256, KV: G, MTP: true, CanMTP: true, CanCache: true}
	dense := Facts{Format: "gguf", Total: 17 * G, FFN: 10 * G, Layers: 64, KV: G, MTP: true, CanMTP: true, CanCache: true}
	huge := moe
	huge.Total, huge.Experts = 200*G, 180*G
	old := dense
	old.CanMTP, old.CanCache = false, false

	for _, c := range []struct {
		name  string
		f     Facts
		m     hw.Machine
		first string
		n     int
	}{
		{"35B MoE sur 12 Go", moe, pc, ProfileMTP, 5},
		{"27B dense sur 12 Go", dense, pc, ProfileMTP, 4},
		{"27B sans carte", dense, noGPU, ProfileMTP, 2},
		{"MoE plus gros que la mémoire", huge, pc, ProfileCache, 1},
		{"llama-server ancien", old, pc, ProfileFit, 2},
	} {
		if p := Profiles(c.f, c.m); p[0] != c.first || len(p) != c.n {
			t.Errorf("%s : %v", c.name, p)
		}
	}

	d := Decide(moe, pc)
	if d.Profile != ProfileMTP || d.Measured != 0 {
		t.Errorf("sans mesure : %+v", d)
	}
	// Plus gros que la mémoire, avec le module de lecture par séquences.
	small := hw.Machine{OS: "windows", RAM: 16 * G, RAMGBs: 40, DiskGBs: 3, GPUs: []hw.GPU{{VRAM: 6 * G, GBs: 250}}}
	dense.CanFlux, moe.CanFlux = true, true
	if p := strings.Join(Profiles(dense, small), " "); p != "flux-mtp flux fit" {
		t.Errorf("dense trop gros : %s", p)
	}
	fd := Decide(dense, small)
	if fd.Mode != ModeStream || fd.FluxGPU < 10 || fd.FluxGPU > 24 || fd.FluxRAM < 9*G || fd.Placement.GPU+fd.Placement.RAM+fd.Placement.Disk > dense.Total || fd.Low <= 0 || fd.High < fd.Low {
		t.Errorf("mémoire par séquences : %+v", fd)
	}
	tight := small
	tight.RAM = 8 * G
	if p := strings.Join(Profiles(moe, tight), " "); p != "cache flux-mtp flux" {
		t.Errorf("MoE trop gros : %s", p)
	}
	moe.Measured = map[string]float64{"llama.cpp/flux": 9, "llama.cpp/cache": 4}
	if d := Decide(moe, tight); d.Profile != ProfileFlux || !d.FluxExperts || d.FluxGPU == 0 {
		t.Errorf("experts par séquences : %+v", d)
	}
	trial := Decision{Engine: LlamaCpp, Profile: ProfileFlux} // un essai de réglage part d'une décision faite pour un autre profil
	if Prepare(&trial, moe, tight); trial.FluxRAM == 0 || trial.Mode != ModeStream {
		t.Errorf("essai sans mémoire : %+v", trial)
	}
	if p := Profiles(dense, pc); p[0] != ProfileMTP {
		t.Errorf("tient en mémoire, donc pas de séquences : %v", p)
	}
	dense.CanFlux, moe.CanFlux = false, false
	moe.Measured = map[string]float64{"llama.cpp/mtp": 20, "llama.cpp/cache-mtp": 60}
	if d := Decide(moe, pc); d.Profile != ProfileCacheMTP || d.Measured != 60 {
		t.Errorf("le plus rapide n'est pas choisi : %+v", d)
	}
	moe.Measured = map[string]float64{"llama.cpp/mtp": -1}
	if d := Decide(moe, pc); d.Profile != ProfileFit {
		t.Errorf("un profil en échec est repris : %+v", d)
	}
	if d := Decide(huge, pc); d.Mode != ModeStream || d.Engine != LlamaCpp || d.Placement.GPU+d.Placement.RAM+d.Placement.Disk != huge.Total {
		t.Errorf("cache d'experts sur disque : %+v", d)
	}
	if n := NCPUFFN(dense, pc); n < 40 || n > 60 { // 7,6 Go à sortir de la carte, 156 Mo par couche
		t.Errorf("%d couches de FFN en RAM", n)
	}
}

func TestContextFor(t *testing.T) {
	const G = 1_000_000_000
	pc := hw.Machine{OS: "windows", RAM: 32 * G, GPUs: []hw.GPU{{VRAM: 12 * G}}}
	i := &gguf.Info{TotalBytes: 5 * G, Layers: 32, Heads: 32, HeadsKV: 8, HeadDim: 128, ContextLength: 131072}
	if c := ContextFor(i, pc); c != 32768 { // 65536 pèserait 8,6 Go : le modèle quitterait la carte
		t.Errorf("contexte %d", c)
	}
	if c, ok := Larger(i, 16384, pc); !ok || c != 32768 {
		t.Errorf("agrandi à %d", c)
	}
	if c, ok := Larger(i, 32768, pc); ok || c != 32768 { // sortirait de la carte
		t.Errorf("agrandi à %d", c)
	}
	i.ContextLength = 4096
	if c := ContextFor(i, pc); c != 4096 {
		t.Errorf("contexte %d au lieu de la limite du modèle", c)
	}
}

func TestSeveralCards(t *testing.T) {
	card := func(gb, bw float64, dev string) hw.GPU {
		return hw.GPU{VRAM: uint64(gb * 1e9), GBs: bw, Device: dev}
	}
	pair := hw.Machine{OS: "windows", RAM: 32e9, RAMGBs: 50, GPUs: []hw.GPU{card(12, 360, "CUDA0"), card(12, 360, "CUDA1")}}
	mixed := hw.Machine{OS: "windows", RAM: 32e9, RAMGBs: 50, GPUs: []hw.GPU{card(12, 360, "CUDA0"), card(8, 272, "CUDA1")}}
	one := pair
	one.GPUs = pair.GPUs[:1]
	f := Facts{Format: "gguf", Total: 17e9, KV: 1e9, FFN: 10e9, Layers: 40}
	for _, c := range []struct {
		name string
		f    Facts
		m    hw.Machine
		want string
		mode string
	}{
		{"17 Go sur une carte de 12", f, one, "fit ffn", ModeHybrid},
		{"17 Go sur 2 x 12", f, pair, "fit fit+par", ModeGPU},
		{"5 Go sur 2 x 12", Facts{Format: "gguf", Total: 5e9}, pair, "fit+seule fit+par", ModeGPU},
		{"14 Go sur 12 + 8", Facts{Format: "gguf", Total: 14e9, KV: 1e9}, mixed, "fit fit+vite fit+par", ModeGPU},
		{"30 Go sur 2 x 12", Facts{Format: "gguf", Total: 30e9, FFN: 20e9, Layers: 60}, pair, "fit", ModeHybrid},
	} {
		if got := strings.Join(Profiles(c.f, c.m), " "); got != c.want {
			t.Errorf("%s : %s", c.name, got)
		}
		if d := Decide(c.f, c.m); d.Mode != c.mode {
			t.Errorf("%s : %s", c.name, d.Mode)
		}
	}
	if a, b := Decide(f, one).High, Decide(f, pair).High; b < a*2 {
		t.Errorf("deux cartes évitent la RAM : %.1f puis %.1f tok/s", a, b)
	}
	f.Measured = map[string]float64{"llama.cpp/fit": 12, "llama.cpp/fit+par": 17}
	if d := Decide(f, pair); d.Profile != "fit+par" || !strings.Contains(d.Setting, "parallèle") {
		t.Errorf("le plus rapide n'est pas gardé : %+v", d)
	}
}

// Un modèle dense qui ne tient pas dans la RAM réellement libre doit passer en mmap AVEC
// avertissement (et pas être annoncé « tient en RAM » puis thrasher). Régression du 26/12.
func TestDenseRespectsFreeRAM(t *testing.T) {
	const G = 1_000_000_000
	big := Facts{Format: "gguf", Total: 16 * G, KV: G / 2} // ~16 Go, comme un 27B Q4
	// RAM libre quasi nulle (navigateur ouvert) : ça ne tient pas, il faut avertir.
	tight := hw.Machine{OS: "windows", RAM: 17 * G, RAMGBs: 40, DiskGBs: 1.7, RAMAvail: 500e6, GPUs: []hw.GPU{{VRAM: 8 * G, GBs: 270}}}
	if d := Decide(big, tight); d.Mode != ModeMmap || d.Warning == "" {
		t.Errorf("RAM libre pleine : attendu mmap + avertissement, eu mode=%q warning=%q", d.Mode, d.Warning)
	}
	// Même machine, même modèle, mais la RAM est réellement libre : ça tient, pas d'alerte.
	free := tight
	free.RAMAvail = 15 * G
	if d := Decide(big, free); d.Mode == ModeMmap || d.Warning != "" {
		t.Errorf("RAM libre : attendu un placement sans thrash, eu mode=%q warning=%q", d.Mode, d.Warning)
	}
	// Un petit 7B tient entièrement sur la carte, quelle que soit la RAM libre.
	small := Facts{Format: "gguf", Total: 5 * G, KV: G / 2}
	if d := Decide(small, tight); d.Mode != ModeGPU {
		t.Errorf("7B : attendu tout en VRAM, eu %q", d.Mode)
	}
}

// Mémoire prise par d'autres applications : le module « flux » doit prendre le relais, sans
// dépasser la mémoire libre, même si « fit » a été mesuré rapide un jour où elle l'était.
func TestBusyRAMStreams(t *testing.T) {
	const G = 1_000_000_000
	f := Facts{Format: "gguf", Total: 16 * G, KV: G / 2, FFN: 10 * G, Layers: 60, CanFlux: true,
		Measured: map[string]float64{"llama.cpp/fit": 4.5}}
	m := hw.Machine{OS: "windows", RAM: 17 * G, RAMGBs: 40, DiskGBs: 1.7, RAMAvail: 3 * G, GPUs: []hw.GPU{{VRAM: 8 * G, GBs: 270}}}
	d := Decide(f, m)
	if d.Profile != ProfileFlux || d.Mode != ModeStream || d.FluxRAM > m.RAMAvail || d.Measured != 0 || !strings.Contains(d.Warning, "Fermez") {
		t.Errorf("mémoire occupée : %+v", d)
	}
	for _, p := range Profiles(f, m) {
		if p == ProfileFit {
			t.Error("« fit » serait essayé alors qu'il paginerait")
		}
	}
	m.RAMAvail = 14 * G
	if d := Decide(f, m); d.Profile != ProfileFit || d.Measured != 4.5 || d.Warning != "" {
		t.Errorf("mémoire libre : %+v", d)
	}
	f.CanFlux, m.RAMAvail = false, 3*G // sans le module : rien d'autre que prévenir
	if d := Decide(f, m); d.Mode != ModeMmap || d.Measured != 0 || !strings.Contains(d.Warning, "Fermez") {
		t.Errorf("sans flux : %+v", d)
	}
}
