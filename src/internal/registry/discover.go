package registry

import (
	"context"
	"encoding/json"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"hub-ia/internal/gguf"
	"hub-ia/internal/hw"
)

// Les modèles déjà sur le PC (LM Studio, Hugging Face, Téléchargements, autre disque...) sont
// cherchés tout seuls et utilisés là où ils sont. Rien n'est copié, déplacé ni modifié.

// Search est l'état de cette recherche, pour la page.
type Search struct {
	Running bool   `json:"running"`
	Where   string `json:"where,omitempty"` // disque ou dossier examiné
	Found   int    `json:"found"`
	Hidden  int    `json:"hidden"` // retirés de la liste par la personne
}

const minFound = 50e6 // plus petit : fichier d'essai ou vocabulaire, pas un modèle

func (r *Registry) foundFile() string  { return filepath.Join(r.Data, "found.json") }
func (r *Registry) hiddenFile() string { return filepath.Join(r.Data, "hidden.json") }

func readList(p string) (l []string) {
	b, _ := os.ReadFile(p)
	_ = json.Unmarshal(b, &l)
	return l
}

func writeList(p string, l []string) error {
	b, _ := json.MarshalIndent(l, "", " ")
	return writeFile(p, b)
}

// Discover cherche sur tout le PC au démarrage et à la demande, et revoit souvent les
// endroits habituels, où un téléchargement peut arriver à tout moment.
func (r *Registry) Discover(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	r.discover(ctx, true)
	for {
		select {
		case <-ctx.Done():
			return
		case <-r.look:
			r.discover(ctx, true)
		case <-t.C:
			r.discover(ctx, false)
		}
	}
}

// Look demande une recherche complète ; all remet aussi les modèles retirés de la liste.
func (r *Registry) Look(all bool) error {
	if all {
		r.scanMu.Lock()
		err := writeList(r.hiddenFile(), []string{})
		r.scanMu.Unlock()
		if err != nil {
			return err
		}
		r.Rescan()
	}
	select {
	case r.look <- struct{}{}:
	default:
	}
	return nil
}

func (r *Registry) SearchState() Search {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.search
}

func (r *Registry) discover(ctx context.Context, full bool) {
	roots := r.Places
	if roots == nil {
		roots = UsualPlaces()
	}
	if full {
		drives := r.Drives
		if drives == nil {
			home, _ := os.UserHomeDir()
			drives = append([]string{home}, hw.Drives()...)
		}
		roots = append(slices.Clone(roots), drives...)
	}
	known := readList(r.foundFile())
	seen := map[string]bool{}
	n := len(known)
	show := func(where string) {
		if full {
			r.mu.Lock()
			r.search.Running, r.search.Where = where != "", where
			r.mu.Unlock()
		}
	}
	defer show("")
	for _, root := range roots {
		if ctx.Err() != nil {
			return
		}
		show(root)
		r.sweep(ctx, root, seen, func(p string) {
			if !slices.Contains(known, p) {
				known = append(known, p)
			}
		})
		if len(known) > n { // montrés au fur et à mesure : un gros disque prend du temps
			n = len(known)
			r.keep(known)
		}
	}
	if full {
		// Un fichier effacé est oublié ; un disque débranché ne l'est pas.
		known = slices.DeleteFunc(known, func(p string) bool {
			root := filepath.VolumeName(p) + string(filepath.Separator)
			return !exists(p) && exists(root) && (filepath.VolumeName(p) != "" || exists(filepath.Dir(p)))
		})
		r.keep(known)
		slog.Info("recherche de modèles sur le PC terminée", "trouvés", len(known))
	}
}

func (r *Registry) keep(l []string) {
	r.scanMu.Lock()
	err := writeList(r.foundFile(), l)
	r.scanMu.Unlock()
	if err != nil {
		slog.Warn("liste des modèles trouvés", "err", err)
	}
	r.Rescan()
}

// UsualPlaces : là où les autres programmes et le navigateur rangent les modèles.
func UsualPlaces() (out []string) {
	home, _ := os.UserHomeDir()
	in := func(base string, l ...string) {
		for _, d := range l {
			if base != "" {
				out = append(out, filepath.Join(base, filepath.FromSlash(d)))
			}
		}
	}
	for _, v := range []string{"HF_HUB_CACHE", "HUGGINGFACE_HUB_CACHE", "HF_HOME", "LLAMA_CACHE"} {
		if d := os.Getenv(v); d != "" {
			out = append(out, d)
		}
	}
	// LM Studio laisse choisir son dossier, et l'écrit ici.
	var lm struct {
		Dir string `json:"downloadsFolder"`
	}
	b, _ := os.ReadFile(filepath.Join(home, ".lmstudio", "settings.json"))
	if json.Unmarshal(b, &lm) == nil && filepath.IsAbs(lm.Dir) {
		out = append(out, lm.Dir)
	}
	in(home, ".lmstudio/models", ".cache/lm-studio/models", ".cache/huggingface/hub", ".cache/llama.cpp", "jan", ".cache/gpt4all", ".local/share/nomic.ai/GPT4All",
		"Downloads", "Desktop", "Documents", "OneDrive/Desktop", "OneDrive/Documents")
	in(os.Getenv("LOCALAPPDATA"), "nomic.ai/GPT4All", "llama.cpp", "Jan/data", "Programs/VsOllama")
	in(os.Getenv("APPDATA"), "Jan/data", "Msty/models", "MstyStudio/models-gguf", "LM Studio/models")
	return out
}

