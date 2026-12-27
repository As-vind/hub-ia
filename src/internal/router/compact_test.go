package router

import (
	"testing"

	"hub-ia/internal/gguf"
	"hub-ia/internal/hw"
)

func TestCompact(t *testing.T) {
	f := Facts{Format: "gguf", Arch: "llama", Total: 9e9, KV: 4e9, Layers: 40, FFN: 5e9, CanKV8: true, CanFlux: true}
	pc := func(ram, vram uint64) hw.Machine {
		m := hw.Machine{OS: "linux", RAM: ram, RAMGBs: 40, DiskGBs: 2}
		if vram > 0 {
			m.GPUs = []hw.GPU{{Name: "carte", VRAM: vram, GBs: 300}}
		}
		return m
	}
	if d := Decide(f, pc(32e9, 0)); d.KV8 || d.Mode != ModeRAM {
		t.Errorf("tout tient, rien à compresser : %+v", d)
	}
	// 13,6 Go demandés pour 13 libres : seul le contexte compressé le fait tenir.
	d := Decide(f, pc(16e9, 0))
	if !d.KV8 || d.Mode != ModeRAM {
		t.Errorf("%+v", d)
	}
	bad := f
	bad.Measured = map[string]float64{KV8: -1}
	if d := Decide(bad, pc(16e9, 0)); d.KV8 || d.Mode == ModeRAM {
		t.Errorf("refusé par ce modèle, mais redemandé : %+v", d)
	}
	if a, b := Decide(f, pc(64e9, 8e9)), Decide(bad, pc(64e9, 8e9)); a.Placement.GPU <= b.Placement.GPU {
		t.Errorf("la place gagnée doit servir aux poids : %+v %+v", a, b)
	}
	if d := Decide(f, pc(16e9, 0)); d.CacheRAM < 256 || d.CacheRAM > 1024 {
		t.Errorf("cache des anciennes conversations : %d Mio", d.CacheRAM)
	}
	if d := Decide(f, pc(128e9, 0)); d.CacheRAM != 8192 {
		t.Errorf("%d Mio", d.CacheRAM)
	}
}

func TestLevels(t *testing.T) {
	m := hw.Machine{OS: "linux", RAM: 16e9}
	pick := func(total, params uint64) (string, int) {
		l := Levels(Facts{Format: "gguf", Total: total, KV: 5e8}, params, m)
		for _, x := range l {
			if x.Best {
				return x.Name, len(l)
			}
		}
		return "", len(l)
	}
	for _, c := range []struct {
		name          string
		total, params uint64
		best          string
		n             int
	}{
		{"7B en 16 bits", 14e9, 7e9, "Q8_0", 5},
		{"14B en 16 bits", 28e9, 14e9, "Q6_K", 5},
		{"27B en 8 bits", 28.7e9, 27e9, "Q4_K_M", 4},
		{"70B : rien ne tient", 140e9, 70e9, "Q4_K_M", 5},
		{"déjà en 4 bits", 4e9, 7e9, "", 0},
	} {
		if b, n := pick(c.total, c.params); b != c.best || n != c.n {
			t.Errorf("%s : %s, %d niveaux", c.name, b, n)
		}
	}
}

// Le contexte suit la mémoire libre : vide, il ne doit pas chasser les poids vers le SSD.
func TestContextFollowsFreeRAM(t *testing.T) {
	i := &gguf.Info{Arch: "qwen2", TotalBytes: 1.1e9, Layers: 28, Heads: 12, HeadsKV: 2, Embedding: 1536, ContextLength: 32768}
	m := hw.Machine{OS: "linux", RAM: 16e9}
	if c := ContextFor(i, m); c != 32768 {
		t.Error("mémoire libre :", c)
	}
	m.RAMAvail = 1.95e9
	c := ContextFor(i, m)
	f := FactsOf(i, c)
	f.CanKV8, f.CanFlux = true, true
	if d := Decide(f, m); c != 8192 || d.Mode != ModeRAM {
		t.Errorf("mémoire occupée : contexte %d, %+v", c, d)
	}
}
