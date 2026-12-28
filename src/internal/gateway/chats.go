package gateway

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"hub-ia/internal/chat"
	"hub-ia/internal/engine"
	"hub-ia/internal/router"
)

var ok = map[string]bool{"ok": true}

// pageRoutes : ce que la page web utilise, en plus des API publiques.
func (s *Server) pageRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /vs/events", s.events)
	m.HandleFunc("GET /vs/chats", func(w http.ResponseWriter, _ *http.Request) { reply(w, 200, s.Chats.List()) })
	m.HandleFunc("GET /vs/chats/{id}", func(w http.ResponseWriter, r *http.Request) {
		c, _, err := s.Chats.Get(r.PathValue("id"))
		if err != nil {
			s.fail(w, r, 404, err.Error())
			return
		}
		reply(w, 200, c)
	})
	m.HandleFunc("POST /vs/chats/{id}/{action}", s.chatAction)
	m.HandleFunc("POST /vs/send", s.send)
	m.HandleFunc("GET /vs/images/{name}", func(w http.ResponseWriter, r *http.Request) {
		p, valid := s.Chats.Image(r.PathValue("name"))
		if !valid {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
		http.ServeFile(w, r, p)
	})
	m.HandleFunc("GET /vs/hub/search", s.hubSearch)
	m.HandleFunc("GET /vs/hub/suggest", s.hubSuggest)
	m.HandleFunc("GET /vs/hub/repo", s.hubRepo)
	m.HandleFunc("POST /vs/hub/token", s.onlyHere(s.hubToken))
	m.HandleFunc("POST /vs/downloads", s.download)
	m.HandleFunc("POST /vs/downloads/{action}", s.downloadAction)
	m.HandleFunc("POST /vs/locate", s.locate)
	m.HandleFunc("PUT /vs/upload", s.upload)
	m.HandleFunc("POST /vs/models/remove", s.onlyHere(s.removeModel))
	m.HandleFunc("POST /vs/voice/install", s.installVoice)
}

type sendRequest struct {
	Chat    string      `json:"chat"`
	Model   string      `json:"model"`
	Text    string      `json:"text"`
	Images  []string    `json:"images"` // data:image/…;base64,…
	Files   []chat.File `json:"files"`
	Think   bool        `json:"think"`
	Reflect string      `json:"reflect"`
	Length  string      `json:"length"`
	Voice   bool        `json:"voice"`  // la réponse sera écoutée
	Online  bool        `json:"online"` // le modèle peut chercher sur Internet s'il en a besoin
	Agent   bool        `json:"agent"`  // le modèle peut agir sur ce PC si la question le demande
}

func (s *Server) send(w http.ResponseWriter, r *http.Request) {
	var q sendRequest
	err := readJSON(w, r, &q)
	if err == nil {
		err = s.usable(q.Model, len(q.Images) > 0)
	}
	if err == nil && strings.TrimSpace(q.Text) == "" && len(q.Images)+len(q.Files) == 0 {
		err = &httpError{400, "message vide"}
	}
	if err != nil {
		s.failErr(w, r, err)
		return
	}
	if q.Chat != "" { // avant d'écrire les photos sur le disque
		if _, m, found := s.Chats.Last(q.Chat); !found {
			s.fail(w, r, 404, chat.ErrMissing.Error())
			return
		} else if m.Active() {
			s.fail(w, r, 409, chat.ErrBusy.Error())
			return
		}
	}
	msg := &chat.Message{Role: "user", Content: q.Text, Files: q.Files, Think: q.Think, Reflect: q.Reflect, Length: q.Length, Voice: q.Voice, Online: q.Online, Agent: q.Agent}
	for _, img := range q.Images {
		_, data, _ := strings.Cut(img, ";base64,")
		b, err := base64.StdEncoding.DecodeString(data)
		ext := map[string]string{"image/jpeg": "jpg", "image/png": "png", "image/webp": "webp", "image/gif": "gif"}[http.DetectContentType(b)]
		if err != nil || ext == "" {
			s.fail(w, r, 400, "photo illisible : JPEG, PNG, WebP ou GIF attendu")
			return
		}
		name, err := s.Chats.AddImage(b, ext)
		if err != nil {
			s.failErr(w, r, err)
			return
		}
		msg.Images = append(msg.Images, name)
	}
	s.begin(w, r, q.Chat, q.Model, msg, false)
}

