package engine

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"hub-ia/internal/config"
	"hub-ia/internal/hw"
	"hub-ia/internal/registry"
	"hub-ia/internal/router"
)

// Build traduit une décision de routage en commande.
func Build(c *config.Config, m *registry.Model, mach hw.Machine) (Spec, error) {
	d := m.Decision
	ctx := strconv.FormatUint(m.Context, 10)
	s := Spec{Key: d.Engine + "/" + d.Profile + "|" + m.ID + "|" + m.Path + "|" + m.Modified.String() + "|" + ctx, Same: m.ID + "|" + m.Path + "|" + m.Modified.String() + "|" + ctx, ModelID: m.ID, Engine: d.Engine, Profile: d.Profile, Health: "/health", Upstream: m.ID}
	switch d.Engine {
	case router.LlamaCpp:
		s.Cmd = append([]string{c.LlamaServer, "--model", m.Path, "--host", "127.0.0.1", "--port", "{port}", "--alias", m.ID,
			"--ctx-size", ctx, "--no-webui", "--offline"}, profileArgs(c.LlamaServer, d, mach)...)
		s.Cmd = append(s.Cmd, c.LlamaArgs...)
		if m.MMProj != "" {
			s.Cmd = append(s.Cmd, "--mmproj", m.MMProj)
		}
		if strings.Contains(m.Arch, "bert") || strings.Contains(m.Arch, "embedding") {
			s.Cmd = append(s.Cmd, "--embeddings")
			if m.Size < 3e9 { // sur le processeur : la carte reste entière pour le modèle principal
				s.Side = true
				s.Cmd = append(s.Cmd, "--n-gpu-layers", "0")
			}
		}
		if caps := Caps(c.LlamaServer, mach); !slices.Contains(s.Cmd, "--embeddings") && caps["--cache-disk"] && caps["--cache-disk-max-size"] && (mach.DiskFree == 0 || mach.DiskFree > 30e9) {
			s.Cmd = append(s.Cmd, "--cache-disk", StatesDir(c), "--cache-disk-max-size", "8192")
			os.MkdirAll(StatesDir(c), 0o700)
			s.States = StatesDir(c)
		}
		s.Dir, s.Env = llamaEnv(c.LlamaServer, mach)
		if isFlux(d) {
			if st, err := os.Stat(m.MMProj); err == nil && m.MMProj != "" { // la vision reste en mémoire à côté
				d.FluxRAM -= min(d.FluxRAM, uint64(st.Size()))
			}
			s.Env = append(s.Env, "GGML_BACKEND_PATH="+FluxModule(c.LlamaServer), "FLUX_MODEL="+m.Path, "FLUX_RAM_MIB="+strconv.FormatUint(d.FluxRAM>>20, 10))
		}
		// llama-server accepte toutes les origines : sans clé, une page web qui devinerait
		// son port pourrait lui parler directement, sans passer par notre contrôle.
		s.Token = rand.Text()
		s.Env = append(s.Env, "LLAMA_API_KEY="+s.Token)
	case router.Colibri:
		dir, gpu, env := colibriCards(c, mach)
		s.Cmd = append(slices.Clone(c.Python), filepath.Join(dir, "coli"), "serve", "--model", m.ColibriDir,
			"--host", "127.0.0.1", "--port", "{port}", "--model-id", m.ID, "--ctx", ctx, "--auto-tier", "--gpu", gpu,
			"--max-queue", "64", "--queue-timeout", "31536000") // par défaut, colibrì refuse après 5 min d'attente
		if c.RAMGB > 0 {
			s.Cmd = append(s.Cmd, "--ram", strconv.Itoa(max(1, int(c.RAMGB)))) // colibrì attend un entier
		}
		s.Cmd = append(s.Cmd, c.ColibriArgs...)
		s.Token = rand.Text() // avec une clé, /health se réduit à un simple 200, plus léger à sonder
		s.Env = []string{"PYTHONUTF8=1", "PYTHONUNBUFFERED=1", "COLI_API_KEY=" + s.Token,
			"COLI_MAX_BODY=268435456"} // 4 Mo par défaut : trop peu pour une photo
		s.Env = append(s.Env, env...)
		s.Stop = stopColibri
	default:
		i := slices.IndexFunc(c.Extra, func(e config.Extra) bool { return e.Name == d.Engine })
		if i < 0 {
			return s, fmt.Errorf("%s : %s", m.ID, d.Reason)
		}
		e := c.Extra[i]
		sub := strings.NewReplacer("{model}", m.Path, "{id}", m.ID, "{ctx}", ctx)
		for _, a := range e.Command {
			s.Cmd = append(s.Cmd, sub.Replace(a))
		}
		s.Dir, s.Env = e.Dir, e.Env
		if e.Health != "" {
			s.Health = e.Health
		}
		if e.Model != "" {
			s.Upstream = sub.Replace(e.Model)
		}
	}
	return s, nil
}

