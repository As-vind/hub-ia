package hw

import (
	"math"
	"testing"
)

func pc(cards ...GPU) Machine { return Machine{OS: "windows", RAM: 32e9, GPUs: cards} }

func near(a, b float64) bool { return math.Abs(a-b) < 0.011 }

func TestShares(t *testing.T) {
	a, b := GPU{VRAM: 12e9, GBs: 360, Device: "CUDA0"}, GPU{VRAM: 12e9, GBs: 360, Device: "CUDA1"}
	m := pc(a, b)
	if m.UsableVRAM() != 22e9 || !m.Several() || m.Uneven() {
		t.Error("2 x 12 Go : ", m.UsableVRAM(), m.Several(), m.Uneven())
	}
	if _, ok := m.Alone(18e9); ok {
		t.Error("18 Go ne tiennent pas sur une carte de 12")
	}
	if s := m.ShareBySpeed(18e9); !near(s[0], .5) || !near(s[1], .5) {
		t.Error(s)
	}
	if m.ShareBySpeed(23e9) != nil || m.ShareFastFirst(23e9) != nil {
		t.Error("partage d'un modèle trop gros")
	}

	// RTX 4090 (24 Go) et RTX 3060 (12 Go) : la rapide prend plus que sa part de mémoire.
	m = pc(GPU{VRAM: 12e9, GBs: 360, Device: "CUDA0"}, GPU{VRAM: 24e9, GBs: 1008, Device: "CUDA1"})
	if g, ok := m.Alone(18e9); !ok || g.Device != "CUDA1" {
		t.Error(g)
	}
	if s := m.ShareBySpeed(20e9); !near(s[0], 360./1368) || !near(s[1], 1008./1368) {
		t.Error(s)
	}
	// Presque plein : la rapide est bornée par sa mémoire, l'autre prend le reste.
	if s := m.ShareBySpeed(32e9); !near(s[1], 23./32) || !near(s[0], 9./32) {
		t.Error(s)
	}
	if s := m.ShareFastFirst(28e9); !near(s[1], 23*.95/28) || !near(s[0]+s[1], 1) {
		t.Error(s)
	}
	if v := m.GPUGBs(); v < 360 || v > 1008 {
		t.Error("débit d'ensemble", v)
	}
	// Une carte que le moteur ne voit pas ne compte plus.
	m.GPUs[1].Why = "absente"
	if m.UsableVRAM() != 11e9 || m.Several() {
		t.Error(m.UsableVRAM())
	}
}

func TestDropIntegrated(t *testing.T) {
	for name, want := range map[string]bool{"AMD Radeon(TM) Graphics": true, "AMD Radeon 780M Graphics": true, "Intel(R) UHD Graphics 770": true,
		"Intel(R) Iris(R) Xe Graphics": true, "Intel(R) Arc(TM) Graphics": true, "Intel(R) Arc(TM) 140V GPU (16GB)": true,
		"Intel(R) Arc(TM) A770 Graphics": false, "Intel(R) Arc(TM) B580 Graphics": false, "AMD Radeon RX 7800 XT": false, "AMD Radeon RX 6800M": false,
		"AMD Radeon RX 9070 XT": false, "NVIDIA GeForce RTX 3060": false} {
		got := dropIntegrated([]GPU{{Name: name}, {Name: "NVIDIA GeForce RTX 3060"}})
		if (len(got) == 1) != want {
			t.Errorf("%s : %v", name, got)
		}
	}
	if got := dropIntegrated([]GPU{{Name: "AMD Radeon 780M Graphics"}}); len(got) != 1 {
		t.Error("seule puce écartée")
	}
}

func TestParseNvidiaSMI(t *testing.T) {
	g := ParseNvidiaSMI("0, NVIDIA GeForce RTX 3060, 12288, 11000, 7, 591.44, 8.6\r\n1, NVIDIA GeForce GTX 1080 Ti, 11264, 11000, [N/A], 591.44, 6.1\r\n")
	if len(g) != 2 || g[0].Cap != 8.6 || g[0].Driver != 591.44 || g[1].Index != 1 || g[1].VRAM != 11264<<20 || g[0].Load != 7 {
		t.Errorf("%+v", g)
	}
	if g := ParseNvidiaSMI("0, Quadro K620, 2048, 1900\n"); len(g) != 1 || g[0].VRAM != 2048<<20 {
		t.Errorf("%+v", g)
	}
}