// usable vérifie avant d'écrire quoi que ce soit que ce modèle peut répondre.
func (s *Server) usable(model string, images bool) error {
	if _, err := s.spec(model, ""); err != nil {
		return err
	}
	if !images || strings.HasPrefix(model, engine.OllamaPrefix) {
		return nil
	}
	if m := s.Reg.Get(model); m != nil && !m.Vision {
		see := []string{}
		for _, o := range s.Reg.List() {
			if o.Vision && o.Decision.Engine != "" {
				see = append(see, o.ID)
			}
		}
		msg := m.ID + " ne sait pas voir les photos."
		if len(see) > 0 {
			msg += " Choisissez " + strings.Join(see[:min(3, len(see))], ", ") + "."
		} else {
			msg += " Il faut un modèle avec vision : dans la recherche Hugging Face, ils portent la mention « voit les photos »."
		}
		return &httpError{422, msg}
	}
	return nil
}

func (s *Server) begin(w http.ResponseWriter, r *http.Request, id, model string, q *chat.Message, resume bool) {
	// Le contexte de la réponse n'est pas celui de la requête : fermer la page ne l'arrête pas.
	ctx, cancel := context.WithCancel(context.Background())
	if !local(r) {
		if resume && s.acting(id) { // reprendre, ce serait agir sur ce PC
			cancel()
			s.here(w, r)
			return
		}
		ctx = away(ctx)
	}
	id, err := s.Chats.Begin(id, model, q, resume, cancel)
	if err != nil {
		cancel()
		code := 400
		if errors.Is(err, chat.ErrBusy) {
			code = 409
		} else if errors.Is(err, chat.ErrMissing) {
			code = 404
		}
		s.fail(w, r, code, err.Error())
		return
	}
	s.runs.Go(func() {
		defer cancel()
		s.answer(ctx, id, model, resume)
		s.remember(id)
	})
	reply(w, 200, map[string]string{"chat": id})
}

func (s *Server) chatAction(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var q struct {
		Title, Model string
		Favorite     bool
		Archived     bool
	}
	if err := readJSON(w, r, &q); err != nil {
		s.failErr(w, r, err)
		return
	}
	var err error
	switch r.PathValue("action") {
	case "stop":
		s.Chats.Stop(id)
	case "rename":
		err = s.Chats.Rename(id, q.Title)
	case "favorite":
		err = s.Chats.SetFavorite(id, q.Favorite)
	case "archive":
		err = s.Chats.SetArchived(id, q.Archived)
	case "delete": // sans retour possible, et la page n'a pas de mot de passe
		if !s.here(w, r) {
			return
		}
		err = s.Chats.Delete(id)
		s.forget()
	case "approve", "refuse":
		if !s.here(w, r) {
			return
		}
		if c, _, e := s.Chats.Get(id); e == nil {
			model := cmp.Or(q.Model, c.Model)
			ctx, cancel := context.WithCancel(context.Background())
			if _, be := s.Chats.Begin(id, model, nil, true, cancel); be != nil {
				cancel()
				s.failErr(w, r, be)
				return
			}
			s.runs.Go(func() { defer cancel(); s.approve(ctx, id, model, r.PathValue("action") == "approve") })
			reply(w, 200, ok)
			return
		}
	case "retry", "resume", "full":
		if r.PathValue("action") == "full" { // relire les fichiers joints en entier, puis refaire la réponse
			s.Chats.ReadAll(id)
		}
		var c chat.Chat
		if c, _, err = s.Chats.Get(id); err == nil {
			model := cmp.Or(q.Model, c.Model)
			if err = s.usable(model, false); err == nil {
				s.begin(w, r, id, model, nil, r.PathValue("action") == "resume")
				return
			}
		}
	default:
		s.fail(w, r, 404, "action inconnue")
		return
	}
	if errors.Is(err, chat.ErrMissing) {
		s.fail(w, r, 404, err.Error())
		return
	}
	if err != nil {
		s.failErr(w, r, err)
		return
	}
	reply(w, 200, ok)
}

