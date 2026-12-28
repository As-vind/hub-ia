// Package registry tient la liste des modèles du dossier /models : il le surveille,
// lit les en-têtes et écrit un manifeste par modèle, sans Modelfile.
package registry

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"hub-ia/internal/colibri"
	"hub-ia/internal/gguf"
	"hub-ia/internal/hw"
	"hub-ia/internal/router"

	"github.com/fsnotify/fsnotify"
)

// Model est un manifeste : ce qui est affiché, routé et lancé.
type Model struct {
	ID         string          `json:"id"`
	Path       string          `json:"path"` // premier fichier GGUF, ou dossier safetensors
	Format     string          `json:"format"`
	Size       uint64          `json:"size"`
	Modified   time.Time       `json:"modified"`
	Arch       string          `json:"arch"`
	Quant      string          `json:"quant,omitempty"`
	GGUF       *gguf.Info      `json:"gguf,omitempty"`
	MMProj     string          `json:"mmproj,omitempty"` // tour de vision posée à côté
	ColibriDir string          `json:"colibri_dir,omitempty"`
	ColibriWhy string          `json:"colibri_why,omitempty"` // pourquoi colibrì ne le lit pas
	Context    uint64          `json:"context,omitempty"`
	Vision     bool            `json:"vision,omitempty"`
	Audio      bool            `json:"audio,omitempty"`
	Speech     bool            `json:"speech,omitempty"` // modèle de parole : il lit, il ne discute pas
	Link       bool            `json:"link,omitempty"`   // fichier resté hors du dossier
	Decision   router.Decision `json:"decision"`
	Error      string          `json:"error,omitempty"` // fichier illisible : montré, jamais ignoré en silence

	facts router.Facts
	stamp string
}

type Registry struct {
	Dir, Data string
	Old       []string // dossiers de modèles d'avant, lus en plus
	Context   uint64   // 0 : choisi selon le modèle et la machine
	CanMTP    bool     // options connues du llama-server installé
	CanCache  bool
	CanFlux   bool
	CanKV8    bool
	Force     map[string]string
	Extra     map[string]string // format -> moteur tiers
	LlamaOK   bool
	Knows     func(arch string) (known, sure bool) // architectures du llama.cpp installé
	Held      func() uint64                        // RAM du moteur en marche, rendue avant le chargement suivant
	Tool      *colibri.Tool                        // nil : pas de colibrì
	ToolErr   string
	Stay      bool     // ne montrer aucun modèle trouvé hors du dossier
	Places    []string // où chercher souvent, et Drives une fois ; nil : tout le PC
	Drives    []string

	scanMu  sync.Mutex // un seul balayage à la fois
	mu      sync.RWMutex
	machine hw.Machine
	models  map[string]*Model
	pending map[string]waiting // chemins vus mais pas encore pris
	notes   []Note             // fichiers qui ne deviendront pas des modèles
	speeds  map[string]map[string]float64
	grown   map[string]uint64          // contextes agrandis pour de longues conversations
	tuned   map[string]map[string]bool // vitesses venant d'un essai, donc comparables entre elles
	kick    chan struct{}
	look    chan struct{} // recherche complète demandée
	search  Search
	probed  bool
}

func (r *Registry) Start(ctx context.Context, m hw.Machine) error {
	r.machine = m
	r.models, r.pending = map[string]*Model{}, map[string]waiting{}
	r.speeds, r.tuned = map[string]map[string]float64{}, map[string]map[string]bool{}
	if b, err := os.ReadFile(r.tunedFile()); err == nil {
		_ = json.Unmarshal(b, &r.tuned)
	}
	r.kick, r.look = make(chan struct{}, 1), make(chan struct{}, 1)
	if b, err := os.ReadFile(r.speedFile()); err == nil {
		_ = json.Unmarshal(b, &r.speeds)
	}
	r.sameCards()
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	for _, d := range r.dirs() {
		r.watchTree(w, d)
	}
	r.scan(true)
	go r.loop(ctx, w)
	return nil
}

