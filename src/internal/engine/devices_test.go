package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vsollama/internal/config"
	"vsollama/internal/hw"
	"vsollama/internal/router"
)

const listed = `load_backend: loaded CUDA backend from C:\vs\ggml-cuda.dll
Available devices:
  CUDA0: NVIDIA GeForce RTX 3060 (12287 MiB, 11200 MiB free)
  CUDA1: NVIDIA GeForce RTX 3060 (12287 MiB, 11200 MiB free)
  Vulkan0: AMD Radeon(TM) Graphics (16100 MiB, 15000 MiB free)
  Vulkan1: NVIDIA GeForce RTX 3060 (12287 MiB, 11200 MiB free)
  Vulkan2: AMD Radeon RX 7800 XT (16368 MiB, 15900 MiB free)
  Vulkan3: NVIDIA GeForce RTX 3060 (12287 MiB, 11200 MiB free)
`

func nv(i int) hw.GPU {
	return hw.GPU{Name: "NVIDIA GeForce RTX 3060", Vendor: "NVIDIA", VRAM: 12288 << 20, GBs: 360, Cap: 8.6, Index: i}
}

var amd = hw.GPU{Name: "AMD Radeon RX 7800 XT", Vendor: "AMD", VRAM: 16368 << 20, GBs: 624}

func TestMatch(t *testing.T) {
	devs := ParseDevices(listed)
	if len(devs) != 6 {
		t.Fatal(devs)
	}
	m := Match(hw.Machine{GPUs: []hw.GPU{nv(0), nv(1), amd}}, devs)
	got := ""
	for _, g := range m.GPUs {
		got += g.Device + "/" + g.Vulkan + " "
	}
	if got != "CUDA0/Vulkan1 CUDA1/Vulkan3 Vulkan2/Vulkan2 " || !m.Several() {
		t.Error(got)
	}
	// Moteur CUDA seul : la carte AMD ne sert pas, sa mémoire n'est pas comptée.
	m = Match(hw.Machine{GPUs: []hw.GPU{nv(0), amd}}, devs[:2])
	if m.GPUs[1].Why == "" || len(m.Active()) != 1 {
		t.Errorf("%+v", m.GPUs)
	}
	if m = Match(hw.Machine{}, devs[2:3]); m.Shared != "Vulkan0" {
		t.Error("puce du processeur ignorée")
	}
}

func TestCardArgs(t *testing.T) {
	caps := map[string]bool{"--device": true}
	m := Match(hw.Machine{GPUs: []hw.GPU{nv(0), nv(1), amd}}, ParseDevices(listed))
	for profile, want := range map[string]string{
		"fit":       "--device CUDA0,CUDA1,Vulkan2",
		"mtp+seule": "--device Vulkan2",
		"fit+par":   "--device CUDA0,CUDA1,Vulkan2 --fit off --n-gpu-layers all --tensor-split 26.8,26.8,46.4 --split-mode tensor",
		"fit+vite":  "--device CUDA0,CUDA1,Vulkan2 --fit off --n-gpu-layers all --tensor-split 0.0,0.0,100.0",
	} {
		if got := strings.Join(cardArgs(caps, router.Decision{Profile: profile, Need: 14e9}, m), " "); got != want {
			t.Errorf("%s : %s", profile, got)
		}
	}
	none := Match(hw.Machine{}, ParseDevices(listed)[2:3])
	if got := strings.Join(cardArgs(caps, router.Decision{Profile: "fit"}, none), " "); got != "--device none" {
		t.Error(got)
	}
	if got := strings.Join(cardArgs(caps, router.Decision{Profile: "fit+puce"}, none), " "); got != "--device Vulkan0" {
		t.Error(got)
	}
	if got := cardArgs(caps, router.Decision{Profile: "fit"}, hw.Machine{GPUs: []hw.GPU{nv(0)}}); got != nil {
		t.Error("nom de carte inventé :", got)
	}
}

func TestColibriCards(t *testing.T) {
	d := filepath.Join(t.TempDir(), "colibri")
	c := &config.Config{ColibriDir: d}
	slow := nv(1)
	slow.GBs = 200
	old := nv(2)
	old.Cap = 6.1
	m := Match(hw.Machine{GPUs: []hw.GPU{nv(0), amd}}, ParseDevices(listed))
	if dir, gpu, _ := colibriCards(c, m); dir != d || gpu != "2,1" {
		t.Error("Vulkan, deux cartes :", dir, gpu)
	}
	os.MkdirAll(ColibriCUDA(d), 0o755)
	os.WriteFile(filepath.Join(ColibriCUDA(d), "coli_cuda.dll"), nil, 0o644)
	if dir, gpu, env := colibriCards(c, hw.Machine{GPUs: []hw.GPU{slow, nv(0), old}}); dir != ColibriCUDA(d) || gpu != "0,1" || len(env) != 1 {
		t.Error("CUDA, cartes inégales :", dir, gpu, env)
	}
	if dir, gpu, _ := colibriCards(c, hw.Machine{GPUs: []hw.GPU{old}}); dir != d || gpu != "auto" {
		t.Error("carte trop ancienne pour CUDA :", dir, gpu)
	}
	if _, gpu, _ := colibriCards(c, hw.Machine{}); gpu != "none" {
		t.Error(gpu)
	}
}