// answer produit une réponse en tâche de fond. Rien ici ne limite sa durée.
func (s *Server) answer(ctx context.Context, id, model string, resume bool) {
	if resume && !isAway(ctx) && s.Agent != nil && acted(s.Chats, id) {
		s.agentAnswer(ctx, id, model, true)
		return
	}
	up := func(f func(*chat.Message)) { s.Chats.Update(id, f) }
	vision := strings.HasPrefix(model, engine.OllamaPrefix)
	if m := s.Reg.Get(model); m != nil {
		vision = m.Vision
	}
	loaded := make(chan struct{})
	go func() { // en file d'attente, puis en chargement
		t := time.NewTicker(300 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-loaded:
				return
			case <-ctx.Done():
				return
			case <-t.C:
				st := s.Engines.State()
				up(func(m *chat.Message) {
					switch {
					case m.Status != chat.Queued && m.Status != chat.Loading:
					case st.Loading != "" && (st.Loading == model || strings.EqualFold(st.Loading, strings.TrimSuffix(model, ":latest"))):
						m.Status = chat.Loading
						if x := s.Reg.Get(model); x != nil {
							m.Slow = x.Decision.Warning
						}
					default:
						m.Status = chat.Queued
					}
				})
			}
		}
	}()

	started := func(*engine.Proc) {
		select {
		case <-loaded:
		default:
			close(loaded)
		}
		up(func(m *chat.Message) { m.Status, m.Progress = chat.Reading, 0 })
	}
	reading := func(p float64) { up(func(m *chat.Message) { m.Progress = p }) }
	if !resume && s.research(ctx, id, model, func(c *call) (*result, error) {
		c.loaded, c.progress = started, reading
		return c.run(ctx, func(delta) {})
	}, up) {
		s.agentAnswer(ctx, id, model, false)
		select {
		case <-loaded:
		default:
			close(loaded)
		}
		return
	}

	v := view{keep: 1 << 30, room: fileRoom, vision: vision, resume: resume, model: strings.TrimPrefix(model, engine.OllamaPrefix)}
	speed, window := 0.0, uint64(0)
	if m := s.Reg.Get(model); m != nil {
		window = m.Context
		if speed = m.Decision.Measured; speed == 0 {
			speed = m.Decision.High
		}
		if speed < 8 {
			v.room = slowRoom
		}
	}
	if window == 0 {
		window = 4096
	}
	grow := func() bool { // plus de place vaut toujours mieux que d'en lire moins
		n := s.Reg.Grow(model)
		if n > window {
			up(func(m *chat.Message) { m.Status = chat.Condensing })
			window = n
			return true
		}
		return false
	}
	shrink := func(c chat.Chat) { // environ un tiers pour les derniers échanges, un quart pour les passages anciens, autant au plus pour la synthèse
		v.drop = older(c.Messages, v.drop, v.room, int(window))
		v.past = int(window) / 2
	}
	switched := false
	if c, _, e := s.Chats.Get(id); e == nil {
		n := len(c.Messages)
		// Un autre modèle a sa propre mémoire : ce que l'ancien ne relisait plus peut y tenir.
		switched = n >= 4 && c.Messages[n-3].Model != "" && c.Messages[n-3].Model != model
		if v.drop = min(c.Covered, n-2) / 2 * 2; switched {
			v.drop = 0
		}
		if v.drop > 0 {
			v.past = int(window) / 2
		}
		if !resume && n >= 4 {
			// Plus assez de place pour une vraie réponse : mieux vaut s'en occuper avant qu'être coupé au milieu.
			need := uint64(expected(c.Messages, v.room, switched))
			for need*100 > window*75 && grow() {
			}
			if need*100 > window*75 {
				shrink(c)
			}
		}
	}
	var res *result
	var err error
	for {
		c, _, e := s.Chats.Get(id)
		if e != nil {
			return
		}
		if v.drop > c.Synthed && !v.plain && !resume {
			// Trop lent, une synthèse ferait attendre des minutes : les passages d'origine suffisent.
			v.plain = speed > 0 && speed < 3
			if !v.plain {
				up(func(m *chat.Message) { m.Status = chat.Synthesizing })
				if e := s.synthesize(ctx, id, model, v.drop, window); e != nil {
					slog.Warn("synthèse impossible, passages d'origine seulement", "err", e)
					v.plain = true
				}
				if ctx.Err() != nil {
					err = ctx.Err()
					break
				}
				continue
			}
		}
		v.synthesis = c.Synthesis
		msgs, got := s.prompt(c.Messages, v)
		if !resume {
			up(func(m *chat.Message) { m.Strays = strays(c.Messages) })
		}
		first := time.Time{}
		n, seen, loop := 0, 0, false
		once, stop := context.WithCancel(ctx)
		run := &call{s: s, name: model, body: map[string]any{"messages": msgs,
			"chat_template_kwargs": map[string]any{"enable_thinking": thinks(question(c.Messages), speed)}}}
		run.loaded, run.progress = func(p *engine.Proc) { started(p); s.served(id, model, p) }, reading
		res, err = run.run(once, func(d delta) {
			n++
			now := time.Now()
			if first.IsZero() {
				first = now
			}
			up(func(m *chat.Message) {
				status := chat.Writing // réponse en cours
				if m.Content == "" && d.content == "" {
					status = chat.Thinking // seulement des jetons de raisonnement : phase réflexion
				}
				m.Status, m.Parts, m.FileRead, m.Older, m.OlderRead = status, got.cut, percent(got.file, got.files), v.drop, percent(got.past, got.pasts)
				m.Synth = got.synth
				m.Content += d.content
				m.Thinking += d.thinking
				m.Tokens++
				if seen++; seen%64 == 0 && !loop { // en boucle, le modèle ne s'arrêterait qu'une fois sa mémoire pleine
					if at := looping(m.Content); at >= 0 {
						m.Content, m.Looped, loop = m.Content[:at], true, true
					} else if m.Content == "" && looping(m.Thinking) >= 0 {
						m.Looped, loop = true, true
					}
				}
				if t := now.Sub(first).Seconds(); t > 0.5 {
					m.Speed = float64(n-1) / t
				}
			})
			if loop {
				stop()
			}
		})
		stop()
		if loop {
			err = nil
			break
		}
		var he *httpError
		if errors.As(err, &he) && he.code == 400 && strings.Contains(strings.ToLower(he.msg), "context") && n == 0 {
			// Plus long que le contexte. Dans l'ordre : agrandir, ne garder que les passages utiles
			// des plus anciens messages, puis des fichiers. La question reste toujours entière.
			if grow() {
				continue
			}
			last := len(c.Messages) - 2
			if was := v.drop; was < last {
				if shrink(c); v.drop == was {
					v.drop += 2
				}
				continue
			}
			if v.past > 400 {
				v.past = v.past * 2 / 3
				continue
			}
			if got.files > 0 && v.room > 1000 {
				v.room, v.tight = min(v.room, int(window)*2)*2/3, true
				continue
			}
			if own := len(c.Messages[len(c.Messages)-1].Content); resume && min(own, v.keep) > 2000 {
				v.keep = min(own, v.keep) / 2
				continue
			}
		}
		break
	}
	select {
	case <-loaded:
	default:
		close(loaded)
	}
	if res != nil && res.model != "" {
		slog.Info("réponse finie", "conversation", id, "demandé", model, "déclaré par le moteur", res.model, "tokens", res.tokens, "fin", res.reason)
	}
	if err == nil && (v.drop > 0 || switched) {
		s.Chats.Cover(id, v.drop) // mêmes derniers messages au tour suivant : ils ne seront pas relus
	}
	up(func(m *chat.Message) {
		switch {
		case ctx.Err() != nil:
			m.Status = chat.Stopped
		case m.Looped:
			m.Status = chat.Done
		case err != nil:
			m.Status, m.Error = chat.Failed, err.Error()
		case res.reason == "length":
			m.Status = chat.Full
		default:
			m.Status = chat.Done
		}
		if err == nil && res != nil {
			if res.tokens > 0 && !resume {
				m.Tokens = res.tokens
			}
			m.Used = res.prompt + res.tokens
			if v := res.speed(); v > 0 {
				m.Speed = v
			}
		}
	})
}