// loop réagit aux événements du système (ReadDirectoryChangesW, inotify) et
// rebalaye de toute façon toutes les 30 s : un lecteur réseau n'envoie rien.
func (r *Registry) loop(ctx context.Context, w *fsnotify.Watcher) {
	defer w.Close()
	wait := time.NewTimer(30 * time.Second)
	var first time.Time // premier événement depuis le dernier balayage
	for {
		select {
		case <-ctx.Done():
			return
		case e := <-w.Events:
			if e.Has(fsnotify.Create) {
				if st, err := os.Stat(e.Name); err == nil && st.IsDir() {
					r.watchTree(w, e.Name)
				}
			}
			// Une copie émet des milliers d'événements : on attend une pause, mais pas plus de
			// 3 s, sinon un long téléchargement voisin cacherait les autres modèles.
			if first.IsZero() {
				first = time.Now()
			}
			wait.Reset(max(0, min(700*time.Millisecond, 3*time.Second-time.Since(first))))
			continue
		case err := <-w.Errors:
			slog.Warn("surveillance du dossier", "err", err) // tampon débordé : le balayage rattrape
			wait.Reset(time.Second)
			continue
		case <-r.kick:
		case <-wait.C:
		}
		first = time.Time{}
		if r.scan(false) {
			wait.Reset(2 * time.Second) // des copies sont en cours : on y revient vite
		} else {
			wait.Reset(30 * time.Second)
		}
	}
}

func (r *Registry) watchTree(w *fsnotify.Watcher, root string) {
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			if err := w.Add(p); err != nil {
				slog.Warn("dossier non surveillé", "dossier", p, "err", err)
			}
		}
		return nil
	})
}

// Reassess recalcule la décision d'un modèle avec la mémoire libre du moment, sans relire
// le fichier : appelé juste avant un chargement pour que l'avertissement « trop gros » soit à jour.
func (r *Registry) Reassess(name string) {
	if m := r.Get(name); m != nil {
		if m.GGUF != nil && m.Error == "" {
			r.resize(m)
		}
		r.redecide(m.ID) // sur une copie : un *Model publié est lu sans verrou
	}
}

// Rescan demande un balayage immédiat.
func (r *Registry) Rescan() {
	select {
	case r.kick <- struct{}{}:
	default:
	}
}

type candidate struct {
	path, format string
	files        []string
	size         uint64
	modified     time.Time
	stamp        string
}

// scan met la liste à jour ; il renvoie true si un fichier vient de changer et mérite d'être revu vite.
func (r *Registry) scan(first bool) bool {
	r.scanMu.Lock()
	defer r.scanMu.Unlock()
	var found []candidate
	var notes []Note
	for _, d := range r.dirs() {
		found = append(found, candidates(d)...)
		notes = append(notes, unusable(d)...)
	}
	found = append(found, r.extras(found)...)
	r.mu.RLock()
	old := map[string]*Model{}
	for _, m := range r.models {
		old[m.Path] = m
	}
	r.mu.RUnlock()

	next, pending := map[string]*Model{}, map[string]waiting{}
	now, soon := time.Now(), false
	for _, c := range found {
		if m := old[c.path]; m != nil && m.stamp == c.stamp {
			next[m.ID] = m
			continue
		}
		// Un fichier nouveau doit être stable entre deux balayages et ne plus être ouvert en écriture.
		w := r.pending[c.path]
		if w.stamp != c.stamp {
			w.since = now
		}
		later := func(why string) {
			pending[c.path] = waiting{c.stamp, w.since, why}
			soon = soon || now.Sub(w.since) < 2*settled
		}
		if why := hold(c, w, first, now); why != "" {
			later(why)
			continue
		}
		m, err := r.inspect(c, next)
		if errors.Is(err, gguf.ErrTruncated) {
			later(cut(err, w, now))
			continue
		}
		if err != nil {
			m.Error = err.Error()
		}
		slog.Info("modèle indexé", "id", m.ID, "moteur", m.Decision.Engine, "mode", m.Decision.Mode, "erreur", m.Error)
		next[m.ID] = m
	}
	r.mu.Lock()
	for id := range r.models {
		if next[id] == nil {
			slog.Info("modèle retiré", "id", id)
			os.Remove(r.manifest(id))
		}
	}
	r.models, r.pending, r.notes = next, pending, notes
	r.mu.Unlock()
	r.measureDisk()
	return soon
}