// StatesDir : conversations déjà lues par llama-server, gardées pour ne pas les recalculer.
func StatesDir(c *config.Config) string { return filepath.Join(c.DataDir, "etats") }

// SpeechSpec lance un modèle de parole sur le processeur, à côté du modèle principal.
func SpeechSpec(exe, model, codec string, mach hw.Machine) Spec {
	s := Spec{Key: "voix|" + model, ModelID: strings.TrimSuffix(filepath.Base(model), ".gguf"), Engine: router.LlamaCpp, Health: "/health", Token: rand.Text(),
		Cmd: []string{exe, "--model", model, "--mmproj", codec, "--host", "127.0.0.1", "--port", "{port}", "--no-webui", "--offline",
			"--threads", strconv.Itoa(min(4, max(2, mach.Physical/2))), "--n-gpu-layers", "0", "--no-mmproj-offload", "--parallel", "1"}}
	s.Dir, s.Env = llamaEnv(exe, mach)
	s.Env = append(s.Env, "LLAMA_API_KEY="+s.Token)
	return s
}

// profileArgs traduit un profil en options, en se limitant à celles que ce llama-server connaît.
func profileArgs(exe string, d router.Decision, mach hw.Machine) (a []string) {
	caps := Caps(exe, mach)
	add := func(flag string, v ...string) {
		if caps[flag] {
			a = append(append(a, flag), v...)
		}
	}
	// Les cœurs logiques en plus ralentissent le calcul au lieu de l'accélérer.
	add("--threads", strconv.Itoa(mach.Physical))
	add("--timeout", "31536000") // une réponse lente n'est jamais coupée
	add("--sse-ping-interval", "15")
	a = append(a, cardArgs(caps, d, mach)...)
	if d.KV8 {
		add("--cache-type-k", "q8_0")
		add("--cache-type-v", "q8_0")
	}
	if d.CacheRAM > 0 && !isFlux(d) {
		add("--cache-ram", strconv.FormatUint(d.CacheRAM, 10))
	}
	mtp := func(n string) { add("--spec-type", "draft-mtp"); add("--spec-draft-n-max", n) }
	switch base, _ := router.Split(d.Profile); base {
	case router.ProfileMTP:
		mtp("2")
	case router.ProfileMTP1:
		mtp("1")
	case router.ProfileCache:
		add("--moe-cache-fit")
	case router.ProfileCacheMTP:
		add("--moe-cache-fit")
		mtp("1")
	case router.ProfileFlux, router.ProfileFluxMTP:
		add("--fit", "off")
		add("--load-mode", "dio") // sans quoi le système lirait tout le fichier d'avance dans son cache
		add("--parallel", "1")
		add("--cache-ram", "256") // par défaut, jusqu'à 8 Go d'anciennes conversations
		add("--n-gpu-layers", strconv.FormatUint(d.FluxGPU, 10))
		if d.FluxExperts {
			add("--override-tensor", "exps=FLUX")
		}
		if d.Profile == router.ProfileFluxMTP {
			mtp("2") // au-delà, le processeur perd plus en essais ratés que le disque n'y gagne (mesuré sur un 27B)
		}
	case router.ProfileFFN, router.ProfileFFNMTP:
		add("--fit", "off")
		add("--n-gpu-layers", "all")
		add("--n-cpu-ffn", strconv.FormatUint(d.NCPUFFN, 10))
		if d.Profile == router.ProfileFFNMTP {
			mtp("1")
		}
	}
	// Sans prédiction dans le modèle : quand la réponse reprend un passage déjà écrit (code corrigé,
	// texte cité), la suite est recopiée d'avance puis vérifiée. Même réponse, plus vite.
	if caps["ngram-simple"] && !slices.Contains(a, "--spec-type") {
		add("--spec-type", "ngram-simple")
	}
	return a
}

