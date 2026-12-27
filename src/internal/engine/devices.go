package engine

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"vsollama/internal/config"
	"vsollama/internal/hw"
)

// Device est une carte telle que llama-server la voit.
type Device struct {
	Name, Desc string
	Total      uint64
}

var deviceRe = regexp.MustCompile(`^\s*([A-Za-z]+\d+): (.+) \((\d+) MiB, \d+ MiB free\)\s*$`)

func ParseDevices(s string) (out []Device) {
	for line := range strings.Lines(s) {
		if m := deviceRe.FindStringSubmatch(strings.TrimRight(line, "\r\n")); m != nil && !strings.HasPrefix(m[1], "RPC") {
			mib, _ := strconv.ParseUint(m[3], 10, 64)
			out = append(out, Device{m[1], strings.TrimSpace(m[2]), mib << 20})
		}
	}
	return
}

// Devices demande à llama-server les cartes dont il sait se servir : le seul avis qui compte.
func Devices(exe string, mach hw.Machine) (out []Device, ok bool) {
	if exe == "" || !Caps(exe, mach)["--list-devices"] {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "--list-devices")
	dir, env := llamaEnv(exe, mach)
	cmd.Dir, cmd.Env = dir, append(os.Environ(), env...)
	hw.HideWindow(cmd)
	b, err := cmd.CombinedOutput()
	if err != nil {
		slog.Warn("llama-server ne liste pas les cartes", "err", err)
		return nil, false
	}
	return ParseDevices(string(b)), true
}

// Match associe les cartes du PC à celles du moteur. Une carte NVIDIA apparaît souvent
// deux fois, chez CUDA et chez Vulkan : CUDA est préféré. Une carte que le moteur ne
// voit pas ne compte pas, sinon son absence ferait déborder le modèle.
func Match(m hw.Machine, devs []Device) hw.Machine {
	m.GPUs = slices.Clone(m.GPUs)
	used := map[string]bool{}
	take := func(g hw.GPU, vulkan bool) string {
		for _, exact := range []bool{true, false} {
			for _, d := range devs {
				if used[d.Name] || strings.HasPrefix(d.Name, "Vulkan") != vulkan {
					continue
				}
				a, b := cardName(g.Name), cardName(d.Desc)
				near := d.Total > g.VRAM/10*8 && d.Total < g.VRAM/10*12
				if a == b || !exact && (m.Forced || near && (strings.Contains(b, a) || strings.Contains(a, b))) {
					used[d.Name] = true
					return d.Name
				}
			}
		}
		return ""
	}
	for i := range m.GPUs {
		g := &m.GPUs[i]
		native, vk := take(*g, false), take(*g, true)
		g.Vulkan, g.Device, g.Why = vk, native, ""
		if native == "" {
			g.Device = vk
		}
		if g.Device == "" {
			g.Why = "llama.cpp ne la voit pas : pilote absent, trop ancien, ou carte retirée du PC"
		}
	}
	m.Shared = ""
	if len(m.GPUs) == 0 && len(devs) > 0 {
		m.Shared = devs[0].Name
	}
	return m
}

var brand = strings.NewReplacer("nvidia ", "", "geforce ", "", "amd ", "", "(tm)", "", "(r)", "", "intel ", "")

func cardName(s string) string {
	s, _, _ = strings.Cut(strings.ToLower(s), " (") // Vulkan ajoute parfois le nom du pilote : « ... (RADV NAVI32) »
	return strings.Join(strings.Fields(brand.Replace(s)), " ")
}

// Scan met à jour les cartes d'une machine d'après le llama-server installé.
func Scan(exe string, m hw.Machine) hw.Machine {
	devs, ok := Devices(exe, m)
	if !ok {
		devs, ok = withoutVulkan(exe, m)
	}
	if !ok {
		return m
	}
	return Match(m, devs)
}

// withoutVulkan : un pilote graphique trop vieux peut empêcher llama-server de démarrer
// dès qu'il charge Vulkan. Le fichier est alors mis de côté, seulement si cela suffit à le
// réparer, et remis au prochain démarrage de VsOllama, au cas où le pilote aurait changé.
func withoutVulkan(exe string, m hw.Machine) ([]Device, bool) {
	dll := filepath.Join(filepath.Dir(exe), "ggml-vulkan.dll")
	if !Caps(exe, m)["--list-devices"] || os.Rename(dll, dll+asideExt) != nil {
		return nil, false
	}
	devs, ok := Devices(exe, m)
	if !ok {
		os.Rename(dll+asideExt, dll)
		return nil, false
	}
	slog.Warn("Vulkan écarté : il empêche llama-server de démarrer. Mettez à jour le pilote de la carte graphique")
	return devs, true
}

const asideExt = ".ecarte"

// RestoreVulkan remet le fichier écarté par withoutVulkan.
func RestoreVulkan(exe string) {
	dll := filepath.Join(filepath.Dir(exe), "ggml-vulkan.dll")
	if _, err := os.Stat(dll); err != nil {
		os.Rename(dll+asideExt, dll)
	}
}

// ColibriCUDA est le dossier où VsOllama installe la version CUDA de colibrì, à côté de l'autre.
func ColibriCUDA(dir string) string { return filepath.Clean(dir) + "-cuda" }

// colibriCap : la version CUDA publiée demande une RTX 30 ou plus récente.
const colibriCap = 8.0

// colibriCards choisit le dossier de colibrì et les cartes à lui donner.
func colibriCards(c *config.Config, m hw.Machine) (dir, gpu string, env []string) {
	dir, gpu = c.ColibriDir, "none"
	var cuda, vulkan []hw.GPU
	for _, g := range m.Active() {
		if g.Vendor == "NVIDIA" && g.Cap >= colibriCap {
			cuda = append(cuda, g)
		}
		if g.Vulkan != "" {
			vulkan = append(vulkan, g)
		}
		gpu = "auto"
	}
	fast := func(a, b hw.GPU) int { return int(b.GBs - a.GBs) }
	if st, err := os.Stat(filepath.Join(ColibriCUDA(dir), "coli_cuda.dll")); err == nil && !st.IsDir() && len(cuda) > 0 {
		dir = ColibriCUDA(dir)
	}
	_, err := os.Stat(filepath.Join(dir, "coli_cuda.dll"))
	switch {
	case c.ColibriGPU != "":
		gpu = c.ColibriGPU
	case err == nil && len(cuda) > 0:
		slices.SortStableFunc(cuda, fast)
		var ids []string
		for _, g := range cuda {
			ids = append(ids, strconv.Itoa(g.Index))
		}
		gpu = strings.Join(ids, ",")
		if (hw.Machine{GPUs: cuda}).Uneven() {
			// Par défaut chaque couche attend la carte la plus lente. Ici, chaque carte
			// porte ses propres couches, en nombre adapté à sa vitesse et à sa mémoire.
			env = append(env, "QT_HOME=layer")
		}
	case len(vulkan) > 1: // la version Vulkan de colibrì prend deux cartes au plus
		slices.SortStableFunc(vulkan, fast)
		gpu = strings.TrimPrefix(vulkan[0].Vulkan, "Vulkan") + "," + strings.TrimPrefix(vulkan[1].Vulkan, "Vulkan")
	}
	return
}