// served inscrit sur la réponse le modèle du moteur qui l'écrit, et non celui qui était demandé.
func (s *Server) served(id, asked string, p *engine.Proc) {
	s.Chats.Update(id, func(m *chat.Message) { m.Model, m.Engine = p.ModelID, p.Engine })
	slog.Info("réponse", "conversation", id, "demandé", asked, "servi par", p.ModelID, "moteur", p.Engine, "réglage", p.Profile)
}

// expected estime les tokens que prendra la prochaine demande, à trois octets par token.
// Après un changement de modèle, le compte de l'ancien ne vaut plus : tout est réestimé.
func expected(ms []chat.Message, room int, switched bool) int {
	n := len(ms)
	size := func(m chat.Message) (b int) {
		b = len(m.Content)
		for _, f := range m.Files {
			b += min(len(f.Text), room)
		}
		for _, f := range m.Sources {
			b += len(f.Text)
		}
		return
	}
	bytes := size(ms[n-2]) + size(ms[n-1])
	if !switched && ms[n-3].Used > 0 {
		return ms[n-3].Used + bytes/3
	}
	for _, m := range ms[:n-2] {
		bytes += size(m)
	}
	return bytes / 3
}

// question rend le dernier message de la personne.
func question(ms []chat.Message) *chat.Message {
	for i := range slices.Backward(ms) {
		if ms[i].Role == "user" {
			return &ms[i]
		}
	}
	return nil
}

