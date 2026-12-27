package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"hub-ia/internal/hw"
	"hub-ia/internal/registry"
	"hub-ia/internal/router"
	"hub-ia/internal/squeeze"
)

// Outils pour tirer plus d'un PC modeste : compresser un modèle, contrôler ce qu'il y perd,
// voir ce qui occupe la mémoire.

func (s *Server) improveRoutes(m *http.ServeMux) {
	m.HandleFunc("POST /vs/compress", s.compress)
	m.HandleFunc("POST /vs/compress/stop", func(w http.ResponseWriter, _ *http.Request) { s.Squeeze.Stop(); reply(w, 200, ok) })
	m.HandleFunc("GET /vs/apps", func(w http.ResponseWriter, r *http.Request) {
		if s.here(w, r) { // la liste des programmes ouverts ne regarde que ce PC
			reply(w, 200, hw.Apps(8))
		}
	})
	m.HandleFunc("POST /vs/exam", s.startExam)
	m.HandleFunc("POST /vs/exam/stop", func(w http.ResponseWriter, _ *http.Request) { s.exams.halt(); reply(w, 200, ok) })
}

func (s *Server) levels(m *registry.Model) []router.Level {
	if m.Speech || m.Error != "" || m.Decision.Engine == "" || m.GGUF == nil {
		return nil
	}
	return s.Reg.Levels(m)
}

func (s *Server) compress(w http.ResponseWriter, r *http.Request) {
	var q struct{ Model, Level string }
	if err := readJSON(w, r, &q); err != nil {
		s.failErr(w, r, err)
		return
	}
	m := s.Reg.Get(q.Model)
	if m == nil {
		s.fail(w, r, 404, "modèle introuvable")
		return
	}
	l := s.levels(m)
	i := slices.IndexFunc(l, func(l router.Level) bool { return l.Name == q.Level })
	if i < 0 {
		s.fail(w, r, 422, "ce niveau de compression ne convient pas à ce modèle")
		return
	}
	if err := s.Squeeze.Start(squeeze.Job{Model: m.ID, Level: q.Level, Source: m.Path, MMProj: m.MMProj, Size: m.Size, Target: l[i].Size}); err != nil {
		s.fail(w, r, 409, err.Error())
		return
	}
	reply(w, 202, ok)
}

// Petit examen : douze questions à réponse sûre, posées sans hasard. Il ne classe pas les
// modèles entre eux ; il montre si une compression ou un réglage a abîmé celui-ci.

type examItem struct {
	ask  string
	want *regexp.Regexp
}

func q(ask, want string) examItem { return examItem{ask, regexp.MustCompile(`(?i)` + want)} }

var paper = []examItem{
	q("Quelle est la capitale de l'Australie ? Réponds en un mot.", `canberra`),
	q("Combien font 17 + 26 ? Réponds par le nombre seul.", `\b43\b`),
	q("Combien font 12 × 7 ? Réponds par le nombre seul.", `\b84\b`),
	q("Léa a 15 pommes. Elle en donne 6, puis en achète 4. Combien en a-t-elle ? Termine par le nombre.", `\b13\b`),
	q("Un train part à 14 h 40 et roule 50 minutes. À quelle heure arrive-t-il ?", `15\s*(h|:|heures?)\s*30`),
	q("Traduis en anglais, sans rien ajouter : « Le chat dort sur la chaise. »", `the cat (is sleeping|sleeps) (on|in) the chair`),
	q("Quel est le contraire de « rapide » ? Réponds en un mot.", `\blent`),
	q("Qui a écrit « Les Misérables » ? Réponds par le nom.", `hugo`),
	q("Tous les Zorks sont bleus. Milo est un Zork. De quelle couleur est Milo ? Réponds en un mot.", `bleu`),
	q("Écris seulement cet objet JSON : la clé « ville » avec la valeur « Lyon ».", `\{\s*"ville"\s*:\s*"Lyon"\s*\}`),
	q("Écris en Python une fonction carre(x) qui rend le carré de x. Seulement le code.", `def carre\(x[^)]*\)[^\n]*:\s*(return\s+x\s*(\*\*\s*2|\*\s*x)|"""[\s\S]*return\s+x)`),
	q("Range ces nombres du plus petit au plus grand, séparés par des virgules : 9, 2, 7, 4.", `2,\s*4,\s*7,\s*9`),
}

