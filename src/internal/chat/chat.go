// Package chat garde les conversations sur le PC : un dossier par conversation, avec
// son texte et ses photos. Une réponse en cours y est écrite au fur et à mesure, donc
// fermer la page, ou même Hub-IA, ne perd pas ce qui est déjà produit.
package chat

import (
	"cmp"
	"crypto/rand"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"hub-ia/internal/web"
)

// États d'une réponse.
const (
	Queued       = "queued"    // un autre modèle finit d'abord son travail
	Loading      = "loading"   // le moteur charge le modèle
	Searching    = "searching" // recherche sur Internet
	Reading      = "reading"   // le modèle lit la question
	Thinking     = "thinking"  // le modèle raisonne (phase de réflexion, avant la réponse)
	Writing      = "writing"
	Running      = "running" // mode agent : une commande est en cours d'exécution
	Done         = "done"
	Condensing   = "condensing"   // agrandit la mémoire de la conversation
	Synthesizing = "synthesizing" // synthétise les anciens messages
	Full         = "full"         // contexte plein : la réponse peut être poursuivie
	Stopped      = "stopped"
	Failed       = "error"
	Interrupted  = "interrupted" // Hub-IA a été fermé pendant la réponse
	Waiting      = "waiting"     // mode agent : une action attend l'accord de la personne
)

