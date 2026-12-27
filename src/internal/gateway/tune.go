package gateway

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"sync"
	"time"

	"hub-ia/internal/engine"
	"hub-ia/internal/hw"
	"hub-ia/internal/registry"
	"hub-ia/internal/router"
)

// Réglage automatique : aucune règle ne prédit quel réglage est le plus rapide sur un PC
// donné. Quand le modèle chargé ne sert plus depuis un moment, Hub-IA essaie les autres
// réglages sur la même question et garde le meilleur. Toute vraie demande interrompt
// l'essai, qui reprendra plus tard.

const idleBeforeTune = 90 * time.Second

type tuner struct {
	mu     sync.Mutex
	cancel context.CancelFunc
	used   time.Time       // dernière vraie demande
	failed map[string]bool // essais sans résultat, à ne pas refaire en boucle
	st     *tuneState
}

type tuneState struct {
	Model string `json:"model"`
	Trial string `json:"trial"`
	Done  int    `json:"done"`
	Total int    `json:"total"`
}

func (t *tuner) init() { t.failed, t.used = map[string]bool{}, time.Now() }

func (t *tuner) state() *tuneState {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.st == nil {
		return nil
	}
	c := *t.st
	return &c
}

// yield : une vraie demande arrive.
func (t *tuner) yield() {
	t.mu.Lock()
	t.used = time.Now()
	c := t.cancel
	t.mu.Unlock()
	if c != nil {
		c()
	}
}

func (t *tuner) stop() { t.yield() }

// trials liste ce qui reste à mesurer pour un modèle.
func (s *Server) trials(m *registry.Model) (out []registry.Trial) {
	done := s.Reg.Speeds(m.ID)
	all := s.Reg.Profiles(m)
	if len(all) < 2 {
		return nil
	}
	for _, t := range all {
		if t.Engine == router.Colibri && m.Decision.Engine != router.Colibri && m.Decision.Mode == router.ModeGPU {
			continue // tout tient sur la carte : colibrì n'a rien à y gagner
		}
		if v := done[t.Key()]; v == 0 || v > 0 && !s.Reg.Tuned(m.ID, t.Key()) {
			out = append(out, t)
		}
	}
	return out
}

func (s *Server) untested(m *registry.Model) int { return len(s.trials(m)) }

// TuneLoop lance les essais quand le PC est au repos.
func (s *Server) TuneLoop(ctx context.Context) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		st := s.Engines.State()
		s.tune.mu.Lock()
		idle := s.tune.cancel == nil && time.Since(s.tune.used) > idleBeforeTune
		if st.Active > 0 || st.Loading != "" { // une longue réponse compte comme une activité
			s.tune.used, idle = time.Now(), false
		}
		s.tune.mu.Unlock()
		if m := s.Reg.Get(st.Model); idle && m != nil && m.ID == st.Model {
			if left := s.fresh(m); len(left) > 0 {
				s.tuneModel(m, left)
			}
		}
	}
}

func (s *Server) fresh(m *registry.Model) (out []registry.Trial) {
	s.tune.mu.Lock()
	defer s.tune.mu.Unlock()
	for _, t := range s.trials(m) {
		if !s.tune.failed[m.ID+"|"+t.Key()] {
			out = append(out, t)
		}
	}
	return out
}

// tuneModel mesure chaque réglage, puis recharge le meilleur.
func (s *Server) tuneModel(m *registry.Model, trials []registry.Trial) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.tune.mu.Lock()
	if s.tune.cancel != nil {
		s.tune.mu.Unlock()
		return
	}
	s.tune.cancel, s.tune.st = cancel, &tuneState{Model: m.ID, Total: len(trials)}
	s.tune.mu.Unlock()
	defer func() {
		s.tune.mu.Lock()
		s.tune.cancel, s.tune.st, s.tune.used = nil, nil, time.Now()
		s.tune.mu.Unlock()
	}()
	for i, t := range trials {
		s.tune.mu.Lock()
		s.tune.st.Trial, s.tune.st.Done = t.Key(), i
		s.tune.mu.Unlock()
		v, err := s.trial(ctx, m, t)
		if ctx.Err() != nil {
			slog.Info("essai de réglage interrompu", "modèle", m.ID)
			return
		}
		var le *engine.LoadError
		switch {
		case errors.As(err, &le), errors.Is(err, errBabble):
			s.Reg.Measured(m, t.Key(), -1, true)
			slog.Warn("réglage écarté", "modèle", m.ID, "réglage", t.Key(), "err", err)
		case err != nil:
			s.tune.mu.Lock()
			s.tune.failed[m.ID+"|"+t.Key()] = true
			s.tune.mu.Unlock()
			slog.Warn("réglage non mesuré", "modèle", m.ID, "réglage", t.Key(), "err", err)
		default:
			s.Reg.Measured(m, t.Key(), v, true)
			slog.Info("réglage mesuré", "modèle", m.ID, "réglage", t.Key(), "tok/s", v)
		}
	}
	if best := s.Reg.Get(m.ID); best != nil && best.Decision.Engine != "" {
		if sp, err := engine.Build(s.Cfg, best, s.Reg.Machine()); err == nil {
			sp.Exact = true
			if _, release, err := s.Engines.Acquire(ctx, sp); err == nil {
				release(nil)
			}
		}
	}
}

