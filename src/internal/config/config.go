// Package config lit hub-ia.json. Tout est facultatif : les moteurs sont
// cherchés aux emplacements habituels.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"hub-ia/internal/hw"
)

type Config struct {
	Listen    string   `json:"listen"`     // un seul port d'entrée
	OldListen string   `json:"-"`          // l'adresse d'avant, gardée en plus tant que « listen » n'est pas choisi
	ModelsDir string   `json:"models_dir"` // dossier surveillé
	DataDir   string   `json:"data_dir"`   // manifestes, journaux, mesures
	Notice    string   `json:"-"`          // à écrire dans le journal
	OldModels []string `json:"-"`          // dossiers de modèles d'avant, lus sur place
	Context   int      `json:"context"`    // tokens de contexte ; 0 : choisi selon le modèle et la mémoire
	KeepAlive string   `json:"keep_alive"` // "5m" ; "-1" : ne jamais décharger
	// "0" : aucun délai. Un chargement lent n'est jamais coupé, un moteur planté est signalé tout de suite.
	LoadTimeout string `json:"load_timeout"`

	LlamaServer string   `json:"llama_server"` // chemin de llama-server(.exe)
	LlamaArgs   []string `json:"llama_args"`
	ColibriDir  string   `json:"colibri_dir"` // dossier qui contient le lanceur « coli »
	ColibriGPU  string   `json:"colibri_gpu"` // "auto", "none" ou "" (auto si une carte est détectée)
	ColibriArgs []string `json:"colibri_args"`
	Python      []string `json:"python"`
	OllamaExe   string   `json:"ollama"`     // "off" pour ignorer la bibliothèque Ollama
	OllamaURL   string   `json:"ollama_url"` // un Ollama déjà lancé, au lieu d'en démarrer un

	// AutoTune : PC au repos, essaie les réglages du modèle chargé et garde le plus rapide.
	AutoTune bool `json:"auto_tune"`

	AutoEngine bool `json:"auto_engine"` // faux : ne pas télécharger seul le moteur CUDA d'une carte NVIDIA

	ScanPC      bool   `json:"scan_pc"`      // faux : ne chercher aucun modèle hors du dossier
	CheckUpdate bool   `json:"check_update"` // faux : ne jamais demander à GitHub s'il y a une version plus récente
	UpdateRepo  string `json:"update_repo"`  // « propriétaire/dépôt » GitHub des versions
	WebSearch   bool   `json:"web_search"`   // faux : aucune recherche sur Internet, quoi que dise la page

	WhisperServer string `json:"whisper_server"` // whisper-server(.exe) ; installé depuis la page sinon
	WhisperModel  string `json:"whisper_model"`  // ggml-*.bin
	HubURL        string `json:"hub_url"`        // https://huggingface.co, ou un miroir

	Engines map[string]string `json:"force_engine"` // id de modèle -> "llama.cpp" | "colibri"
	Extra   []Extra           `json:"extra_engines"`

	// Pour simuler une autre machine, ou réserver de la mémoire (0 : valeurs détectées).
	RAMGB  float64   `json:"ram_gb"`
	VRAMGB float64   `json:"vram_gb"`
	GPUsGB []float64 `json:"gpus_gb"` // une valeur par carte, pour en simuler plusieurs
}

// Extra décrit un moteur tiers qui expose une API compatible OpenAI (bitnet.cpp,
// TabbyAPI, vLLM...). {model}, {port}, {id} et {ctx} sont remplacés dans la commande.
type Extra struct {
	Name    string   `json:"name"`
	Formats []string `json:"formats"` // "bitnet", "exl2", "exl3", "gguf", "safetensors"
	Command []string `json:"command"`
	Dir     string   `json:"dir"`
	Env     []string `json:"env"`
	Health  string   `json:"health"` // "/health" par défaut
	Model   string   `json:"model"`  // nom à envoyer au moteur ; "{id}" par défaut
}