// skipDir : dossiers du système et des programmes, longs à lire et sans modèle à soi.
// Les dossiers cachés utiles sont dans UsualPlaces, comme racines.
func skipDir(name string) bool {
	switch name {
	case "windows", "windows.old", "program files", "program files (x86)", "programdata", "appdata", "node_modules", "proc", "sys", "steamapps",
		"system volume information", "recovery", "windowsapps", "site-packages":
		return true
	}
	return strings.HasPrefix(name, ".") || strings.HasPrefix(name, "$") || strings.HasSuffix(name, ".colibri")
}

func (r *Registry) sweep(ctx context.Context, root string, seen map[string]bool, add func(string)) {
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		name := strings.ToLower(d.Name())
		if d.IsDir() {
			voice := name == "voix" && strings.EqualFold(filepath.Base(filepath.Dir(p)), "engines") // livrée avec une autre copie de Hub-IA
			if p != root && (skipDir(name) || voice) || seen[p] || r.owns(p) || p == r.Data {
				return fs.SkipDir
			}
			seen[p] = true
			return nil
		}
		st := strings.HasSuffix(name, ".safetensors")
		if !st && (!strings.HasSuffix(name, ".gguf") || auxiliary(name)) {
			return nil
		}
		info, err := os.Stat(p) // suit les liens du cache Hugging Face
		if err != nil || !info.Mode().IsRegular() || elsewhere(info) {
			return nil
		}
		if st {
			dir := filepath.Dir(p)
			c, ok := safetensorsDir(dir)
			if !ok {
				return nil // fichier isolé, par exemple dans Téléchargements
			}
			if c.size > minFound && talks(dir) {
				add(dir)
			}
			return fs.SkipDir // le reste du dossier est le même modèle
		}
		if _, part, _, ok := gguf.SplitName(p); ok && part != 1 || info.Size() < minFound && !ok {
			return nil
		}
		add(p)
		return nil
	})
}

// talks : un dossier safetensors trouvé tout seul n'est montré que si c'est un modèle qui
// écrit du texte. Les autres (images, voix, recherche) rempliraient la liste pour rien.
func talks(dir string) bool {
	var c struct {
		Architectures []string `json:"architectures"`
	}
	b, _ := os.ReadFile(filepath.Join(dir, "config.json"))
	_ = json.Unmarshal(b, &c)
	return slices.ContainsFunc(c.Architectures, func(a string) bool {
		return strings.HasSuffix(a, "ForCausalLM") || strings.HasSuffix(a, "ForConditionalGeneration") && !strings.HasPrefix(a, "Whisper") && !strings.HasPrefix(a, "T5")
	})
}

// extras rend les modèles hors du dossier : ajoutés à la main, puis trouvés. Un modèle trouvé
// qui est la copie d'un autre (même nom, même taille) n'est pas montré deux fois.
func (r *Registry) extras(have []candidate) (out []candidate) {
	type twin struct {
		name string
		size uint64
	}
	key := func(c candidate) twin { return twin{strings.ToLower(label(c.path)), c.size} }
	seen, paths := map[twin]bool{}, map[string]bool{}
	take := func(c candidate) { out = append(out, c); seen[key(c)], paths[c.path] = true, true }
	for _, c := range have {
		seen[key(c)], paths[c.path] = true, true
	}
	for _, l := range r.Links() {
		if c, ok := linked(l); ok && !paths[c.path] {
			take(c)
		}
	}
	if r.Stay {
		return out
	}
	hidden, n := readList(r.hiddenFile()), 0
	for _, p := range readList(r.foundFile()) {
		if r.owns(p) || paths[p] || slices.Contains(hidden, p) {
			continue
		}
		if c, ok := linked(p); ok && !seen[key(c)] {
			take(c)
			n++
		}
	}
	r.mu.Lock()
	r.search.Found, r.search.Hidden = n, len(hidden)
	r.mu.Unlock()
	return out
}

// label est le nom lisible d'un modèle. Le cache Hugging Face range un modèle dans
// models--auteur--nom/snapshots/<empreinte> : l'empreinte ne dit rien à personne.
func label(path string) string {
	if up := filepath.Dir(path); filepath.Base(up) == "snapshots" {
		if l := strings.Split(filepath.Base(filepath.Dir(up)), "--"); len(l) > 1 {
			return l[len(l)-1]
		}
	}
	return filepath.Base(path)
}
