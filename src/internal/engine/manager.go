// Package engine démarre, surveille et arrête les moteurs. Un seul est actif à la
// fois : les gros modèles ont besoin de toute la mémoire.
package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"vsollama/internal/hw"
)

// Spec dit comment lancer un moteur ; elle est construite par specs.go.
type Spec struct {
	Key      string // identité : même clé = même processus réutilisable
	Same     string // même modèle, quel que soit le réglage : un moteur déjà chargé le sert
	Exact    bool   // ... sauf si ce réglage précis est demandé, pour une mesure
	Side     bool   // petit modèle qui cohabite avec le principal
	ModelID  string
	Engine   string
	Cmd      []string // {port} est remplacé au lancement
	Dir      string
	Env      []string
	Health   string // chemin HTTP qui répond 200 quand le modèle est chargé
	Profile  string // réglage de llama-server
	Upstream string // nom du modèle attendu par le moteur
	Token    string // clé exigée par le moteur, envoyée par la passerelle
	URL      string // moteur déjà lancé ailleurs : rien à démarrer ni à tuer
	// Stop demande un arrêt propre (colibrì sauvegarde sa carte de chaleur). Optionnel.
	Stop func(port int, tmp string)
	// States : dossier où le moteur écrit ses conversations, mais seulement quand on lui
	// demande de se fermer. Le tuer d'emblée perdrait leur état.
	States string
	// Release libère la mémoire d'un moteur externe. Optionnel.
	Release func()
}

type Proc struct {
	forget atomic.Bool // une conversation a été supprimée : son état ne doit pas aller sur le SSD
	Spec
	URL     string
	Started time.Time

	port    int
	tmp     string
	cmd     *exec.Cmd
	group   group         // tout l'arbre de processus
	done    chan struct{} // fermé à la mort du processus
	exit    error
	log     *tail
	refs    int
	idle    *time.Timer
	expires time.Time
	busy    time.Time // dernier signe d'activité : calcul, lecture du disque ou journal
}

type State struct {
	Loading string    `json:"loading,omitempty"`
	Waiting []string  `json:"waiting,omitempty"` // modèles demandés qui attendent leur tour
	Model   string    `json:"model,omitempty"`
	Engine  string    `json:"engine,omitempty"`
	Profile string    `json:"profile,omitempty"`
	Active  int       `json:"active"`
	Since   time.Time `json:"since,omitzero"`
	Expires time.Time `json:"expires,omitzero"`
	Last    string    `json:"last,omitempty"`  // dernière ligne du journal pendant un chargement
	Quiet   int       `json:"quiet,omitempty"` // secondes sans aucune activité : le moteur est sans doute bloqué
}

// LoadError : le moteur s'est arrêté de lui-même avant d'être prêt.
type LoadError struct{ msg string }

func (e *LoadError) Error() string { return e.msg }

// quietAfter : un moteur lent calcule ou lit le disque en permanence ; au-delà de ce
// silence total, il est signalé comme bloqué, mais jamais tué d'office.
const quietAfter = 2 * time.Minute

type Manager struct {
	Data      string // journaux et dossiers temporaires
	KeepAlive time.Duration
	Load      time.Duration

	turn chan struct{} // tourniquet : les changements de modèle passent un par un, dans l'ordre d'arrivée

	mu      sync.Mutex
	cur     *Proc
	loading string
	booting *Proc
	waiting []string
	cancel  context.CancelFunc
	drained chan struct{} // signalé quand refs retombe à 0
}

func New(data string, keep, load time.Duration) *Manager {
	return &Manager{Data: data, KeepAlive: keep, Load: load, turn: make(chan struct{}, 1), drained: make(chan struct{}, 1)}
}