func isFlux(d router.Decision) bool {
	return d.Profile == router.ProfileFlux || d.Profile == router.ProfileFluxMTP
}

// FluxModule rend le module « mémoire par séquences » livré à côté de ce llama-server. Il
// est compilé pour cette version exacte : jamais proposé avec le llama-server d'Ollama.
func FluxModule(llamaServer string) string {
	if llamaServer == "" {
		return ""
	}
	name := "libflux.so"
	if runtime.GOOS == "windows" {
		name = "flux.dll"
	}
	p := filepath.Join(filepath.Dir(llamaServer), "flux", name)
	if st, err := os.Stat(p); err != nil || st.IsDir() {
		return ""
	}
	return p
}

// cardArgs dit quelles cartes prennent quelle part du modèle.
func cardArgs(caps map[string]bool, d router.Decision, mach hw.Machine) []string {
	_, place := router.Split(d.Profile)
	if !caps["--device"] {
		return nil
	}
	if place == router.PlaceShared {
		return []string{"--device", mach.Shared}
	}
	if len(mach.GPUs) == 0 && mach.Shared != "" {
		return []string{"--device", "none"}
	}
	var names []string
	for _, g := range mach.Active() {
		if g.Device == "" {
			return nil // llama-server n'a pas dit les noms : il prend toutes ses cartes
		}
		names = append(names, g.Device)
	}
	if len(names) == 0 {
		return nil
	}
	all := []string{"--device", strings.Join(names, ",")}
	split := func(share []float64, mode ...string) []string {
		if share == nil {
			return all
		}
		var ts []string
		for _, v := range share {
			ts = append(ts, strconv.FormatFloat(v*100, 'f', 1, 64))
		}
		// --fit referait la répartition, et ne sait pas compter le calcul en parallèle.
		return append(append(all, "--fit", "off", "--n-gpu-layers", "all", "--tensor-split", strings.Join(ts, ",")), mode...)
	}
	switch place {
	case router.PlaceAlone:
		if g, ok := mach.Alone(d.Need); ok {
			return []string{"--device", g.Device}
		}
	case router.PlaceTogether:
		return split(mach.ShareBySpeed(d.Need), "--split-mode", "tensor")
	case router.PlaceFast:
		return split(mach.ShareFastFirst(d.Need))
	}
	return all
}

var (
	capsMu sync.Mutex
	caps   = map[string]map[string]bool{}
	flagRe = regexp.MustCompile(`(?m)(?:^|[ ,])(--[a-z][a-z0-9-]+)`)
)

// Caps lit une fois l'aide de llama-server : celui d'Ollama, un ancien et le dernier
// n'acceptent pas les mêmes options, et une option inconnue l'empêche de démarrer.
func Caps(exe string, mach hw.Machine) map[string]bool {
	capsMu.Lock()
	defer capsMu.Unlock()
	if c, ok := caps[exe]; ok || exe == "" {
		return c
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "--help")
	dir, env := llamaEnv(exe, mach)
	cmd.Dir, cmd.Env = dir, append(os.Environ(), env...)
	hw.HideWindow(cmd)
	b, _ := cmd.CombinedOutput()
	c := map[string]bool{}
	for _, m := range flagRe.FindAllStringSubmatch(string(b), -1) {
		c[m[1]] = true
	}
	for _, v := range []string{"draft-mtp", "ngram-simple"} {
		if strings.Contains(string(b), v) {
			c[v] = true
		}
	}
	caps[exe] = c
	return c
}