// measureDisk mesure une fois le disque des modèles, sur le plus gros fichier présent.
func (r *Registry) measureDisk() {
	r.mu.RLock()
	done, big := r.machine.DiskReal, ""
	var size uint64
	for _, m := range r.models {
		if m.Size > size && m.Error == "" && m.GGUF != nil {
			big, size = m.Path, m.Size
		}
	}
	r.mu.RUnlock()
	if done {
		return
	}
	v, ok := 0.0, false
	if big != "" {
		v, ok = hw.MeasureDisk(big, 700*time.Millisecond)
	}
	if !ok && !r.probed {
		r.probed = true
		v, ok = hw.ProbeDisk(r.Dir)
	}
	if ok {
		r.mu.Lock()
		r.machine.DiskGBs, r.machine.DiskReal = v, true
		r.mu.Unlock()
		slog.Info("disque mesuré", "Go/s", v)
		for _, m := range r.List() {
			r.redecide(m.ID)
		}
	}
}

func candidates(root string) []candidate {
	var out []candidate
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := strings.ToLower(d.Name())
		if d.IsDir() {
			if p != root && (strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".colibri")) {
				return fs.SkipDir
			}
			if c, ok := safetensorsDir(p); ok {
				out = append(out, c)
				return fs.SkipDir
			}
			if cfg := filepath.Join(p, "genai_config.json"); p != root && exists(cfg) { // montré avec la raison, plutôt qu'ignoré
				weights, _ := filepath.Glob(filepath.Join(escapeGlob(p), "*.onnx*"))
				if c, ok := stat(p, "onnx", append(weights, cfg)); ok {
					out = append(out, c)
				}
				return fs.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(name, ".safetensors") {
			if c, ok := stat(p, "checkpoint", []string{p}); ok && c.size > 100e6 && !exists(filepath.Join(filepath.Dir(p), "config.json")) {
				out = append(out, c)
			}
			return nil
		}
		if !strings.HasSuffix(name, ".gguf") || auxiliary(name) {
			return nil // .part, .crdownload, .tmp... ne se terminent pas par .gguf
		}
		if _, part, _, ok := gguf.SplitName(p); ok && part != 1 {
			return nil
		}
		files, err := gguf.Parts(p)
		if err != nil {
			files = []string{p}
		}
		if c, ok := stat(p, "gguf", files); ok {
			out = append(out, c)
		}
		return nil
	})
	return out
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// auxiliary : fichiers qui accompagnent un modèle sans en être un.
func auxiliary(name string) bool {
	return strings.Contains(name, "mmproj") || gguf.Auxiliary(name)
}

func safetensorsDir(dir string) (candidate, bool) {
	if _, err := os.Stat(filepath.Join(dir, "config.json")); err != nil {
		return candidate{}, false
	}
	files, _ := filepath.Glob(filepath.Join(escapeGlob(dir), "*.safetensors"))
	if len(files) == 0 {
		return candidate{}, false
	}
	return stat(dir, "safetensors", append(files, filepath.Join(dir, "config.json")))
}

var globMeta = regexp.MustCompile(`[*?\[]`)

func escapeGlob(s string) string { return globMeta.ReplaceAllString(s, "?") }

func stat(path, format string, files []string) (candidate, bool) {
	c := candidate{path: path, format: format, files: files}
	var b strings.Builder
	for _, f := range files {
		st, err := os.Stat(f)
		if err != nil {
			return c, false
		}
		c.size += uint64(st.Size())
		if st.ModTime().After(c.modified) {
			c.modified = st.ModTime()
		}
		b.WriteString(f + st.ModTime().String() + "|")
	}
	c.stamp = b.String() + time.Duration(c.size).String()
	return c, true
}

func (r *Registry) inspect(c candidate, next map[string]*Model) (*Model, error) {
	m := &Model{Link: !r.owns(c.path), Path: c.path, Format: c.format, Size: c.size, Modified: c.modified, stamp: c.stamp, ID: r.idFor(c.path, next)}
	var err error
	switch c.format {
	case "gguf":
		err = r.inspectGGUF(m)
	case "onnx", "checkpoint":
		m.facts = router.Facts{Format: c.format, Total: c.size}
	default:
		err = r.inspectSafetensors(m, c)
	}
	if err != nil {
		m.Decision = router.Decision{Mode: router.ModeNone, Reason: err.Error()}
		return m, err
	}
	r.decide(m)
	return m, nil
}