// DefaultListen : un port à soi, pour tourner à côté d'Ollama, qui occupe 11434.
// Ouvert au réseau de la maison : la page se visite aussi depuis un autre appareil. Ce qui
// touche à ce PC reste réservé à ce PC (gateway/lan.go).
const DefaultListen = "0.0.0.0:" + port

const (
	port    = "8888"
	oldPort = "11435" // jusqu'à la version 2.2
)

func Load(path string) (*Config, error) {
	c := &Config{KeepAlive: "15m", LoadTimeout: "0", AutoTune: true, AutoEngine: true, WebSearch: true, ScanPC: true, CheckUpdate: true}
	b, err := os.ReadFile(path)
	old := false
	if errors.Is(err, fs.ErrNotExist) {
		if o, e := os.ReadFile(filepath.Join(filepath.Dir(path), oldConfig)); e == nil {
			b, err, path, old = o, nil, filepath.Join(filepath.Dir(path), oldConfig), true
		}
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err == nil {
		d := json.NewDecoder(bytes.NewReader(bytes.TrimPrefix(b, []byte("\xef\xbb\xbf")))) // BOM du Bloc-notes
		d.DisallowUnknownFields()
		if err := d.Decode(c); err != nil {
			return nil, fmt.Errorf("%s : %w", path, err)
		}
	}
	if old && strings.HasSuffix(c.Listen, ":11434") { // la version 1 prenait le port d'Ollama
		host := strings.TrimSuffix(c.Listen, "11434")
		c.Listen, c.OldListen = host+port, host+oldPort
	}
	if c.Listen == "" {
		c.Listen, c.OldListen = DefaultListen, "127.0.0.1:"+oldPort
	}
	return c, nil
}

// Resolve complète les chemins et cherche les moteurs.
func (c *Config) Resolve() error {
	base, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if c.ModelsDir == "" {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		if c.ModelsDir, err = fixedModels(filepath.Dir(exe), base); err != nil {
			return err
		}
		c.OldModels = oldModels(c.ModelsDir, filepath.Join(filepath.Dir(exe), "models"), filepath.Join(base, oldName, "models"))
	}
	if c.DataDir == "" {
		c.DataDir = filepath.Join(base, "hub-ia", "data")
		old := filepath.Join(base, oldName, "data")
		if err := adopt(old, c.DataDir); err != nil { // disque plein... : les conversations d'abord
			c.Notice = fmt.Sprintf("%v. Cette fois, Hub-IA travaille dans %s ; la copie sera retentée au prochain lancement", err, old)
			c.DataDir = old
		}
	}
	for _, p := range []*string{&c.ModelsDir, &c.DataDir} {
		if *p, err = filepath.Abs(*p); err != nil {
			return err
		}
		if err := os.MkdirAll(*p, 0o755); err != nil {
			return err
		}
	}
	if _, err := c.Durations(); err != nil {
		return err
	}
	local := os.Getenv("LOCALAPPDATA")
	exe, _ := os.Executable()
	here := filepath.Dir(exe)
	if c.OllamaExe == "" && c.OllamaURL == "" {
		c.OllamaExe = Find("ollama", filepath.Join(local, "Programs", "Ollama"), "/usr/local/bin", "/usr/bin")
	}
	if c.OllamaExe == "off" {
		c.OllamaExe = ""
	}
	if c.LlamaServer == "" {
		dirs := []string{filepath.Join(here, "engines", "llama.cpp"), here}
		if c.OllamaExe != "" {
			// Ollama livre llama-server à côté de lui : lib\ollama (Windows), ../lib/ollama (Linux)
			o := c.OllamaExe
			if r, err := filepath.EvalSymlinks(o); err == nil {
				o = r
			}
			dirs = append(dirs, filepath.Join(filepath.Dir(o), "lib", "ollama"), filepath.Join(filepath.Dir(o), "..", "lib", "ollama"))
		}
		c.LlamaServer = Find("llama-server", dirs...)
	}
	if c.ColibriDir == "" {
		for _, d := range []string{filepath.Join(here, "engines", "colibri"), filepath.Join(base, "colibri"), filepath.Join(base, "Downloads", "colibri-main")} {
			if hasColi(d) || hasColi(filepath.Join(d, "c")) {
				c.ColibriDir = d
				break
			}
		}
	}
	if c.ColibriDir != "" && !hasColi(c.ColibriDir) {
		c.ColibriDir = filepath.Join(c.ColibriDir, "c") // dépôt source : le lanceur est dans c/
	}
	if c.ColibriDir != "" && !hasColi(c.ColibriDir) {
		return fmt.Errorf("colibri_dir : aucun lanceur « coli » dans %s", filepath.Dir(c.ColibriDir))
	}
	if len(c.Python) == 0 {
		names := [][]string{{"python3"}, {"python"}}
		if runtime.GOOS == "windows" {
			names = [][]string{{"py", "-3"}, {"python"}, {"python3"}}
		}
		if p := filepath.Join(here, "engines", "python", "python.exe"); runtime.GOOS == "windows" && exists(p) {
			names = append([][]string{{p}}, names...) // celui livré avec Hub-IA
		}
		for _, n := range names {
			// Lancer Python pour de vrai : sous Windows, « python » peut n'être que le raccourci du Store.
			try := exec.Command(n[0], append(n[1:], "-c", "import sys; sys.exit(sys.version_info < (3, 10))")...)
			hw.HideWindow(try)
			if try.Run() == nil {
				c.Python = n
				break
			}
		}
	}
	// Repli pour les modèles que ni llama.cpp ni colibrì ne lisent, s'il est installé.
	if !c.HasFormat("safetensors") {
		if t := Find("transformers", filepath.Join(here, "engines", "transformers", "Scripts"), filepath.Join(here, "engines", "transformers", "bin")); t != "" {
			c.Extra = append(c.Extra, Extra{Name: "transformers", Formats: []string{"safetensors"}, Model: "{model}",
				Command: []string{t, "serve", "{model}", "--host", "127.0.0.1", "--port", "{port}"},
				Env:     []string{"HF_HUB_OFFLINE=1", "PYTHONUTF8=1"}})
		}
	}
	return nil
}

type Times struct{ KeepAlive, Load time.Duration }

func (c *Config) Durations() (t Times, err error) {
	if t.KeepAlive, err = ParseKeepAlive(c.KeepAlive); err != nil {
		return t, fmt.Errorf("keep_alive : %w", err)
	}
	if t.Load, err = time.ParseDuration(c.LoadTimeout); err != nil {
		return t, fmt.Errorf("load_timeout : %w", err)
	}
	return
}

// ParseKeepAlive suit la convention d'Ollama : durée Go ou nombre de secondes, négatif = infini.
func ParseKeepAlive(s string) (time.Duration, error) {
	d, err := time.ParseDuration(s)
	if err != nil {
		var n int64
		if n, err = json.Number(s).Int64(); err != nil {
			return 0, fmt.Errorf("durée invalide %q", s)
		}
		d = time.Duration(n) * time.Second
	}
	return d, nil
}

func exists(p string) bool { st, err := os.Stat(p); return err == nil && !st.IsDir() }

func hasColi(dir string) bool {
	st, err := os.Stat(filepath.Join(dir, "coli"))
	return err == nil && st.Mode().IsRegular()
}

// Find cherche un exécutable dans dirs, puis dans le PATH.
func Find(name string, dirs ...string) string {
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	for _, d := range dirs {
		p := filepath.Join(d, name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	p, err := exec.LookPath(name)
	if err != nil {
		return ""
	}
	p, _ = filepath.Abs(p)
	return p
}

// HasFormat dit si un moteur tiers prend ce format.
func (c *Config) HasFormat(f string) bool {
	for _, e := range c.Extra {
		if f != "" && slices.Contains(e.Formats, f) {
			return true
		}
	}
	return false
}