// view : ce que le modèle lira d'une conversation.
type view struct {
	drop      int // anciens messages dont il ne relit que des passages
	past      int // octets pour ces passages
	keep      int // octets du début de réponse redonnés au modèle quand on poursuit
	room      int // octets d'un fichier lus sans trier
	tight     bool
	plain     bool // pas de synthèse
	synthesis string
	vision    bool
	resume    bool
	model     string // son nom, pour qu'il ne se prenne pas pour celui qui répondait avant
}

// share : octets lus et octets en tout, pour les fichiers et pour les anciens messages.
type share struct {
	file, files, past, pasts int
	cut                      bool
	synth                    int // part de la synthèse lue, en pour cent
}

// percent n'annonce jamais 100 % s'il manque quelque chose, ni 0 % si une partie a été lue.
func percent(part, all int) int {
	if all == 0 || part >= all {
		return 100
	}
	return min(99, max(part*100/all, min(part, 1)))
}

// prompt traduit la conversation et dit quelle part en est lue.
func (s *Server) prompt(ms []chat.Message, v view) (out []any, got share) {
	last := len(ms) - 1
	ask, before := "", ""
	if q := question(ms); q != nil {
		if t := s.opening(q.Length); t != "" {
			if v.model != "" {
				t += "\n\nTu es le modèle « " + v.model + " ». Ne le dis que si on te demande quel modèle répond ; les réponses précédentes peuvent venir d'un autre modèle."
			}
			out = append(out, map[string]any{"role": "system", "content": t})
		}
		ask = q.Content
	}
	given := map[string]string{} // fichier déjà donné plus haut
	drop := min(v.drop, max(last-1, 0))
	if drop > 0 {
		// La question précédente aide à comprendre « et pour lui ? ».
		about := ask
		if last >= 3 {
			about += " " + ms[last-3].Content
		}
		var text string
		text, got.past, got.pasts = recall(ms[:drop], about, v.past)
		if v.synthesis != "" {
			// Au-delà de la place prévue, les lignes les plus utiles à la question.
			short := passages(v.synthesis, about, max(v.past*3/2, 400))
			got.synth = percent(len(short), len(v.synthesis))
			before = "[Synthèse du début de cette conversation]\n" + short + "\n\n"
		}
		if text != "" {
			before += "[Passages d'origine de ce début, mot pour mot ; ils font foi en cas de doute. […] : partie non relue. Si l'information demandée n'est nulle part, dis-le et demande-la, sans deviner.]\n" + text + "\n[Fin des passages.]\n\n"
		}
	}
	for i, m := range ms[:last] {
		if i < drop || m.Role == "assistant" && m.Content == "" {
			continue
		}
		text := m.Content
		for _, f := range m.Files {
			if given[f.Name] == f.Text {
				text += fmt.Sprintf("\n\n[Fichier « %s », déjà donné plus haut.]", f.Name)
				continue
			}
			body, cut := reads(f.Text, m.Content, v.room, m.Full && !v.tight)
			if v.tight && len(body) > v.room {
				body, cut = passages(f.Text, m.Content, v.room), true
			}
			if i < last-1 && cut {
				// La question d'aujourd'hui peut porter sur une autre partie du fichier.
				if more, part := reads(f.Text, ask, v.room, false); !part && !v.tight {
					body, cut = more, false
				} else if more = passages(f.Text, ask, v.room/2); more != "" {
					before += fmt.Sprintf("[Autres passages du fichier « %s », utiles à cette question]\n```\n%s\n```\n\n", f.Name, more)
				}
			}
			got.files += len(f.Text)
			got.file += min(len(body), len(f.Text))
			if !cut {
				given[f.Name] = f.Text
				text += fmt.Sprintf("\n\nFichier « %s » :\n```\n%s\n```", f.Name, body)
				continue
			}
			got.cut = true
			text += fmt.Sprintf("\n\nFichier « %s », passages utiles seulement ([…] : partie non lue ; dis-le si elle manque pour répondre) :\n```\n%s\n```", f.Name, body)
		}
		if i == last-1 && before != "" {
			text = before + "Question : " + text
		}
		if m.Role == "user" {
			text += findings(ms[i+1]) + wish(&ms[i])
		}
		if len(m.Images) == 0 {
			out = append(out, map[string]any{"role": m.Role, "content": text})
			continue
		}
		if !v.vision { // photo d'un échange précédent avec un autre modèle
			out = append(out, map[string]any{"role": m.Role, "content": text + "\n[photo que ce modèle ne peut pas voir]"})
			continue
		}
		parts := []any{}
		for _, n := range m.Images {
			p, _ := s.Chats.Image(n)
			b, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:" + http.DetectContentType(b) + ";base64," + base64.StdEncoding.EncodeToString(b)}})
		}
		out = append(out, map[string]any{"role": m.Role, "content": append(parts, map[string]any{"type": "text", "text": text})})
	}
	if own := ms[last].Content; v.resume && own != "" {
		if len(own) > v.keep {
			own = "[…] " + strings.ToValidUTF8(own[len(own)-v.keep:], "")
		}
		out = append(out, map[string]any{"role": "assistant", "content": own},
			map[string]any{"role": "user", "content": "Continue ta réponse exactement où elle s'est arrêtée, sans rien répéter ni commenter."})
	}
	return out, got
}