// Step est une action de l'agent, telle que la personne la voit dans la conversation.
type Step struct {
	Tool     string   `json:"tool"`
	Title    string   `json:"title"`
	Output   string   `json:"output,omitempty"`
	Error    string   `json:"error,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
	Pending  bool     `json:"pending,omitempty"` // attend l'accord de la personne
}

type File struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

// Source est une page lue sur Internet pour répondre.
type Source = web.Source

type Message struct {
	Role      string          `json:"role"`
	Content   string          `json:"content"`
	Thinking  string          `json:"thinking,omitempty"`
	Images    []string        `json:"images,omitempty"` // noms de fichiers dans le dossier de la conversation
	Files     []File          `json:"files,omitempty"`
	Think     bool            `json:"think,omitempty"`      // question à laisser réfléchir avant de répondre
	Reflect   string          `json:"reflect,omitempty"`    // "auto" : réfléchir si la question le mérite ; "always" ; sinon jamais
	Length    string          `json:"length,omitempty"`     // "short", "long" ; sinon : selon la question
	Voice     bool            `json:"voice,omitempty"`      // question posée à voix haute, réponse écoutée
	Full      bool            `json:"full,omitempty"`       // lire les longs fichiers en entier
	Parts     bool            `json:"parts,omitempty"`      // réponse faite sur les passages utiles d'un long fichier
	Used      int             `json:"used,omitempty"`       // tokens occupés dans le contexte à la fin de cette réponse
	Older     int             `json:"older,omitempty"`      // anciens messages dont le modèle n'a relu que des passages
	OlderRead int             `json:"older_read,omitempty"` // ... et la part relue, en pour cent
	Synth     int             `json:"synth,omitempty"`      // part de leur synthèse lue, en pour cent ; 0 : pas de synthèse
	FileRead  int             `json:"file_read,omitempty"`  // part des fichiers joints lue, en pour cent
	Strays    bool            `json:"strays,omitempty"`     // la question quitte le sujet d'une longue conversation
	Looped    bool            `json:"looped,omitempty"`     // arrêtée parce que le modèle se répétait
	Online    bool            `json:"online,omitempty"`     // question pour laquelle Internet est permis
	Agent     bool            `json:"agent,omitempty"`      // réponse en mode agent (outils)
	Steps     []Step          `json:"steps,omitempty"`      // actions de l'agent, pour l'affichage
	Log       json.RawMessage `json:"log,omitempty"`        // fil de messages du modèle, pour reprendre après un accord
	Query     string          `json:"query,omitempty"`      // mots ou adresses envoyés au service de recherche
	Sources   []Source        `json:"sources,omitempty"`
	WebError  string          `json:"web_error,omitempty"`
	Model     string          `json:"model,omitempty"`  // demandé, puis celui qui répond vraiment
	Engine    string          `json:"engine,omitempty"` // moteur qui l'a servi ; vide tant que le modèle n'est pas prêt
	Before    string          `json:"before,omitempty"` // modèle qui a écrit le début, quand un autre poursuit
	Status    string          `json:"status,omitempty"`
	Error     string          `json:"error,omitempty"`
	Slow      string          `json:"slow,omitempty"` // pourquoi ce modèle sera lent ici, su dès son chargement
	Tokens    int             `json:"tokens,omitempty"`
	Speed     float64         `json:"speed,omitempty"`
	Progress  float64         `json:"progress,omitempty"` // lecture de la question, de 0 à 1
	Start     time.Time       `json:"start,omitzero"`
	End       time.Time       `json:"end,omitzero"`
}

func (m *Message) Active() bool {
	return m.Role == "assistant" && slices.Contains([]string{Queued, Loading, Searching, Condensing, Synthesizing, Reading, Thinking, Writing, Running}, m.Status)
}

type Chat struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Model     string    `json:"model"`
	Favorite  bool      `json:"favorite,omitempty"`
	Archived  bool      `json:"archived,omitempty"` // rangée hors de la liste principale
	Created   time.Time `json:"created"`
	Updated   time.Time `json:"updated"`
	Messages  []Message `json:"messages"`
	Covered   int       `json:"covered,omitempty"`   // anciens messages dont le modèle ne relit que des passages
	Synthesis string    `json:"synthesis,omitempty"` // début de la conversation en plus court, pour le modèle seul
	Synthed   int       `json:"synthed,omitempty"`   // nombre de messages que cette synthèse couvre

	version int // change quand la page doit tout relire, pas quand du texte s'ajoute
	saved   time.Time
	cancel  func()
}

type Store struct {
	Dir string

	mu    sync.Mutex
	chats map[string]*Chat
	ended bool // Hub-IA se ferme : les réponses restent « interrompues »
}

func Open(dir string) (*Store, error) {
	s := &Store{Dir: dir, chats: map[string]*Chat{}}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(dir, e.Name(), "chat.json"))
		if err != nil {
			continue
		}
		c := &Chat{}
		if err := json.Unmarshal(b, c); err != nil || c.ID != e.Name() {
			slog.Warn("conversation illisible, laissée en place", "dossier", e.Name(), "err", err)
			continue
		}
		for i := range c.Messages {
			if m := &c.Messages[i]; m.Active() {
				m.Status, m.End = Interrupted, c.Updated
			}
		}
		s.chats[c.ID] = c
	}
	return s, nil
}

var ErrMissing = errors.New("conversation introuvable")
var ErrBusy = errors.New("une réponse est déjà en cours dans cette conversation")

// Summary est une ligne de la liste.
type Summary struct {
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	Model    string    `json:"model"`
	Updated  time.Time `json:"updated"`
	Status   string    `json:"status,omitempty"` // celui de la dernière réponse
	Favorite bool      `json:"favorite,omitempty"`
	Archived bool      `json:"archived,omitempty"`
}

func (s *Store) List() []Summary {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Summary{}
	for _, c := range s.chats {
		x := Summary{ID: c.ID, Title: c.Title, Model: c.Model, Updated: c.Updated, Favorite: c.Favorite, Archived: c.Archived}
		if n := len(c.Messages); n > 0 {
			x.Status = c.Messages[n-1].Status
		}
		out = append(out, x)
	}
	slices.SortFunc(out, func(a, b Summary) int { return cmp.Or(b.Updated.Compare(a.Updated), cmp.Compare(a.ID, b.ID)) })
	return out
}

// Get rend une copie, avec sa version.
func (s *Store) Get(id string) (Chat, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.chats[id]
	if c == nil {
		return Chat{}, 0, ErrMissing
	}
	o := *c
	o.Messages = slices.Clone(c.Messages)
	o.cancel = nil
	return o, c.version, nil
}

// Last rend la version et le dernier message, sans copier la conversation.
func (s *Store) Last(id string) (int, Message, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.chats[id]
	if c == nil {
		return -1, Message{}, false
	}
	if len(c.Messages) == 0 {
		return c.version, Message{}, true
	}
	return c.version, c.Messages[len(c.Messages)-1], true
}

// Begin ajoute la question (nil pour refaire ou poursuivre) et ouvre la réponse.
// resume garde le début de réponse déjà écrit ; id vide crée une conversation.
func (s *Store) Begin(id, model string, q *Message, resume bool, cancel func()) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.chats[id]
	if id != "" && c == nil {
		return "", ErrMissing
	}
	now := time.Now()
	if c == nil {
		if q == nil {
			return "", ErrMissing
		}
		c = &Chat{ID: now.Format("20060102-150405-") + strings.ToLower(rand.Text()[:6]), Title: title(q), Created: now}
		s.chats[c.ID] = c
	}
	n := len(c.Messages)
	if n > 0 && c.Messages[n-1].Active() {
		return "", ErrBusy
	}
	switch {
	case q != nil:
		c.Archived = false // reprise : elle revient dans la liste
		c.Messages = append(c.Messages, *q, Message{Role: "assistant"})
	case n == 0:
		return "", errors.New("conversation vide")
	case c.Messages[n-1].Role != "assistant":
		c.Messages = append(c.Messages, Message{Role: "assistant"})
	case !resume:
		c.Messages[n-1] = Message{Role: "assistant"}
	}
	m := &c.Messages[len(c.Messages)-1]
	if m.Model != model {
		m.Before = ""
		if m.Content != "" {
			m.Before = m.Model
		}
	}
	m.Engine = ""
	m.Model, m.Status, m.Error, m.Start, m.End, m.Progress = model, Queued, "", now, time.Time{}, 0
	c.Model, c.Updated, c.cancel = model, now, cancel
	c.version++
	s.save(c)
	return c.ID, nil
}

// Cover note combien d'anciens messages ne sont plus relus en entier. Ils restent enregistrés.
func (s *Store) Cover(id string, n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.chats[id]; c != nil && n <= len(c.Messages) {
		c.Covered = n
		s.save(c)
	}
}

// Synthesize enregistre la synthèse des n premiers messages, qui restent affichés en entier.
func (s *Store) Synthesize(id, text string, n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.chats[id]; c != nil && n <= len(c.Messages) {
		c.Synthesis, c.Synthed = text, n
		s.save(c)
	}
}

// ReadAll demande que les fichiers joints à la conversation soient lus en entier.
func (s *Store) ReadAll(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.chats[id]
	if c == nil {
		return
	}
	for i := range c.Messages {
		if len(c.Messages[i].Files) > 0 {
			c.Messages[i].Full = true
		}
	}
}

// Update modifie la réponse en cours. Le disque suit au plus toutes les 3 s.
func (s *Store) Update(id string, f func(*Message)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.chats[id]
	if s.ended || c == nil || len(c.Messages) == 0 {
		return
	}
	m := &c.Messages[len(c.Messages)-1]
	f(m)
	if !m.Active() {
		m.End, c.Updated, c.cancel = time.Now(), time.Now(), nil
		s.save(c)
	} else if time.Since(c.saved) > 3*time.Second {
		s.save(c)
	}
}

// Stop est le seul arrêt possible d'une réponse : la personne l'a demandé.
func (s *Store) Stop(id string) {
	s.mu.Lock()
	c := s.chats[id]
	var cancel func()
	if c != nil {
		cancel = c.cancel
	}
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// SetFavorite garde une conversation en tête de liste. Sa date ne change pas.
func (s *Store) SetFavorite(id string, on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.chats[id]
	if c == nil {
		return ErrMissing
	}
	c.Favorite = on
	s.save(c)
	return nil
}

// SetArchived range une conversation à part, ou la remet dans la liste. Sa date ne change pas.
func (s *Store) SetArchived(id string, on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.chats[id]
	if c == nil {
		return ErrMissing
	}
	c.Archived = on
	s.save(c)
	return nil
}

func (s *Store) Rename(id, title string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.chats[id]
	if c == nil {
		return ErrMissing
	}
	if title = strings.TrimSpace(title); title == "" {
		return errors.New("titre vide")
	}
	c.Title = clip(title, 120)
	c.version++
	s.save(c)
	return nil
}

func (s *Store) Delete(id string) error {
	s.Stop(id)
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.chats[id]
	if c == nil {
		return ErrMissing
	}
	// Le disque d'abord : si Windows refuse, la conversation reste visible et l'erreur est
	// dite, au lieu de la voir revenir au prochain démarrage.
	if err := os.RemoveAll(filepath.Join(s.Dir, id)); err != nil {
		return err
	}
	for _, m := range c.Messages {
		for _, n := range m.Images {
			os.Remove(filepath.Join(s.Dir, "images", n))
		}
	}
	delete(s.chats, id)
	return nil
}

// Suspend est appelé à la fermeture de Hub-IA.
func (s *Store) Suspend() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ended = true
	for _, c := range s.chats {
		if n := len(c.Messages); n > 0 && c.Messages[n-1].Active() {
			c.Messages[n-1].Status = Interrupted
			s.save(c)
		}
	}
}

var safeName = regexp.MustCompile(`^[a-z0-9]+\.(?:jpg|png|webp|gif)$`)

// AddImage range une photo ; le nom rendu va dans Message.Images. Elle est écrite à part,
// car la conversation n'existe pas encore pour une première question.
func (s *Store) AddImage(b []byte, ext string) (string, error) {
	name := strings.ToLower(rand.Text()) + "." + ext
	if !safeName.MatchString(name) {
		return "", errors.New("format d'image non géré")
	}
	dir := filepath.Join(s.Dir, "images")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return name, os.WriteFile(filepath.Join(dir, name), b, 0o600)
}

func (s *Store) Image(name string) (string, bool) {
	return filepath.Join(s.Dir, "images", name), safeName.MatchString(name)
}

func (s *Store) save(c *Chat) {
	c.saved = time.Now()
	b, err := json.Marshal(c)
	dir := filepath.Join(s.Dir, c.ID)
	if err == nil {
		err = os.MkdirAll(dir, 0o700)
	}
	p := filepath.Join(dir, "chat.json")
	if err == nil {
		err = os.WriteFile(p+".tmp", b, 0o600)
	}
	if err == nil {
		err = os.Rename(p+".tmp", p)
	}
	if err != nil {
		slog.Error("conversation non enregistrée", "id", c.ID, "err", err)
	}
}

func title(q *Message) string {
	t := strings.Join(strings.Fields(q.Content), " ")
	switch {
	case t != "":
		return clip(t, 60)
	case len(q.Files) > 0:
		return clip(q.Files[0].Name, 60)
	}
	return "Photo"
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return strings.TrimSpace(string(r[:n-1])) + "…"
}