// LlamaWhy dit pourquoi llama.cpp ne lirait pas cette architecture, ou "".
func (r *Registry) LlamaWhy(arch string) string {
	if !r.LlamaOK {
		return "llama-server est introuvable"
	}
	if r.Knows != nil {
		if known, sure := r.Knows(arch); sure && !known {
			return "votre version de llama.cpp ne connaît pas l'architecture « " + arch + " »"
		}
	}
	return ""
}

func (r *Registry) inspectGGUF(m *Model) error {
	info, err := gguf.Open(m.Path)
	if err != nil {
		return err
	}
	if info.Arch == "" {
		return errors.New("GGUF sans general.architecture : ce n'est pas un modèle de langage")
	}
	m.GGUF, m.Arch, m.Quant = info, info.Arch, info.Quant()
	if info.BitNet {
		m.Format = "bitnet"
	}
	if dir := filepath.Dir(m.Path); !slices.Contains(r.dirs(), dir) && alone(dir, m.Path) {
		// Seulement dans le dossier propre au modèle : ailleurs, rien ne dit à qui il appartient.
		if near, _ := filepath.Glob(filepath.Join(escapeGlob(dir), "*mmproj*.gguf")); len(near) > 0 {
			m.MMProj = near[0]
		}
	}
	r.mu.RLock()
	m.Context = max(cmp.Or(r.Context, router.ContextFor(info, r.machine)), r.grown[m.ID])
	r.mu.RUnlock()
	m.Vision = m.MMProj != ""
	m.Speech = speaks[info.Arch]
	if side, err := gguf.Fields(m.MMProj); m.MMProj != "" && err == nil {
		see, told := side["clip.has_vision_encoder"].(bool)
		hear, _ := side["clip.has_audio_encoder"].(bool)
		say, _ := side["clip.has_gen_audio_encoder"].(bool)
		m.Vision = see || !told && !hear && !say                           // un vieux fichier sans ces clés est une tour de vision
		m.Speech = m.Speech || say && !strings.HasPrefix(info.Arch, "lfm") // LFM parle, mais discute aussi
	}
	m.facts = router.FactsOf(info, m.Context)
	m.facts.Format = m.Format
	switch {
	case r.Tool == nil:
		m.ColibriWhy = r.ToolErr
	case !r.Tool.CanImport(info.Arch):
		m.ColibriWhy = "architecture « " + info.Arch + " » absente de sa liste"
	default:
		m.facts.ColibriOK = true
	}
	return nil
}

// speaks : architectures de llama.cpp qui ne font que parler.
var speaks = map[string]bool{"qwen3tts": true, "pockettts": true}

// alone dit si dir ne contient qu'un modèle, quantifications multiples comprises.
func alone(dir, model string) bool {
	files, _ := filepath.Glob(filepath.Join(escapeGlob(dir), "*.gguf"))
	stem := func(p string) string {
		n := strings.ToLower(filepath.Base(p))
		if s, _, _, ok := gguf.SplitName(p); ok {
			n = strings.ToLower(s)
		}
		q := strings.ToLower((&gguf.Info{Files: []string{n + ".gguf"}}).Quant())
		return strings.Trim(strings.Replace(strings.TrimSuffix(n, ".gguf"), q, "", 1), "-._")
	}
	for _, f := range files {
		if !auxiliary(strings.ToLower(filepath.Base(f))) && stem(f) != stem(model) {
			return false
		}
	}
	return true
}

// idFor donne un nom court et unique, y compris parmi les modèles du balayage en cours.
func (r *Registry) idFor(path string, next map[string]*Model) string {
	name := label(path)
	if stem, _, _, ok := gguf.SplitName(path); ok {
		name = stem
	}
	id := slug(strings.TrimSuffix(strings.TrimSuffix(name, ".gguf"), ".safetensors"))
	r.mu.RLock()
	defer r.mu.RUnlock()
	taken := func(id string) bool {
		a, b := r.models[id], next[id]
		return a != nil && a.Path != path || b != nil && b.Path != path
	}
	if taken(id) {
		id = slug(filepath.Base(filepath.Dir(path)) + "-" + id)
	}
	for base, n := id, 2; taken(id); n++ {
		id = fmt.Sprintf("%s-%d", base, n)
	}
	return id
}

var unsafe = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

func slug(s string) string { return strings.Trim(unsafe.ReplaceAllString(s, "-"), "-.") }

