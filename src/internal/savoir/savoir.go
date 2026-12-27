// Package savoir est la base de connaissances locale de VsOllama. Elle vit sur le PC, à côté
// des conversations mais SÉPARÉE d'elles : supprimer une conversation n'efface rien ici. On y
// range les scans, les recherches et une copie des conversations, pour pouvoir y revenir plus
// tard. La personne voit tout dans la page « Savoir » et peut tout effacer.
package savoir

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Fiche : une information gardée. Source relie la fiche à son origine (conversation, adresse web).
type Fiche struct {
	ID     string    `json:"id"`
	Kind   string    `json:"kind"` // scan, recherche, page, conversation, note
	Title  string    `json:"title"`
	Text   string    `json:"text"`
	Source string    `json:"source,omitempty"` // "chat:<id>", une URL, ...
	At     time.Time `json:"at"`
}

type Store struct {
	Dir     string
	mu      sync.RWMutex
	items   map[string]Fiche  // par ID
	bySrc   map[string]string // Source -> ID, pour mettre à jour au lieu de dupliquer
	keepAll bool              // garder aussi chaque conversation (sinon : seulement les favorites)
}

func Open(dir string) (*Store, error) {
	s := &Store{Dir: dir, items: map[string]Fiche{}, bySrc: map[string]string{}}
	if err := os.MkdirAll(s.fichesDir(), 0o700); err != nil {
		return nil, err
	}
	ents, _ := os.ReadDir(s.fichesDir())
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(s.fichesDir(), e.Name()))
		if err != nil {
			continue
		}
		var f Fiche
		if json.Unmarshal(b, &f) == nil && f.ID != "" {
			s.items[f.ID] = f
			if f.Source != "" {
				s.bySrc[f.Source] = f.ID
			}
		}
	}
	if b, err := os.ReadFile(filepath.Join(dir, "config.json")); err == nil {
		var cfg struct {
			KeepAll bool `json:"keep_all"`
		}
		if json.Unmarshal(b, &cfg) == nil {
			s.keepAll = cfg.KeepAll
		}
	}
	return s, nil
}

// KeepAll dit si chaque conversation est gardée (sinon seulement celles mises en favori).
func (s *Store) KeepAll() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.keepAll
}

// SetKeepAll change ce réglage et le garde sur le disque.
func (s *Store) SetKeepAll(v bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.keepAll = v
	b, _ := json.Marshal(map[string]bool{"keep_all": v})
	os.WriteFile(filepath.Join(s.Dir, "config.json"), b, 0o600)
}

func (s *Store) fichesDir() string { return filepath.Join(s.Dir, "fiches") }
func (s *Store) path(id string) string {
	return filepath.Join(s.fichesDir(), id+".json")
}

// Add range une nouvelle fiche. Si Source est donnée et déjà connue, la fiche est remplacée
// (une conversation tient une seule fiche, mise à jour ; un scan ou une recherche en ajoute une).
func (s *Store) Add(f Fiche) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f.At.IsZero() {
		f.At = time.Now()
	}
	if f.Source != "" {
		if id, ok := s.bySrc[f.Source]; ok {
			f.ID = id
		}
	}
	if f.ID == "" {
		f.ID = f.At.UTC().Format("20060102-150405.000000")
	}
	s.items[f.ID] = f
	if f.Source != "" {
		s.bySrc[f.Source] = f.ID
	}
	if b, err := json.MarshalIndent(f, "", " "); err == nil {
		os.WriteFile(s.path(f.ID), b, 0o600)
	}
	return f.ID
}

// List rend les fiches les plus récentes d'abord (au plus n ; 0 : toutes).
func (s *Store) List(n int) []Fiche {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Fiche, 0, len(s.items))
	for _, f := range s.items {
		out = append(out, trim(f))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	if n > 0 && len(out) > n {
		out = out[:n]
	}
	return out
}

// Search classe les fiches par correspondance avec les mots cherchés (plein texte, local).
func (s *Store) Search(query string, n int) []Fiche {
	terms := words(query)
	if len(terms) == 0 {
		return s.List(n)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	type hit struct {
		f     Fiche
		score int
	}
	var hits []hit
	for _, f := range s.items {
		title := strings.ToLower(f.Title)
		body := strings.ToLower(f.Text)
		sc := 0
		for _, t := range terms {
			sc += 3 * strings.Count(title, t)
			sc += strings.Count(body, t)
		}
		if sc > 0 {
			hits = append(hits, hit{trim(f), sc})
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].f.At.After(hits[j].f.At)
	})
	var out []Fiche
	for i, h := range hits {
		if n > 0 && i >= n {
			break
		}
		out = append(out, h.f)
	}
	return out
}

// Full rend une fiche entière (texte complet) par ID.
func (s *Store) Full(id string) (Fiche, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	f, ok := s.items[id]
	return f, ok
}

func (s *Store) Delete(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f, ok := s.items[id]; ok && f.Source != "" {
		delete(s.bySrc, f.Source)
	}
	delete(s.items, id)
	os.Remove(s.path(id))
}

// Clear efface toute la base.
func (s *Store) Clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items = map[string]Fiche{}
	s.bySrc = map[string]string{}
	os.RemoveAll(s.fichesDir())
	os.MkdirAll(s.fichesDir(), 0o700)
}

func (s *Store) Count() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.items)
}

// trim raccourcit le texte pour les listes ; Full donne le texte entier.
func trim(f Fiche) Fiche {
	if len(f.Text) > 600 {
		f.Text = f.Text[:600] + "…"
	}
	return f
}

func words(q string) []string {
	var out []string
	for _, w := range strings.FieldsFunc(strings.ToLower(q), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if len(w) >= 2 {
			out = append(out, w)
		}
	}
	return out
}
