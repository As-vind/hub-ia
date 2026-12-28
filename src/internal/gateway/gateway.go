// Package gateway expose un seul port : API OpenAI, Anthropic et Ollama, plus la
// page web. Le champ « model » de la requête décide du moteur à démarrer.
package gateway

import (
	"bytes"
	"cmp"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"hub-ia/internal/agent"
	"hub-ia/internal/chat"
	"hub-ia/internal/config"
	"hub-ia/internal/engine"
	"hub-ia/internal/hub"
	"hub-ia/internal/hw"
	"hub-ia/internal/pack"
	"hub-ia/internal/registry"
	"hub-ia/internal/router"
	"hub-ia/internal/savoir"
	"hub-ia/internal/squeeze"
	"hub-ia/internal/update"
	"hub-ia/internal/web"
)

//go:embed ui
var ui embed.FS

const maxBody = 256 << 20 // images en base64 comprises

type Server struct {
	Update  *update.Updater
	Squeeze *squeeze.Squeezer
	exams   exams
	Quit    func()      // arrêt propre du programme
	Closing atomic.Bool // arrêt en cours
	Journal string      // fichier du journal ; vide : il s'affiche dans la console
	copies  sync.Map    // copies en cours vers le dossier des modèles
	Cfg     *config.Config
	Reg     *registry.Registry
	Engines *engine.Manager
	Version string
	Chats   *chat.Store
	Hub     *hub.Client
	Web     *web.Client
	Down    *hub.Downloads
	Pack    *pack.Installer // moteurs CUDA, ajoutés quand une carte NVIDIA est là
	Speech  *engine.Manager // lecture à voix haute, à côté elle aussi
	Voice   *engine.Manager // whisper.cpp : à côté du modèle actif, jamais à sa place
	LAN     string          // adresse pour les autres appareils ; vide : ce PC seulement
	Agent   *agent.Agent    // mode agent : commandes, réseau, serveurs
	Savoir  *savoir.Store   // base de connaissances locale, séparée des conversations
	Side    *engine.Manager // petits modèles d'embeddings, qu'une application alterne avec le principal

	http   *http.Client // vers les moteurs : jamais de proxy, pas de délai global
	runs   sync.WaitGroup
	tune   tuner
	probe  sampler
	small  sync.Mutex // installation de la voix
	agents agentState
}