var (
	archMu sync.Mutex
	arches = map[string][]byte{}
)

// KnowsArch cherche une architecture parmi les textes des binaires de llama.cpp : aucune
// option ne les liste, et la réponse est utile avant de télécharger 40 Go.
func KnowsArch(exe, arch string) (known, sure bool) {
	archMu.Lock()
	defer archMu.Unlock()
	blob, ok := arches[exe]
	if !ok {
		files, _ := filepath.Glob(filepath.Join(filepath.Dir(exe), "*llama*"))
		for _, f := range files {
			if st, err := os.Stat(f); err != nil || st.IsDir() || st.Size() > 400<<20 {
				continue
			}
			b, _ := os.ReadFile(f)
			blob = append(blob, words(b)...)
		}
		arches[exe] = blob
	}
	has := func(a string) bool { return bytes.Contains(blob, []byte(a+"\x00")) }
	return has(arch), has("qwen3moe") && has("gemma3") // deux repères : sinon la recherche ne prouve rien
}

// words garde les textes courts terminés par un zéro.
func words(b []byte) (out []byte) {
	start := 0
	for i, c := range b {
		switch {
		case c == 0:
			if n := i - start; n >= 2 && n <= 48 {
				out = append(out, b[start:i+1]...)
			}
			start = i + 1
		case c < '-' || c > 'z':
			start = i + 1
		}
	}
	return out
}

// stopColibri dépose la demande d'arrêt que « coli serve » surveille : il vide sa
// file, sauvegarde la carte de chaleur des experts et le cache KV, puis sort.
func stopColibri(port int, tmp string) {
	os.WriteFile(filepath.Join(tmp, fmt.Sprintf("coli-serve-%d.stop", port)), []byte("hub-ia\n"), 0o600)
}

// llamaEnv reproduit ce que fait Ollama (llm/llama_server.go, SetupLlamaServerCommandEnv) :
// les bibliothèques GPU sont dans des sous-dossiers à côté de llama-server.
func llamaEnv(exe string, mach hw.Machine) (string, []string) {
	dir := filepath.Dir(exe)
	pathVar := "LD_LIBRARY_PATH"
	if runtime.GOOS == "windows" {
		pathVar = "PATH"
	}
	paths := []string{dir}
	env := []string{"CUDA_DEVICE_ORDER=PCI_BUS_ID"} // le même ordre que nvidia-smi
	if v := gpuVariant(dir, mach); v != "" {
		paths = append(paths, v)
		files, _ := os.ReadDir(v)
		for _, f := range files {
			n := strings.TrimPrefix(f.Name(), "lib")
			if strings.HasPrefix(n, "ggml-") && !strings.HasPrefix(n, "ggml-base") && !strings.HasPrefix(n, "ggml-cpu") &&
				(strings.HasSuffix(n, ".dll") || strings.HasSuffix(n, ".so")) {
				env = append(env, "GGML_BACKEND_PATH="+filepath.Join(v, f.Name()))
				break
			}
		}
	}
	return dir, append(env, pathVar+"="+strings.Join(append(paths, os.Getenv(pathVar)), string(os.PathListSeparator)))
}

// gpuVariant choisit le sous-dossier d'Ollama : cuda_v13 puis cuda_v12 pour NVIDIA, sinon vulkan.
func gpuVariant(dir string, mach hw.Machine) string {
	if len(mach.GPUs) == 0 {
		return ""
	}
	entries, _ := os.ReadDir(dir)
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	slices.Sort(names)
	slices.Reverse(names)
	want := []string{"rocm", "vulkan"}
	if mach.GPUs[0].Vendor == "NVIDIA" {
		want = []string{"cuda", "vulkan"}
	}
	for _, w := range want {
		for _, n := range names {
			if strings.HasPrefix(n, w) {
				return filepath.Join(dir, n)
			}
		}
	}
	return ""
}