var errBabble = errors.New("réponse incohérente avec le calcul en parallèle")

var engineTalk = regexp.MustCompile(`(?i)moteur|engine|combustion|cylind|piston`)

func (s *Server) trial(ctx context.Context, m *registry.Model, t registry.Trial) (float64, error) {
	c, err := s.Reg.With(m, t.Engine, t.Profile)
	if err != nil {
		return 0, err
	}
	sp, err := engine.Build(s.Cfg, c, s.Reg.Machine())
	if err != nil {
		return 0, err
	}
	sp.Exact = true
	ask := func(n int) (float64, error) {
		res, err := (&call{s: s, name: m.ID, exact: &sp, body: map[string]any{"max_tokens": n, "temperature": 0.7, "seed": 1,
			"messages": []any{map[string]any{"role": "user", "content": "Explique en détail comment fonctionne un moteur à explosion."}}}}).run(ctx, nil)
		if err != nil {
			var le *engine.LoadError
			if errors.As(err, &le) && s.noKV8(m.ID, sp) {
				return 0, errors.New("contexte compressé refusé, essai à refaire")
			}
			return 0, err
		}
		if _, place := router.Split(t.Profile); place == router.PlaceTogether && !engineTalk.MatchString(res.content+res.thinking) {
			// Le calcul en parallèle est encore expérimental dans llama.cpp : rapide mais
			// incohérent, il est écarté comme un réglage qui ne démarre pas.
			return 0, errBabble
		}
		if v := res.speed(); v > 0 {
			return v, nil
		}
		return 0, errors.New("réponse trop courte pour mesurer")
	}
	// Un premier passage chauffe les caches d'experts ; sans lui, ils paraîtraient lents.
	v, err := ask(64)
	if err != nil || v < 3 {
		return v, err
	}
	return ask(192)
}

// bench relance tous les essais d'un modèle, à la demande.
func (s *Server) bench(w http.ResponseWriter, r *http.Request) {
	var q loadRequest
	if err := readJSON(w, r, &q); err != nil {
		s.failErr(w, r, err)
		return
	}
	m := s.Reg.Get(q.Model)
	if m == nil {
		s.fail(w, r, 404, "modèle introuvable dans le dossier")
		return
	}
	if s.tune.state() != nil {
		s.fail(w, r, 409, "des essais sont déjà en cours")
		return
	}
	trials := slices.Clone(s.Reg.Profiles(m))
	if len(trials) == 0 {
		s.fail(w, r, 422, cmp.Or(m.Decision.Reason, m.Error))
		return
	}
	go s.tuneModel(m, trials)
	reply(w, 202, map[string]int{"trials": len(trials)})
}

// sampler relève la mémoire libre, seulement quand une page est ouverte.
type sampler struct {
	mu        sync.Mutex
	n         int
	stop      chan struct{}
	ram, vram uint64
	cards     []hw.Card
}

func (p *sampler) watch(d int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.n += d
	if p.n == 1 && d > 0 {
		p.stop = make(chan struct{})
		go p.loop(p.stop)
	} else if p.n == 0 {
		close(p.stop)
	}
}

func (p *sampler) loop(stop chan struct{}) {
	t := time.NewTicker(4 * time.Second)
	defer t.Stop()
	const tenth = 100_000_000
	for {
		ram, vram, cards := hw.Available()/tenth*tenth, uint64(0), hw.Cards()
		for i := range cards {
			cards[i].Free = cards[i].Free / tenth * tenth
			vram += cards[i].Free
		}
		p.mu.Lock()
		p.ram, p.vram, p.cards = ram, vram, cards
		p.mu.Unlock()
		select {
		case <-stop:
			return
		case <-t.C:
		}
	}
}

func (p *sampler) last() (ram, vram uint64, cards []hw.Card) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.ram, p.vram, p.cards
}