func (s *Server) Handler() http.Handler {
	s.http = &http.Client{Transport: &http.Transport{Proxy: nil}}
	s.tune.init()
	m := http.NewServeMux()
	m.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.Header.Get("Accept"), "text/html") {
			// Ni script ni requête vers l'extérieur : même un texte piégé ne peut rien envoyer.
			w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: blob:; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'")
			w.Header().Set("Cache-Control", "no-cache")
			http.ServeFileFS(w, r, ui, "ui/index.html")
			return
		}
		io.WriteString(w, "Ollama is running") // des clients Ollama testent cette phrase
	})
	m.HandleFunc("GET /ui/{file}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFileFS(w, r, ui, "ui/"+r.PathValue("file"))
	})
	m.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	m.HandleFunc("HEAD /{$}", func(http.ResponseWriter, *http.Request) {})

	for _, p := range []string{"chat/completions", "completions", "messages", "messages/count_tokens", "embeddings", "responses"} {
		m.HandleFunc("POST /v1/"+p, s.proxy)
	}
	m.HandleFunc("GET /v1/models", s.openaiModels)
	m.HandleFunc("POST /v1/audio/transcriptions", s.transcribe)
	m.HandleFunc("POST /v1/audio/speech", s.speech)

	m.HandleFunc("GET /api/version", func(w http.ResponseWriter, _ *http.Request) { reply(w, 200, map[string]string{"version": s.Version}) })
	m.HandleFunc("GET /api/tags", s.tags)
	m.HandleFunc("GET /api/ps", s.ps)
	m.HandleFunc("POST /api/show", s.show)
	m.HandleFunc("POST /api/chat", s.chat)
	m.HandleFunc("POST /api/generate", s.generate)
	m.HandleFunc("POST /api/embed", s.embed)
	m.HandleFunc("POST /api/embeddings", s.embed) // ancienne forme, encore très utilisée

	m.HandleFunc("GET /vs/state", func(w http.ResponseWriter, _ *http.Request) {
		o := s.state()
		maps.Copy(o, s.live())
		reply(w, 200, o)
	})
	m.HandleFunc("POST /vs/load", s.load)
	m.HandleFunc("POST /vs/unload", func(w http.ResponseWriter, _ *http.Request) { s.Engines.Unload(); reply(w, 200, s.Engines.State()) })
	m.HandleFunc("POST /vs/rescan", func(w http.ResponseWriter, _ *http.Request) {
		s.Reg.Rescan()
		reply(w, 202, map[string]bool{"ok": true})
	})
	m.HandleFunc("POST /vs/folder", func(w http.ResponseWriter, r *http.Request) {
		if !s.here(w, r) { // une fenêtre s'ouvre sur ce PC
			return
		}
		if err := hw.OpenFolder(s.Cfg.ModelsDir); err != nil {
			s.fail(w, r, 500, "impossible d'ouvrir le dossier : "+err.Error())
			return
		}
		reply(w, 200, ok)
	})
	m.HandleFunc("GET /vs/ping", func(w http.ResponseWriter, _ *http.Request) {
		v := map[string]string{"hub-ia": s.Version}
		if s.Closing.Load() {
			v[update.Closing] = "1"
		}
		reply(w, 200, v)
	})
	m.HandleFunc("POST /vs/journal", s.onlyHere(func(w http.ResponseWriter, r *http.Request) { // s'ouvre dans le Bloc-notes de ce PC
		if s.Journal == "" {
			s.fail(w, r, 404, "le journal s'affiche dans la console de Hub-IA")
			return
		}
		if err := hw.OpenFolder(s.Journal); err != nil {
			s.fail(w, r, 500, "impossible d'ouvrir le journal : "+err.Error())
			return
		}
		reply(w, 200, ok)
	}))
	m.HandleFunc("POST /vs/quit", func(w http.ResponseWriter, r *http.Request) {
		if s.here(w, r) {
			reply(w, 202, ok)
			go s.Quit()
		}
	})
	m.HandleFunc("POST /vs/search", func(w http.ResponseWriter, r *http.Request) {
		if err := s.Reg.Look(r.URL.Query().Get("all") != ""); err != nil {
			s.fail(w, r, 500, err.Error())
			return
		}
		reply(w, 202, ok)
	})
	m.HandleFunc("POST /vs/update/check", func(w http.ResponseWriter, r *http.Request) {
		s.Update.Check(r.Context()) // l'erreur est dans l'état, que la page affiche
		reply(w, 200, s.Update.State())
	})
	m.HandleFunc("POST /vs/update/apply", func(w http.ResponseWriter, r *http.Request) {
		if !s.here(w, r) {
			return
		}
		if st := s.Engines.State(); st.Active > 0 || st.Loading != "" {
			s.fail(w, r, 409, "un modèle travaille : attendez la fin de sa réponse, ou arrêtez-la")
			return
		}
		if err := s.Update.Apply(); err != nil {
			s.fail(w, r, 409, err.Error())
			return
		}
		reply(w, 202, ok)
	})
	m.HandleFunc("POST /vs/prefs", s.setPrefs)
	m.HandleFunc("POST /vs/bench", s.bench)
	m.HandleFunc("POST /vs/pack", func(w http.ResponseWriter, _ *http.Request) {
		s.Pack.Start(context.Background(), s.Reg.Machine().GPUs)
		reply(w, 202, s.Pack.State())
	})
	m.HandleFunc("POST /vs/pack/stop", func(w http.ResponseWriter, _ *http.Request) { s.Pack.Stop(); reply(w, 200, ok) })
	m.HandleFunc("POST /vs/bench/stop", func(w http.ResponseWriter, _ *http.Request) { s.tune.stop(); reply(w, 200, ok) })
	s.pageRoutes(m)
	s.agentRoutes(m)
	s.savoirRoutes(m)
	s.improveRoutes(m)
	m.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		s.fail(w, r, 501, r.Method+" "+r.URL.Path+" n'est pas géré par cette version de Hub-IA")
	})
	return near(guard(m))
}