// Close range les réponses en cours, puis arrête les moteurs.
func (s *Server) Close() {
	s.Chats.Suspend()
	s.tune.stop()
	for _, c := range s.Chats.List() {
		s.Chats.Stop(c.ID)
	}
	s.Voice.Unload()
	s.Speech.Unload()
	s.Side.Unload()
	s.Engines.Unload()
}

// events pousse vers la page l'état général (toutes les 400 ms s'il a changé) et le texte
// de la conversation affichée (toutes les 50 ms). La page ne demande jamais rien en boucle.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("chat")
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	flush := http.NewResponseController(w).Flush
	send := func(kind string, v any) bool {
		b, _ := json.Marshal(v)
		_, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, b)
		return err == nil && flush() == nil
	}
	s.probe.watch(1)
	defer s.probe.watch(-1)
	here := local(r) // la page grise ce qui ne se fait que sur place
	var states = map[string]string{}
	changed := func(kind string, v any) bool {
		b, _ := json.Marshal(v)
		if states[kind] == string(b) {
			return true
		}
		states[kind] = string(b)
		return send(kind, json.RawMessage(b))
	}
	version, content, thinking, meta := -2, 0, 0, chat.Message{}
	t := time.NewTicker(50 * time.Millisecond)
	defer t.Stop()
	for i := 0; ; i++ {
		if i%8 == 0 {
			st := s.state()
			st["here"] = here
			if !changed("state", st) || !changed("live", s.live()) || !changed("chats", s.Chats.List()) {
				return
			}
		}
		if i%300 == 299 { // 15 s
			if _, err := fmt.Fprint(w, ": ici\n\n"); err != nil || flush() != nil {
				return
			}
		}
		if id != "" {
			v, m, found := s.Chats.Last(id)
			switch {
			case v != version || len(m.Content) < content || len(m.Thinking) < thinking:
				c, v2, err := s.Chats.Get(id)
				if version = v2; !found || err != nil {
					version = v
					send("gone", ok)
					break
				}
				if !send("chat", c) {
					return
				}
				content, thinking, meta = 0, 0, chat.Message{}
				if n := len(c.Messages); n > 0 {
					meta = c.Messages[n-1]
					content, thinking = len(meta.Content), len(meta.Thinking)
				}
				meta.Content, meta.Thinking = "", ""
			default:
				d := m
				d.Content, d.Thinking = m.Content[content:], m.Thinking[thinking:]
				bare := m
				bare.Content, bare.Thinking, bare.Images, bare.Files = "", "", nil, nil
				d.Images, d.Files = nil, nil
				if len(d.Sources) == len(meta.Sources) {
					d.Sources = nil // la page les a déjà
				}
				if d.Content != "" || d.Thinking != "" || same(bare) != same(meta) {
					if !send("delta", d) {
						return
					}
					content, thinking = len(m.Content), len(m.Thinking)
					meta = bare
				}
			}
		}
		select {
		case <-r.Context().Done():
			return
		case <-t.C:
		}
	}
}