// decide route le modèle. Si colibrì est retenu, l'import est fait tout de suite :
// il ne lit que l'en-tête, et son refus renvoie le modèle au routeur avec la raison.
func (r *Registry) decide(m *Model) {
	r.mu.RLock()
	mach := r.machine
	m.facts.Measured = r.speeds[m.ID]
	r.mu.RUnlock()
	mach.RAMAvail = r.available() // libre maintenant : un dense trop gros doit être signalé, pas lancé dans le vide
	m.facts.LlamaWhy = r.LlamaWhy(m.Arch)
	m.facts.CanMTP, m.facts.CanCache, m.facts.CanFlux, m.facts.CanKV8 = r.CanMTP, r.CanCache, r.CanFlux, r.CanKV8
	m.facts.Forced = r.Force[m.ID]
	m.facts.ColibriWhy = m.ColibriWhy
	// Un moteur tiers pour safetensors ne sert qu'aux modèles que colibrì refuse.
	if name := r.Extra[m.Format]; name != "" && !(m.Format == "safetensors" && m.facts.ColibriOK) {
		m.Decision = router.Decision{Engine: name, Mode: router.ModeRAM, Reason: "format « " + m.Format + " » confié au moteur tiers " + name,
			Placement: router.Placement{RAM: m.Size}, Measured: m.facts.Measured[name]}
		r.save(m)
		return
	}
	if m.Speech {
		m.Decision = router.Decision{Mode: router.ModeNone, Reason: "modèle de parole : il ne discute pas, il lit les réponses à voix haute. Choisissez sa voix dans « Mon PC »"}
		if m.MMProj == "" {
			m.Decision.Reason = "modèle de parole : il lui manque son fichier « mmproj », à mettre avec lui dans un dossier à part"
		}
		r.save(m)
		return
	}
	m.Decision = router.Decide(m.facts, mach)
	if m.Decision.Engine == router.Colibri {
		if err := r.PrepareColibri(m); err != nil {
			m.facts.ColibriOK = false
			m.facts.ColibriWhy = m.ColibriWhy
			m.Decision = router.Decide(m.facts, mach)
		}
	}
	r.save(m)
}

// PrepareColibri crée au besoin le dossier colibrì du modèle.
func (r *Registry) PrepareColibri(m *Model) error {
	if r.Tool == nil || !m.facts.ColibriOK {
		return errors.New("colibrì ne lit pas ce modèle : " + cmp.Or(m.ColibriWhy, r.ToolErr))
	}
	if m.Format == "safetensors" {
		m.ColibriDir = m.Path
		return nil
	}
	out := filepath.Join(r.Data, "colibri", m.ID)
	if st, err := os.Stat(filepath.Join(out, "gguf.json")); err != nil || st.ModTime().Before(m.Modified) {
		if err := r.Tool.Import(m.Path, out); err != nil {
			m.ColibriWhy = err.Error()
			return err
		}
	}
	m.ColibriDir = out
	return nil
}

// Profiles liste les essais qui départagent les réglages de ce modèle, par clé de mesure.
func (r *Registry) Profiles(m *Model) (out []Trial) {
	if m.Error != "" || m.Decision.Engine == "" {
		return nil
	}
	mach := r.Machine()
	if m.Format == "gguf" && r.LlamaOK {
		for _, p := range router.Profiles(m.facts, mach) {
			out = append(out, Trial{router.LlamaCpp, p})
		}
	}
	if m.facts.ColibriOK {
		out = append(out, Trial{router.Colibri, ""})
	}
	return out
}

// Levels liste les compressions utiles à ce modèle sur ce PC.
func (r *Registry) Levels(m *Model) []router.Level {
	if m.GGUF == nil || m.GGUF.BitNet {
		return nil
	}
	return router.Levels(m.facts, m.GGUF.Params, r.Machine())
}

// Trial est un moteur avec son réglage.
type Trial struct{ Engine, Profile string }

func (t Trial) Key() string { return router.Key(t.Engine, t.Profile) }

// Speeds rend les mesures d'un modèle.
func (r *Registry) Speeds(id string) map[string]float64 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.speeds[id] // jamais modifiée une fois publiée
}