// Exam est le résultat d'un modèle.
type Exam struct {
	Good   int       `json:"good"`
	Total  int       `json:"total"`
	Missed []string  `json:"missed,omitempty"`
	Speed  float64   `json:"speed,omitempty"`
	When   time.Time `json:"when"`
}

type exams struct {
	mu     sync.Mutex
	list   map[string]Exam
	model  string // en cours
	done   int
	err    string
	cancel context.CancelFunc
}

func (e *exams) halt() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.cancel != nil {
		e.cancel()
	}
}

func (e *exams) state() map[string]any {
	e.mu.Lock()
	defer e.mu.Unlock()
	return map[string]any{"model": e.model, "done": e.done, "total": len(paper), "error": e.err}
}

func (s *Server) examFile() string { return filepath.Join(s.Cfg.DataDir, "exam.json") }

func (s *Server) exam(id string) *Exam {
	s.exams.mu.Lock()
	defer s.exams.mu.Unlock()
	if s.exams.list == nil {
		s.exams.list = map[string]Exam{}
		b, _ := os.ReadFile(s.examFile())
		_ = json.Unmarshal(b, &s.exams.list)
	}
	if x, ok := s.exams.list[id]; ok {
		return &x
	}
	return nil
}

func (s *Server) startExam(w http.ResponseWriter, r *http.Request) {
	var q loadRequest
	if err := readJSON(w, r, &q); err != nil {
		s.failErr(w, r, err)
		return
	}
	m := s.Reg.Get(q.Model)
	if m == nil || m.Decision.Engine == "" {
		s.fail(w, r, 404, "modèle introuvable ou inutilisable")
		return
	}
	s.exam(m.ID) // lit les anciens résultats
	e := &s.exams
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.cancel != nil {
		s.fail(w, r, 409, "un examen est déjà en cours")
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	e.cancel, e.model, e.done, e.err = cancel, m.ID, 0, ""
	go func() {
		x, err := s.sit(ctx, m.ID)
		cancel()
		e.mu.Lock()
		defer e.mu.Unlock()
		e.cancel, e.model = nil, ""
		switch {
		case errors.Is(err, context.Canceled):
		case err != nil:
			e.err = m.ID + " : " + err.Error()
			slog.Warn("examen", "modèle", m.ID, "err", err)
		default:
			e.list[m.ID] = x
			b, _ := json.MarshalIndent(e.list, "", " ")
			if err := os.WriteFile(s.examFile(), b, 0o644); err != nil {
				slog.Warn("examen non enregistré", "err", err)
			}
		}
	}()
	reply(w, 202, ok)
}

func (s *Server) sit(ctx context.Context, model string) (Exam, error) {
	x := Exam{Total: len(paper), When: time.Now()}
	tokens, took := 0, 0.0
	for _, p := range paper {
		res, err := (&call{s: s, name: model, body: map[string]any{"max_tokens": 400, "temperature": 0, "seed": 1,
			"chat_template_kwargs": map[string]any{"enable_thinking": false}, "messages": []any{map[string]any{"role": "user", "content": p.ask}}}}).run(ctx, nil)
		if ctx.Err() != nil {
			return x, context.Canceled
		}
		if err != nil {
			return x, err
		}
		if p.want.MatchString(strings.NewReplacer("**", "", "`", "").Replace(res.content)) {
			x.Good++
		} else {
			got := []rune(strings.Join(strings.Fields(res.content), " "))
			x.Missed = append(x.Missed, fmt.Sprintf("%s Réponse : %s", p.ask, string(got[:min(len(got), 120)])))
		}
		if v := res.speed(); v > 0 && res.tokens > 8 {
			tokens += res.tokens
			took += float64(res.tokens) / v
		}
		s.exams.mu.Lock()
		s.exams.done++
		s.exams.mu.Unlock()
	}
	if took > 0 {
		x.Speed = float64(int(float64(tokens)/took*10)) / 10
	}
	return x, nil
}