// here : ce qui touche au programme lui-même ne se demande que depuis ce PC.
func (s *Server) here(w http.ResponseWriter, r *http.Request) bool {
	if !local(r) {
		s.fail(w, r, 403, "possible seulement depuis le PC où tourne Hub-IA")
		return false
	}
	return true
}

// guard bloque les pages web étrangères : sans lui, n'importe quel site ouvert dans
// le navigateur pourrait piloter les modèles (requête directe ou DNS rebinding).
func guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if host != "localhost" && net.ParseIP(strings.Trim(host, "[]")) == nil {
			http.Error(w, "hôte refusé", http.StatusForbidden)
			return
		}
		if o := r.Header.Get("Origin"); o != "" {
			if !localOrigin(o, r.Host) {
				http.Error(w, "origine refusée", http.StatusForbidden)
				return
			}
			w.Header().Set("Access-Control-Allow-Origin", o)
			w.Header().Set("Vary", "Origin")
			if r.Method == "OPTIONS" {
				w.Header().Set("Access-Control-Allow-Headers", cmp.Or(r.Header.Get("Access-Control-Request-Headers"), "*"))
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, HEAD, OPTIONS")
				w.WriteHeader(204)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func localOrigin(o, self string) bool {
	u, err := url.Parse(o)
	if err != nil {
		return false
	}
	switch u.Scheme {
	case "app", "file", "tauri", "vscode-webview":
		return true // applications de bureau, comme Ollama
	}
	ip := net.ParseIP(u.Hostname())
	return u.Host == self || u.Hostname() == "localhost" || ip != nil && ip.IsLoopback()
}

func reply(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

// fail répond dans la forme d'erreur de l'API appelée.
func (s *Server) fail(w http.ResponseWriter, r *http.Request, code int, msg string) {
	switch {
	case strings.HasPrefix(r.URL.Path, "/v1/messages"):
		kind := "api_error"
		if code < 500 {
			kind = map[int]string{404: "not_found_error"}[code]
			kind = cmp.Or(kind, "invalid_request_error")
		}
		reply(w, code, map[string]any{"type": "error", "error": map[string]any{"type": kind, "message": msg}})
	case strings.HasPrefix(r.URL.Path, "/v1/"):
		kind := "server_error"
		if code < 500 {
			kind = "invalid_request_error"
		}
		reply(w, code, map[string]any{"error": map[string]any{"message": msg, "type": kind, "code": code}})
	default:
		reply(w, code, map[string]string{"error": msg})
	}
}

type httpError struct {
	code int
	msg  string
}

func (e *httpError) Error() string { return e.msg }

// spec trouve le modèle demandé et la commande qui le sert. forced impose un moteur.
func (s *Server) spec(name, forced string) (engine.Spec, error) {
	if n, ok := strings.CutPrefix(name, engine.OllamaPrefix); ok {
		sp, err := engine.OllamaSpec(s.Cfg, n)
		if err != nil {
			return sp, &httpError{503, err.Error()}
		}
		return sp, nil
	}
	m := s.Reg.Get(name)
	if m == nil && s.inLibrary(name) { // nom qu'une application utilisait déjà avec Ollama
		return s.spec(engine.OllamaPrefix+strings.TrimSuffix(name, ":latest"), "")
	}
	if m == nil {
		return engine.Spec{}, &httpError{404, fmt.Sprintf("modèle « %s » introuvable dans %s", name, s.Reg.Dir)}
	}
	if m.Error != "" {
		return engine.Spec{}, &httpError{422, m.ID + " est illisible : " + m.Error}
	}
	if forced != "" && forced != m.Decision.Engine {
		c, err := s.Reg.With(m, forced, "")
		if err != nil {
			return engine.Spec{}, &httpError{422, err.Error()}
		}
		m = c
	}
	if m.Decision.Engine == "" {
		return engine.Spec{}, &httpError{422, m.ID + " : " + m.Decision.Reason}
	}
	sp, err := engine.Build(s.Cfg, m, s.Reg.Machine())
	if err != nil {
		return sp, &httpError{422, err.Error()}
	}
	return sp, nil
}

var imagePart = regexp.MustCompile(`"type"\s*:\s*"image(_url)?"`)

// eyes : colibrì lit rarement la tour de vision d'un GGUF (mmproj). Une demande avec photo
// passe alors par llama.cpp, qui la lit toujours ; les demandes de texte restent à colibrì.
func (s *Server) eyes(name string, body any) string {
	m := s.Reg.Get(name)
	if m == nil || m.MMProj == "" || m.Decision.Engine != router.Colibri || s.Reg.LlamaWhy(m.Arch) != "" {
		return ""
	}
	if b, _ := json.Marshal(body); !imagePart.Match(b) {
		return ""
	}
	return router.LlamaCpp
}

func (s *Server) acquire(ctx context.Context, name, forced string) (*engine.Proc, func(*time.Duration), error) {
	if m := s.Reg.Get(name); m != nil && !s.Engines.Serves(m.ID) {
		s.Reg.Reassess(m.ID) // il va être chargé : la décision suit la RAM libre du moment
	}
	sp, err := s.spec(name, forced)
	if err != nil {
		return nil, nil, err
	}
	s.tune.yield() // une vraie demande passe avant un essai de réglage
	on := s.Engines
	if sp.Side {
		on = s.Side
	}
	p, release, err := on.Acquire(ctx, sp)
	var le *engine.LoadError
	if errors.As(err, &le) && forced == "" && s.noKV8(name, sp) {
		return s.acquire(ctx, name, forced)
	}
	if errors.As(err, &le) && sp.Profile != "" && sp.Profile != router.ProfileFit && forced == "" {
		// Ce réglage ne démarre pas sur cette machine : on le note et on passe au suivant.
		slog.Warn("réglage écarté", "modèle", sp.ModelID, "réglage", sp.Profile, "err", err)
		s.Reg.Measured(s.Reg.Get(name), router.Key(sp.Engine, sp.Profile), -1, false)
		return s.acquire(ctx, name, forced)
	}
	return p, release, err
}

// noKV8 : ce modèle vient d'échouer avec un contexte compressé. Peu de modèles le refusent, et
// c'est moins grave que d'écarter tout un réglage : on le note, et on réessaie sans.
func (s *Server) noKV8(name string, sp engine.Spec) bool {
	if !slices.Contains(sp.Cmd, "--cache-type-k") {
		return false
	}
	slog.Warn("contexte compressé écarté", "modèle", sp.ModelID)
	s.Reg.Measured(s.Reg.Get(name), router.KV8, -1, false)
	return true
}

func (s *Server) failErr(w http.ResponseWriter, r *http.Request, err error) {
	var he *httpError
	if errors.As(err, &he) {
		s.fail(w, r, he.code, he.msg)
		return
	}
	slog.Error("moteur indisponible", "err", err)
	s.fail(w, r, 503, err.Error())
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) error {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		return &httpError{413, "requête trop grosse ou interrompue"}
	}
	if err := json.Unmarshal(b, v); err != nil {
		return &httpError{400, "JSON invalide : " + err.Error()}
	}
	return nil
}

// proxy transmet les API que les moteurs parlent déjà ; seul « model » est réécrit.
func (s *Server) proxy(w http.ResponseWriter, r *http.Request) {
	var body map[string]json.RawMessage
	if err := readJSON(w, r, &body); err != nil {
		s.failErr(w, r, err)
		return
	}
	var name string
	json.Unmarshal(body["model"], &name)
	if name == "" {
		s.fail(w, r, 400, "champ « model » manquant")
		return
	}
	var stream bool
	json.Unmarshal(body["stream"], &stream)
	if stream {
		s.patient(w, r, name, body)
		return
	}
	p, release, err := s.acquire(r.Context(), name, s.eyes(name, body))
	if err != nil {
		s.failErr(w, r, err)
		return
	}
	defer release(nil)
	body["model"], _ = json.Marshal(p.Upstream)
	s.forward(w, r, p, body)
}

const patience = 10 * time.Second

// patient sert une réponse en flux. Tant que le modèle attend son tour, se charge ou
// lit la question, un commentaire SSE part toutes les 10 s : l'application cliente voit
// une connexion vivante et n'abandonne pas une réponse lente.
func (s *Server) patient(w http.ResponseWriter, r *http.Request, name string, body map[string]json.RawMessage) {
	type opened struct {
		p       *engine.Proc
		release func(*time.Duration)
		res     *http.Response
		err     error
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	got := make(chan opened, 1)
	go func() {
		p, release, err := s.acquire(ctx, name, s.eyes(name, body))
		if err != nil {
			got <- opened{err: err}
			return
		}
		body["model"], _ = json.Marshal(p.Upstream)
		b, _ := json.Marshal(body)
		q, _ := http.NewRequestWithContext(ctx, "POST", p.URL+r.URL.Path, bytes.NewReader(b))
		for _, h := range []string{"Content-Type", "Accept", "Anthropic-Version", "Anthropic-Beta"} {
			if v := r.Header.Get(h); v != "" {
				q.Header.Set(h, v)
			}
		}
		authorize(q, p)
		res, err := s.http.Do(q)
		got <- opened{p, release, res, err}
	}()
	flush := http.NewResponseController(w).Flush
	started := false
	start := func() {
		if !started {
			started = true
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-cache")
			w.WriteHeader(200)
		}
	}
	beat := time.NewTicker(patience)
	defer beat.Stop()
	var o opened
	for wait := true; wait; {
		select {
		case o = <-got:
			wait = false
		case <-beat.C:
			start()
			io.WriteString(w, ": patience, le modèle travaille\n\n")
			flush()
		}
	}
	if o.release != nil {
		defer o.release(nil)
	}
	fail := func(code int, msg string) {
		if !started {
			s.fail(w, r, code, msg)
			return
		}
		b, _ := json.Marshal(map[string]any{"type": "error", "error": map[string]any{"type": "api_error", "message": msg}})
		if strings.HasPrefix(r.URL.Path, "/v1/messages") {
			io.WriteString(w, "event: error\n")
		}
		fmt.Fprintf(w, "data: %s\n\n", b)
	}
	if o.err != nil {
		if r.Context().Err() != nil {
			return
		}
		var he *httpError
		if errors.As(o.err, &he) {
			fail(he.code, he.msg)
			return
		}
		slog.Error("moteur indisponible", "err", o.err)
		fail(503, o.err.Error())
		return
	}
	defer o.res.Body.Close()
	if o.res.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(o.res.Body, 64<<10))
		if !started {
			w.Header().Set("Content-Type", o.res.Header.Get("Content-Type"))
			w.WriteHeader(o.res.StatusCode)
			w.Write(b)
			return
		}
		fail(o.res.StatusCode, upstreamError(b))
		return
	}
	if !started && !strings.HasPrefix(o.res.Header.Get("Content-Type"), "text/event-stream") {
		w.Header().Set("Content-Type", o.res.Header.Get("Content-Type"))
		w.WriteHeader(200)
		io.Copy(w, o.res.Body)
		return
	}
	start()
	// Le moteur envoie des événements entiers : entre deux lectures terminées par une
	// ligne vide, un commentaire peut s'intercaler sans couper un événement.
	chunks := make(chan []byte)
	go func() {
		defer close(chunks)
		for {
			b := make([]byte, 32<<10)
			n, err := o.res.Body.Read(b)
			if n > 0 {
				select {
				case chunks <- b[:n]:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				if err != io.EOF && ctx.Err() == nil {
					msg := cmp.Or(o.p.Crash(), o.p.Engine+" a coupé la réponse : "+err.Error())
					b, _ := json.Marshal(map[string]any{"error": map[string]any{"message": msg, "type": "server_error"}})
					select {
					case chunks <- fmt.Appendf(nil, "\n\ndata: %s\n\n", b):
					case <-ctx.Done():
					}
				}
				return
			}
		}
	}()
	clean := true
	beat.Reset(patience)
	for {
		select {
		case b, more := <-chunks:
			if !more {
				return
			}
			if _, err := w.Write(b); err != nil {
				return
			}
			flush()
			clean = bytes.HasSuffix(b, []byte("\n\n"))
			beat.Reset(patience)
		case <-beat.C:
			if clean {
				io.WriteString(w, ": patience, le modèle travaille\n\n")
				flush()
			}
		}
	}
}

func authorize(r *http.Request, p *engine.Proc) {
	if p.Token != "" {
		r.Header.Set("Authorization", "Bearer "+p.Token)
	}
}

func (s *Server) forward(w http.ResponseWriter, r *http.Request, p *engine.Proc, body map[string]json.RawMessage) {
	b, _ := json.Marshal(body)
	target, _ := url.Parse(p.URL)
	rp := &httputil.ReverseProxy{
		Transport:     s.http.Transport,
		FlushInterval: -1, // chaque token part tout de suite
		Rewrite: func(q *httputil.ProxyRequest) {
			q.SetURL(target)
			q.Out.Host = target.Host
			q.Out.Body = io.NopCloser(bytes.NewReader(b))
			q.Out.ContentLength = int64(len(b))
			for _, h := range []string{"Origin", "Referer", "Authorization", "X-Api-Key", "Cookie", "Accept-Encoding"} {
				q.Out.Header.Del(h)
			}
			authorize(q.Out, p)
		},
		ModifyResponse: func(res *http.Response) error {
			for h := range res.Header { // la politique CORS est celle de guard
				if strings.HasPrefix(h, "Access-Control-") {
					res.Header.Del(h)
				}
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() == nil {
				s.fail(w, r, 502, p.Engine+" ne répond plus : "+err.Error())
			}
		},
	}
	rp.ServeHTTP(w, r)
}

func (s *Server) openaiModels(w http.ResponseWriter, _ *http.Request) {
	data := []map[string]any{}
	for _, m := range s.Reg.List() {
		if m.Decision.Engine != "" {
			data = append(data, map[string]any{"id": m.ID, "object": "model", "created": m.Modified.Unix(), "owned_by": m.Decision.Engine})
		}
	}
	for _, m := range s.library() {
		data = append(data, map[string]any{"id": engine.OllamaPrefix + m.Name, "object": "model", "created": 0, "owned_by": router.Ollama})
	}
	reply(w, 200, map[string]any{"object": "list", "data": data})
}

func (s *Server) inLibrary(name string) bool {
	return slices.ContainsFunc(s.library(), func(m engine.OllamaModel) bool {
		return m.Name == name || strings.TrimSuffix(m.Name, ":latest") == strings.TrimSuffix(name, ":latest")
	})
}

func (s *Server) library() []engine.OllamaModel {
	if s.Cfg.OllamaExe == "" && s.Cfg.OllamaURL == "" {
		return nil
	}
	return engine.OllamaLibrary()
}

type loadRequest struct{ Model, Engine string }

func (s *Server) load(w http.ResponseWriter, r *http.Request) {
	var q loadRequest
	if err := readJSON(w, r, &q); err != nil {
		s.failErr(w, r, err)
		return
	}
	// Fermer l'onglet ne doit pas annuler un chargement de plusieurs minutes.
	_, release, err := s.acquire(context.WithoutCancel(r.Context()), q.Model, q.Engine)
	if err != nil {
		s.failErr(w, r, err)
		return
	}
	release(nil)
	reply(w, 200, s.Engines.State())
}

// Listen ouvre l'adresse voulue et, en plus, celle d'avant s'il y en a une : la page restée
// ouverte, les applications déjà réglées et la version qui installe celle-ci y cherchent
// encore Hub-IA. Une seule des deux suffit, si un autre programme occupe l'autre.
func Listen(addr, old string) ([]net.Listener, error) {
	var out []net.Listener
	err := vacant(addr)
	var l net.Listener
	if err == nil {
		l, err = net.Listen("tcp", addr)
	}
	if err == nil {
		out = append(out, l)
	}
	if old != "" {
		if l, e := net.Listen("tcp", old); e == nil {
			out = append(out, l)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w\nLe port de %s est déjà pris : Hub-IA est peut-être déjà ouvert. Sinon, changez « listen » dans hub-ia.json", err, addr)
	}
	return out, nil
}