// sameCards oublie les vitesses mesurées quand les cartes ou leur moteur ont changé :
// une carte ajoutée, ou CUDA à la place de Vulkan, rend les anciennes trompeuses.
func (r *Registry) sameCards() {
	sig := ""
	for _, g := range r.machine.GPUs {
		sig += fmt.Sprintf("%s/%d/%s;", g.Name, g.VRAM>>30, g.Device)
	}
	file := filepath.Join(r.Data, "cards.txt")
	old, err := os.ReadFile(file)
	if string(old) == sig && (err == nil || sig == "") {
		return
	}
	r.speeds, r.tuned = map[string]map[string]float64{}, map[string]map[string]bool{}
	if err := errors.Join(writeFile(r.speedFile(), []byte("{}")), writeFile(r.tunedFile(), []byte("{}")), writeFile(file, []byte(sig))); err != nil {
		slog.Warn("mesures non remises à zéro", "err", err)
	}
}

// SetCards prend en compte des cartes revues, après l'installation d'un moteur.
func (r *Registry) SetCards(m hw.Machine) {
	r.scanMu.Lock()
	defer r.scanMu.Unlock()
	r.mu.Lock()
	r.machine.GPUs, r.machine.Shared = m.GPUs, m.Shared
	r.sameCards()
	r.mu.Unlock()
	for _, o := range r.List() {
		if o.GGUF != nil {
			r.resize(o)
		}
		r.redecide(o.ID)
	}
}

// resize revoit la taille du contexte, d'après la mémoire libre du moment.
func (r *Registry) resize(o *Model) {
	mach := r.Machine()
	r.mu.Lock()
	defer r.mu.Unlock()
	m := *o
	m.Context = max(cmp.Or(r.Context, router.ContextFor(o.GGUF, mach)), r.grown[o.ID])
	m.facts.KV = router.FactsOf(o.GGUF, m.Context).KV
	if r.models[m.ID] == o {
		r.models[m.ID] = &m
	}
}

// Grow double le contexte d'un modèle pour une conversation devenue longue, si la mémoire le
// permet sans le ralentir. Rend le contexte à jour. Un contexte fixé dans la configuration ne bouge pas.
func (r *Registry) Grow(name string) uint64 {
	o := r.Get(name)
	if o == nil || o.GGUF == nil || r.Context > 0 {
		return 0
	}
	n, ok := router.Larger(o.GGUF, o.Context, r.Machine())
	if !ok {
		return o.Context
	}
	m := *o
	m.Context, m.facts.KV = n, router.FactsOf(o.GGUF, n).KV
	r.mu.Lock()
	if r.models[m.ID] == o {
		r.models[m.ID] = &m
		if r.grown == nil {
			r.grown = map[string]uint64{}
		}
		r.grown[m.ID] = n
	}
	r.mu.Unlock()
	r.redecide(m.ID)
	return n
}

func (r *Registry) redecide(id string) {
	r.mu.RLock()
	o := r.models[id]
	r.mu.RUnlock()
	if o == nil || o.Error != "" {
		return
	}
	m := *o
	r.decide(&m)
	r.mu.Lock()
	if r.models[id] == o {
		r.models[id] = &m
	}
	r.mu.Unlock()
}

// Tuned : ce réglage a-t-il été mesuré par un essai ? Une conversation, à froid ou longue, ne compte pas.
func (r *Registry) Tuned(id, key string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.tuned[id][key]
}

// Measured enregistre une vitesse : elle remplace l'estimation et peut changer le moteur.
// Un essai remplace ce qu'une conversation avait donné ; deux essais font une moyenne.
// tokS négatif note un réglage qui ne démarre pas ici.
func (r *Registry) Measured(m *Model, engine string, tokS float64, trial bool) {
	if m == nil {
		return
	}
	id := m.ID
	r.mu.Lock()
	if r.speeds[id] == nil {
		r.speeds[id] = map[string]float64{}
	}
	s := map[string]float64{} // copie : les Facts en circulation gardent l'ancienne
	for k, v := range r.speeds[id] {
		s[k] = v
	}
	if old := s[engine]; old > 0 && tokS > 0 && r.tuned[id][engine] == trial {
		tokS = old*0.6 + tokS*0.4
	}
	s[engine] = float64(int(tokS*100+.5)) / 100
	r.speeds[id] = s
	if trial {
		if r.tuned[id] == nil {
			r.tuned[id] = map[string]bool{}
		}
		r.tuned[id][engine] = true
	}
	b, _ := json.MarshalIndent(r.speeds, "", " ")
	t, _ := json.MarshalIndent(r.tuned, "", " ")
	r.mu.Unlock()
	writeFile(r.speedFile(), b)
	writeFile(r.tunedFile(), t)
	r.scanMu.Lock()
	defer r.scanMu.Unlock()
	r.redecide(id)
}