func same(m chat.Message) string {
	m.Content, m.Thinking, m.Images, m.Files = "", "", nil, nil
	n := len(m.Sources) // elles arrivent toutes d'un coup
	m.Sources = nil
	return fmt.Sprintf("%d %+v", n, m)
}

func (s *Server) state() map[string]any {
	lib := []map[string]any{}
	for _, m := range s.library() {
		lib = append(lib, map[string]any{"id": engine.OllamaPrefix + m.Name, "size": m.Size})
	}
	engines := map[string]string{router.LlamaCpp: s.Cfg.LlamaServer, router.Colibri: "", router.Ollama: cmp.Or(s.Cfg.OllamaURL, s.Cfg.OllamaExe)}
	if s.Reg.Tool != nil {
		engines[router.Colibri] = s.Reg.Tool.Dir
	}
	for _, e := range s.Cfg.Extra {
		engines[e.Name] = e.Command[0]
	}
	mach := s.Reg.Machine()
	mach.RAMAvail, mach.DiskFree = 0, mach.DiskFree/1e9*1e9
	models := []map[string]any{}
	for _, m := range s.Reg.List() {
		b, _ := json.Marshal(m)
		var o map[string]any
		json.Unmarshal(b, &o)
		o["speeds"] = s.Reg.Speeds(m.ID)
		o["untested"], o["levels"], o["exam"] = s.untested(m), s.levels(m), s.exam(m.ID)
		o["traits"] = traits(m)
		models = append(models, o)
	}
	return map[string]any{"version": s.Version, "models_dir": s.Reg.Dir, "models": models, "old_models_dir": strings.Join(s.Cfg.OldModels, " ; "), "scan_pc": s.Cfg.ScanPC, "lan": s.LAN, "journal": s.Journal, "copying": s.Reg.Copying(), "ollama": lib,
		"machine": mach, "engines": engines, "colibri_error": s.Reg.ToolErr, "voice": s.voiceState(), "speech": s.speechState(), "web_search": s.Cfg.WebSearch, "hf_token": s.Hub.HasToken(), "prefs": s.prefs(), "auto_tune": s.Cfg.AutoTune, "auto_engine": s.Cfg.AutoEngine, "several": mach.Several()}
}

// live est ce qui bouge sans cesse ; séparé, il n'oblige pas à redessiner les listes.
func (s *Server) live() map[string]any {
	st := s.Engines.State()
	st.Expires = time.Time{}
	free, gpu, cards := s.probe.last()
	return map[string]any{"running": st, "tune": s.tune.state(), "downloads": s.Down.List(), "ram_free": free, "vram_free": gpu, "cards": cards, "pack": s.Pack.State(), "update": s.Update.State(), "search": s.Reg.SearchState(), "compress": s.Squeeze.State(), "exam": s.exams.state()}
}

// acted dit si la réponse en cours a déjà commencé à agir : la poursuivre revient à l'agent.
func acted(store *chat.Store, id string) bool {
	c, _, err := store.Get(id)
	return err == nil && len(c.Messages) > 0 && c.Messages[len(c.Messages)-1].Agent
}