// Acquire rend un moteur prêt pour spec. Il attend la fin des requêtes en cours sur
// l'ancien modèle, l'arrête, attend que la mémoire soit rendue, puis démarre le nouveau.
// release(keep) doit être appelé ; keep nil garde la durée par défaut.
func (m *Manager) Acquire(ctx context.Context, spec Spec) (*Proc, func(keep *time.Duration), error) {
	m.wait(spec.ModelID, 1)
	queued := true
	leave := func() {
		if queued {
			queued = false
			m.wait(spec.ModelID, -1)
		}
	}
	defer leave()
	select {
	case m.turn <- struct{}{}:
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	defer func() { <-m.turn }()

	m.mu.Lock()
	p := m.cur
	if p != nil && (p.Key == spec.Key || !spec.Exact && spec.Same != "" && p.Same == spec.Same) && p.alive() {
		p.refs++
		p.stopTimer()
		m.mu.Unlock()
		return p, m.releaser(p), nil
	}
	m.mu.Unlock()

	if err := m.drain(ctx, p); err != nil {
		return nil, nil, err
	}
	m.stop(p)
	leave()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if m.Load > 0 {
		ctx, cancel = context.WithTimeout(ctx, m.Load)
		defer cancel()
	}
	defer keepAwake()()
	m.mu.Lock()
	m.loading, m.cancel = spec.ModelID, cancel
	m.mu.Unlock()
	p, err := m.start(ctx, spec)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.loading, m.cancel, m.booting = "", nil, nil
	if err != nil {
		return nil, nil, err
	}
	p.refs = 1
	m.cur = p
	return p, m.releaser(p), nil
}

func (m *Manager) wait(id string, d int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if d > 0 {
		m.waiting = append(m.waiting, id)
	} else if i := slices.Index(m.waiting, id); i >= 0 {
		m.waiting = slices.Delete(slices.Clone(m.waiting), i, i+1)
	}
}

func (m *Manager) drain(ctx context.Context, p *Proc) error {
	for {
		m.mu.Lock()
		busy := p != nil && m.cur == p && p.refs > 0 && p.alive()
		m.mu.Unlock()
		if !busy {
			return nil
		}
		select {
		case <-m.drained:
		case <-p.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (m *Manager) releaser(p *Proc) func(*time.Duration) {
	var once sync.Once
	sleep := keepAwake()
	return func(keep *time.Duration) {
		once.Do(func() {
			sleep()
			m.mu.Lock()
			defer m.mu.Unlock()
			p.refs--
			if p.refs > 0 {
				return
			}
			select {
			case m.drained <- struct{}{}:
			default:
			}
			d := m.KeepAlive
			if keep != nil {
				d = *keep
			}
			p.stopTimer()
			if d < 0 {
				return
			}
			p.expires = time.Now().Add(d)
			p.idle = time.AfterFunc(d, func() { m.expire(p) })
		})
	}
}

func (m *Manager) expire(p *Proc) {
	m.turn <- struct{}{}
	defer func() { <-m.turn }()
	m.mu.Lock()
	// Une requête a pu arriver, ou repousser l'échéance, pendant l'attente du tourniquet.
	stale := m.cur != p || p.refs > 0 || time.Now().Before(p.expires) || p.expires.IsZero()
	m.mu.Unlock()
	if !stale {
		slog.Info("modèle inactif, mémoire libérée", "modèle", p.ModelID)
		m.stop(p)
	}
}

// Unload libère la mémoire tout de suite, y compris un chargement en cours.
func (m *Manager) Unload() {
	m.mu.Lock()
	if m.cancel != nil {
		m.cancel()
	}
	m.mu.Unlock()
	m.turn <- struct{}{}
	defer func() { <-m.turn }()
	m.mu.Lock()
	p := m.cur
	m.mu.Unlock()
	m.stop(p)
}

// Forget efface l'état des conversations sur le SSD, et celui que le moteur en marche
// a encore en mémoire ne sera pas écrit à son arrêt.
func (m *Manager) Forget(dir string) {
	m.mu.Lock()
	for _, p := range []*Proc{m.cur, m.booting} {
		if p != nil && p.States != "" {
			p.forget.Store(true)
		}
	}
	m.mu.Unlock()
	ClearStates(dir)
}

// ClearStates garde le verrou : un moteur en marche peut le tenir.
func ClearStates(dir string) {
	files, _ := filepath.Glob(filepath.Join(dir, "*.cache*"))
	for _, f := range files {
		os.Remove(f)
	}
}

func (m *Manager) State() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := State{Loading: m.loading, Waiting: slices.Clone(m.waiting)}
	p := m.cur
	if p != nil && p.alive() {
		s.Model, s.Engine, s.Profile, s.Active, s.Since, s.Expires = p.ModelID, p.Engine, p.Profile, p.refs, p.Started, p.expires
	}
	if m.booting != nil {
		p = m.booting
		s.Since, s.Last = p.Started, p.log.last(1)
	}
	if p != nil && p.cmd != nil && (s.Active > 0 || m.booting != nil) {
		if q := time.Since(p.busy); q > quietAfter {
			s.Quiet = int(q.Seconds())
		}
	}
	return s
}

// Held rend la RAM du moteur principal, qui sera libérée avant de charger un autre modèle.
func (m *Manager) Held() uint64 {
	m.mu.Lock()
	p := m.cur
	if m.booting != nil {
		p = m.booting
	}
	m.mu.Unlock()
	if p == nil || p.cmd == nil || !p.alive() {
		return 0
	}
	return p.group.memory()
}

// Serves : ce modèle est déjà chargé.
func (m *Manager) Serves(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cur != nil && m.cur.ModelID == id && m.cur.alive()
}

// Crash explique la mort du moteur, ou rend "" s'il tourne encore.
func (p *Proc) Crash() string {
	select {
	case <-p.done:
		return fmt.Sprintf("%s s'est arrêté tout seul (%v) :\n%s", p.Engine, p.exit, p.log.last(6))
	case <-time.After(700 * time.Millisecond): // la connexion tombe un peu avant le processus
		return ""
	}
}

// watch note l'activité du moteur, tous processus compris.
func (m *Manager) watch(p *Proc) {
	t := time.NewTicker(3 * time.Second)
	defer t.Stop()
	var prev, lines uint64
	for {
		select {
		case <-p.done:
			return
		case <-t.C:
		}
		u, n := p.group.usage(), p.log.count()
		// 30 ms de calcul en 3 s : bien plus que la veille d'un serveur HTTP inactif.
		if u > prev+30e6 || u < prev || n != lines || u == 0 {
			m.mu.Lock()
			p.busy = time.Now()
			m.mu.Unlock()
		}
		prev, lines = u, n
	}
}

func (p *Proc) stopTimer() {
	if p.idle != nil {
		p.idle.Stop()
	}
	p.expires = time.Time{}
}

func (p *Proc) alive() bool {
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

func (m *Manager) start(ctx context.Context, s Spec) (*Proc, error) {
	p := &Proc{Spec: s, Started: time.Now(), busy: time.Now(), done: make(chan struct{}), log: &tail{}}
	if s.URL != "" {
		p.URL = s.URL
		return p, nil
	}
	var err error
	if p.port, err = freePort(); err != nil {
		return nil, err
	}
	port := strconv.Itoa(p.port)
	p.URL = "http://127.0.0.1:" + port
	args := make([]string, len(s.Cmd))
	for i, a := range s.Cmd {
		args[i] = strings.ReplaceAll(a, "{port}", port)
	}
	if err := os.MkdirAll(filepath.Join(m.Data, "logs"), 0o755); err != nil {
		return nil, err
	}
	// Dossier temporaire privé : le fichier d'arrêt de colibrì s'y trouve.
	if p.tmp, err = os.MkdirTemp("", "vsollama-"); err != nil {
		return nil, err
	}
	p.cmd = exec.Command(args[0], args[1:]...)
	p.cmd.Dir = s.Dir
	p.cmd.Env = append(append(os.Environ(), s.Env...), "TMPDIR="+p.tmp, "TEMP="+p.tmp, "TMP="+p.tmp)
	for i, e := range p.cmd.Env {
		p.cmd.Env[i] = strings.ReplaceAll(e, "{port}", port)
	}
	pr, pw, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	name := s.Engine
	if s.Side {
		name += "-embeddings"
	}
	logFile, err := os.Create(filepath.Join(m.Data, "logs", name+".log"))
	if err != nil {
		return nil, err
	}
	p.cmd.Stdout, p.cmd.Stderr = pw, pw
	slog.Info("démarrage du moteur", "moteur", s.Engine, "modèle", s.ModelID, "commande", strings.Join(args, " "))
	err = p.group.start(p.cmd)
	pw.Close()
	if err != nil {
		pr.Close()
		os.RemoveAll(p.tmp)
		return nil, fmt.Errorf("%s ne démarre pas : %w", s.Engine, err)
	}
	m.mu.Lock()
	m.booting = p
	m.mu.Unlock()
	go m.watch(p)
	logged := make(chan struct{})
	go func() {
		io.Copy(io.MultiWriter(logFile, p.log), pr)
		pr.Close()
		logFile.Close()
		close(logged)
	}()
	go func() {
		p.exit = p.cmd.Wait()
		p.group.kill() // un enfant qui survivrait garderait la mémoire
		<-logged
		close(p.done)
	}()

	tick := time.NewTicker(150 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-p.done:
			os.RemoveAll(p.tmp)
			return nil, &LoadError{fmt.Sprintf("%s s'est arrêté pendant le chargement (%v) :\n%s", s.Engine, p.exit, p.log.last(12))}
		case <-ctx.Done():
			m.stop(p)
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return nil, fmt.Errorf("%s n'est pas prêt après %s :\n%s", s.Engine, m.Load, p.log.last(12))
			}
			return nil, errors.New("chargement annulé")
		case <-tick.C:
			if healthy(ctx, p.URL+s.Health) {
				slog.Info("moteur prêt", "moteur", s.Engine, "modèle", s.ModelID, "durée", time.Since(p.Started).Round(10*time.Millisecond))
				return p, nil
			}
		}
	}
}

// local ne passe jamais par un proxy configuré dans l'environnement.
var local = &http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 3 * time.Second}

func healthy(ctx context.Context, url string) bool {
	req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
	r, err := local.Do(req)
	if err != nil {
		return false
	}
	io.Copy(io.Discard, r.Body)
	r.Body.Close()
	return r.StatusCode == 200
}

func (m *Manager) stop(p *Proc) {
	if p == nil {
		return
	}
	m.mu.Lock()
	if m.cur == p {
		m.cur = nil
	}
	p.stopTimer()
	m.mu.Unlock()
	if p.cmd == nil { // moteur externe
		if p.Release != nil {
			p.Release()
		}
		return
	}
	free := hw.Available() + hw.FreeVRAM()
	wasAlive := p.alive()
	ask := p.States != "" && !p.forget.Load()
	if wasAlive && (p.Stop != nil || ask) {
		if ask {
			if err := p.group.ask(); err != nil {
				slog.Warn("état des conversations non gardé", "erreur", err)
			}
		} else {
			p.Stop(p.port, p.tmp)
		}
		select {
		case <-p.done:
		case <-time.After(15 * time.Second):
			slog.Warn("arrêt propre sans réponse, processus tué", "moteur", p.Engine)
		}
	}
	p.group.kill()
	<-p.done
	if p.forget.Load() {
		ClearStates(p.States)
	}
	os.RemoveAll(p.tmp)
	if wasAlive {
		waitMemory(free)
		slog.Info("moteur arrêté", "moteur", p.Engine, "modèle", p.ModelID)
	}
}

// waitMemory attend que la mémoire rendue se stabilise : le pilote graphique libère
// la VRAM un peu après la mort du processus, et mesurer trop tôt fait mal placer le suivant.
func waitMemory(before uint64) {
	prev := before
	for range 20 {
		time.Sleep(100 * time.Millisecond)
		now := hw.Available() + hw.FreeVRAM()
		if now <= prev+prev/200 && now >= before {
			return
		}
		prev = now
	}
}

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// tail garde la fin du journal, pour expliquer un échec sans ouvrir de fichier.
type tail struct {
	mu sync.Mutex
	b  []byte
	n  uint64
}

func (t *tail) count() uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.n
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.n += uint64(len(p))
	t.b = append(t.b, p...)
	if len(t.b) > 32<<10 {
		t.b = append([]byte(nil), t.b[len(t.b)-16<<10:]...)
	}
	return len(p), nil
}

func (t *tail) last(n int) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	lines := strings.Split(strings.TrimSpace(string(t.b)), "\n")
	return strings.Join(lines[max(0, len(lines)-n):], "\n")
}