func (r *Registry) speedFile() string         { return filepath.Join(r.Data, "measured.json") }
func (r *Registry) tunedFile() string         { return filepath.Join(r.Data, "tuned.json") }
func (r *Registry) manifest(id string) string { return filepath.Join(r.Data, "manifests", id+".json") }

func (r *Registry) save(m *Model) {
	b, err := json.MarshalIndent(m, "", " ")
	if err == nil {
		err = writeFile(r.manifest(m.ID), b)
	}
	if err != nil {
		slog.Warn("manifeste non écrit", "id", m.ID, "err", err)
	}
}

func writeFile(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path+".tmp", b, 0o644); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

// available : la RAM dont disposera le prochain modèle. Le moteur en marche s'arrête avant
// que le suivant démarre, donc sa mémoire compte comme libre.
func (r *Registry) available() uint64 {
	a := hw.Available()
	if a > 0 && r.Held != nil {
		a += r.Held()
	}
	return a
}

func (r *Registry) Machine() hw.Machine {
	r.mu.RLock()
	defer r.mu.RUnlock()
	m := r.machine
	m.RAMAvail, m.DiskFree = r.available(), hw.FreeSpace(r.Dir)
	return m
}

// List renvoie les modèles triés par nom. Un *Model publié n'est plus jamais modifié.
func (r *Registry) List() []*Model {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*Model, 0, len(r.models))
	for _, m := range r.models {
		out = append(out, m)
	}
	slices.SortFunc(out, func(a, b *Model) int { return cmp.Compare(strings.ToLower(a.ID), strings.ToLower(b.ID)) })
	return out
}

// Copying liste les fichiers vus mais pas utilisables, avec la raison.
func (r *Registry) Copying() []Note {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := append([]Note{}, r.notes...)
	for p, w := range r.pending {
		out = append(out, Note{filepath.Base(p), w.why})
	}
	slices.SortFunc(out, func(a, b Note) int { return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.Why, b.Why)) })
	return out
}

// Get trouve un modèle par nom, avec ou sans « :latest », sans tenir compte de la casse.
func (r *Registry) Get(name string) *Model {
	name = strings.TrimSuffix(name, ":latest")
	r.mu.RLock()
	defer r.mu.RUnlock()
	if m := r.models[name]; m != nil {
		return m
	}
	for id, m := range r.models {
		if strings.EqualFold(id, name) {
			return m
		}
	}
	return nil
}

// With renvoie une copie du modèle routée vers un autre moteur, pour un essai ou une mesure.
func (r *Registry) With(m *Model, eng, profile string) (*Model, error) {
	c := *m
	c.Decision.Profile = profile
	switch {
	case eng == router.Colibri:
		if err := r.PrepareColibri(&c); err != nil {
			return nil, err
		}
	case eng == router.LlamaCpp && (m.Format != "gguf" || !r.LlamaOK):
		return nil, errors.New("llama.cpp ne peut pas servir ce modèle")
	case eng != router.LlamaCpp:
		return nil, errors.New("moteur inconnu : " + eng)
	}
	c.Decision.Engine = eng
	if eng == router.LlamaCpp && profile != "" {
		router.Prepare(&c.Decision, m.facts, r.Machine())
	}
	return &c, nil
}

// Liens : un modèle déposé depuis un autre dossier y reste. Copier 200 Go pour rien
// prendrait des minutes et deux fois la place.

func (r *Registry) linkFile() string { return filepath.Join(r.Data, "links.json") }

func (r *Registry) Links() []string { return readList(r.linkFile()) }

func linked(p string) (candidate, bool) {
	st, err := os.Stat(p)
	if err != nil {
		return candidate{}, false // disque externe débranché : le lien reste, le modèle revient avec lui
	}
	if st.IsDir() {
		return safetensorsDir(p)
	}
	files, err := gguf.Parts(p)
	if err != nil {
		files = []string{p}
	}
	return stat(p, "gguf", files)
}