// OllamaPrefix distingue les modèles de la bibliothèque Ollama de ceux du dossier.
const OllamaPrefix = "ollama/"

type OllamaModel struct {
	Name string
	Size uint64
}

// OllamaLibrary liste les modèles déjà téléchargés par Ollama en lisant ses
// manifestes, sans avoir à le démarrer.
func OllamaLibrary() []OllamaModel {
	root := os.Getenv("OLLAMA_MODELS")
	if root == "" {
		home, _ := os.UserHomeDir()
		root = filepath.Join(home, ".ollama", "models")
	}
	seen := map[string]uint64{}
	for _, d := range []string{"manifests-v2", "manifests"} {
		base := filepath.Join(root, d)
		filepath.WalkDir(base, func(p string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() {
				return nil
			}
			rel, _ := filepath.Rel(base, p)
			part := strings.Split(filepath.ToSlash(rel), "/")
			if len(part) != 4 {
				return nil
			}
			name := part[2] + ":" + part[3]
			if part[1] != "library" {
				name = part[1] + "/" + name
			}
			if part[0] != "registry.ollama.ai" && part[0] != "ollama.com" {
				name = part[0] + "/" + name
			}
			if _, dup := seen[name]; !dup {
				var mf struct{ Layers []struct{ Size uint64 } }
				b, _ := os.ReadFile(p)
				_ = json.Unmarshal(b, &mf)
				var n uint64
				for _, l := range mf.Layers {
					n += l.Size
				}
				seen[name] = n
			}
			return nil
		})
	}
	var out []OllamaModel
	for n, s := range seen {
		out = append(out, OllamaModel{n, s})
	}
	slices.SortFunc(out, func(a, b OllamaModel) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// OllamaSpec sert un modèle de la bibliothèque. La clé contient son nom : avec une clé commune,
// le moteur déjà ouvert était rendu tel quel et l'ancien modèle continuait de répondre.
func OllamaSpec(c *config.Config, name string) (Spec, error) {
	s := Spec{Key: router.Ollama + "|" + name, ModelID: OllamaPrefix + name, Engine: router.Ollama, Health: "/api/version", Upstream: name}
	if c.OllamaURL != "" {
		s.URL = strings.TrimSuffix(c.OllamaURL, "/")
		s.Release = func() { unloadOllama(s.URL) }
		return s, nil
	}
	if c.OllamaExe == "" {
		return s, fmt.Errorf("Ollama n'est pas installé : impossible de servir %s", name)
	}
	s.Cmd = []string{c.OllamaExe, "serve"}
	// NOPRUNE : « serve » supprime sinon au démarrage les fichiers qu'il juge orphelins.
	s.Env = []string{"OLLAMA_HOST=127.0.0.1:{port}", "OLLAMA_NOPRUNE=1", "OLLAMA_LOAD_TIMEOUT=24h"}
	if c.Context > 0 {
		s.Env = append(s.Env, "OLLAMA_CONTEXT_LENGTH="+strconv.Itoa(c.Context))
	}
	return s, nil
}

func unloadOllama(url string) {
	r, err := local.Get(url + "/api/ps")
	if err != nil {
		return
	}
	defer r.Body.Close()
	var ps struct{ Models []struct{ Name string } }
	json.NewDecoder(r.Body).Decode(&ps)
	for _, m := range ps.Models {
		b, _ := json.Marshal(map[string]any{"model": m.Name, "keep_alive": 0})
		if r, err := local.Post(url+"/api/generate", "application/json", bytes.NewReader(b)); err == nil {
			io.Copy(io.Discard, r.Body)
			r.Body.Close()
		}
	}
}