// dirs : les dossiers surveillés.
func (r *Registry) dirs() []string {
	out := []string{r.Dir}
	for _, o := range r.Old {
		if !slices.ContainsFunc(out, func(d string) bool { return within(d, o) || within(o, d) }) {
			out = append(out, o)
		}
	}
	return out
}

// owns : ce chemin est dans un dossier surveillé, ce n'est pas un lien.
func (r *Registry) owns(p string) bool {
	return slices.ContainsFunc(r.dirs(), func(d string) bool { return within(d, p) })
}

func within(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && filepath.IsLocal(rel)
}

// AddLink ajoute un modèle sans le copier. Un dossier de GGUF est accepté : tous ses modèles sont liés.
func (r *Registry) AddLink(p string) ([]string, error) {
	p, err := filepath.Abs(p)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(p)
	if err != nil {
		return nil, errors.New("introuvable : " + p)
	}
	var paths []string
	if st.IsDir() {
		for _, c := range candidates(p) {
			paths = append(paths, c.path)
		}
		if len(paths) > 200 {
			return nil, errors.New("ce dossier contient plus de 200 modèles : déposez un dossier plus précis")
		}
	} else if strings.HasSuffix(strings.ToLower(p), ".gguf") {
		if stem, _, total, ok := gguf.SplitName(p); ok { // n'importe quelle partie désigne le modèle
			p = filepath.Join(filepath.Dir(p), fmt.Sprintf("%s-%05d-of-%05d.gguf", stem, 1, total))
		}
		if auxiliary(strings.ToLower(filepath.Base(p))) {
			return nil, errors.New("ce fichier accompagne un modèle, ce n'est pas un modèle : déposez-le dans le même dossier que lui")
		}
		paths = []string{p}
	} else if strings.HasSuffix(strings.ToLower(p), ".safetensors") {
		return r.AddLink(filepath.Dir(p))
	}
	if len(paths) == 0 {
		return nil, errors.New("aucun modèle reconnu : il faut un fichier .gguf, ou un dossier avec config.json et des .safetensors")
	}
	r.scanMu.Lock()
	links := r.Links()
	for _, x := range paths {
		if !r.owns(x) && !slices.Contains(links, x) {
			links = append(links, x)
		}
	}
	err = writeList(r.linkFile(), links)
	if hidden := readList(r.hiddenFile()); err == nil && len(hidden) > 0 { // redemandé : il n'est plus caché
		err = writeList(r.hiddenFile(), slices.DeleteFunc(hidden, func(p string) bool { return slices.Contains(paths, p) }))
	}
	r.scanMu.Unlock()
	r.Rescan()
	return paths, err
}

// Remove retire un modèle : un lien est oublié, un modèle du dossier est effacé du disque.
func (r *Registry) Remove(m *Model) error {
	defer r.Rescan()
	r.scanMu.Lock()
	defer r.scanMu.Unlock()
	if m.Link {
		links := slices.DeleteFunc(r.Links(), func(p string) bool { return p == m.Path })
		hidden := readList(r.hiddenFile())
		if !slices.Contains(hidden, m.Path) { // sinon la recherche le remettrait aussitôt
			hidden = append(hidden, m.Path)
		}
		return errors.Join(writeList(r.linkFile(), links), writeList(r.hiddenFile(), hidden))
	}
	if !r.owns(m.Path) || slices.Contains(r.dirs(), m.Path) {
		return errors.New("modèle hors du dossier")
	}
	os.RemoveAll(filepath.Join(r.Data, "colibri", m.ID)) // import refait à la demande
	if m.Format != "gguf" && m.GGUF == nil {
		return os.RemoveAll(m.Path)
	}
	files := []string{m.Path}
	if m.GGUF != nil {
		files = m.GGUF.Files
	}
	for _, f := range files {
		if err := os.Remove(f); err != nil {
			return err
		}
	}
	if m.MMProj != "" {
		if left, _ := filepath.Glob(filepath.Join(escapeGlob(filepath.Dir(m.Path)), "*.gguf")); len(left) == 1 {
			os.Remove(m.MMProj)
		}
	}
	if d := filepath.Dir(m.Path); !slices.Contains(r.dirs(), d) {
		os.Remove(d) // n'aboutit que s'il est vide
	}
	return nil
}
