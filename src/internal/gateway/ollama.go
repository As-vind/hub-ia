package gateway

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"hub-ia/internal/config"
	"hub-ia/internal/engine"
	"hub-ia/internal/registry"
	"hub-ia/internal/router"
)

// Traduction de l'API Ollama vers /v1/chat/completions, que llama-server et colibrì
// parlent tous les deux.

type ollamaRequest struct {
	Model     string
	Messages  []ollamaMessage
	Prompt    string
	System    string
	Suffix    string
	Images    []string
	Raw       bool
	Stream    *bool
	Format    json.RawMessage
	Tools     json.RawMessage
	Think     any
	Options   map[string]any
	KeepAlive any `json:"keep_alive"`
}

type ollamaMessage struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	Thinking   string     `json:"thinking,omitempty"`
	Images     []string   `json:"images,omitempty"`
	ToolCalls  []toolCall `json:"tool_calls,omitempty"`
	ToolName   string     `json:"tool_name,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

type toolCall struct {
	ID       string `json:"id,omitempty"`
	Function struct {
		Index     int             `json:"index"`
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"` // objet chez Ollama, chaîne chez OpenAI
	} `json:"function"`
}

func (q *ollamaRequest) keep() (*time.Duration, error) {
	if q.KeepAlive == nil {
		return nil, nil
	}
	d, err := config.ParseKeepAlive(fmt.Sprint(q.KeepAlive))
	if err != nil {
		return nil, &httpError{400, "keep_alive : " + err.Error()}
	}
	return &d, nil
}

// options : noms Ollama -> noms OpenAI/llama.cpp.
var options = map[string]string{"temperature": "temperature", "top_p": "top_p", "top_k": "top_k", "min_p": "min_p", "seed": "seed", "stop": "stop",
	"num_predict": "max_tokens", "repeat_penalty": "repeat_penalty", "repeat_last_n": "repeat_last_n",
	"presence_penalty": "presence_penalty", "frequency_penalty": "frequency_penalty"}

func (q *ollamaRequest) toOpenAI() (map[string]any, error) {
	b := map[string]any{}
	for k, v := range q.Options {
		if to := options[k]; to != "" && v != nil {
			b[to] = v
		}
	}
	if n, ok := b["max_tokens"].(float64); ok && n < 0 {
		delete(b, "max_tokens") // -1 : sans limite
	}
	if len(q.Format) > 0 && string(q.Format) != "null" && string(q.Format) != `""` {
		if string(q.Format) == `"json"` {
			b["response_format"] = map[string]any{"type": "json_object"}
		} else {
			b["response_format"] = map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": "format", "schema": q.Format}}
		}
	}
	switch t := q.Think.(type) {
	case bool:
		b["chat_template_kwargs"] = map[string]any{"enable_thinking": t}
	case string:
		b["chat_template_kwargs"] = map[string]any{"enable_thinking": true}
		b["reasoning_effort"] = t
	}
	if len(q.Tools) > 0 && string(q.Tools) != "null" && string(q.Tools) != "[]" {
		b["tools"] = q.Tools
	}
	if q.Raw {
		b["prompt"] = q.Prompt
		return b, nil
	}
	var pending []string // identifiants d'appels d'outils en attente de réponse
	msgs := []any{}
	for i, m := range q.Messages {
		o := map[string]any{"role": m.Role, "content": m.Content}
		if m.Thinking != "" {
			o["reasoning_content"] = m.Thinking
		}
		if len(m.Images) > 0 {
			parts := []any{map[string]any{"type": "text", "text": m.Content}}
			for _, img := range m.Images {
				raw, err := base64.StdEncoding.DecodeString(img)
				if err != nil {
					return nil, &httpError{400, "image : base64 invalide"}
				}
				parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:" + http.DetectContentType(raw) + ";base64," + img}})
			}
			o["content"] = parts
		}
		if len(m.ToolCalls) > 0 {
			pending = nil
			var calls []any
			for j, c := range m.ToolCalls {
				id := cmp.Or(c.ID, fmt.Sprintf("call_%d_%d", i, j))
				pending = append(pending, id)
				calls = append(calls, map[string]any{"id": id, "type": "function", "function": map[string]any{"name": c.Function.Name, "arguments": string(c.Function.Arguments)}})
			}
			o["tool_calls"] = calls
		}
		if m.Role == "tool" {
			id := m.ToolCallID
			if id == "" && len(pending) > 0 {
				id, pending = pending[0], pending[1:]
			}
			o["tool_call_id"] = id
			if m.ToolName != "" {
				o["name"] = m.ToolName
			}
		}
		msgs = append(msgs, o)
	}
	b["messages"] = msgs
	return b, nil
}

// call est une génération en streaming sur un moteur.
type call struct {
	s            *Server
	name, forced string
	keep         *time.Duration
	body         map[string]any
	exact        *engine.Spec       // réglage précis à mesurer
	progress     func(done float64) // part de la question déjà lue
	loaded       func(p *engine.Proc)
}

type delta struct {
	content, thinking string
	tools             []toolCall
}

type result struct {
	progress          func(float64)
	content, thinking string
	tools             []toolCall
	reason            string
	model             string // celui que le moteur dit avoir utilisé
	prompt, tokens    int
	start, loaded     time.Time
	first, last       time.Time
}

// speed : tokens par seconde après le premier, ou 0 si l'échantillon est trop court.
func (r *result) speed() float64 {
	d := r.last.Sub(r.first).Seconds()
	if r.tokens < 32 || d <= 0 {
		return 0
	}
	return float64(int(float64(r.tokens-1)/d*100+.5)) / 100
}

func (c *call) run(ctx context.Context, emit func(delta)) (*result, error) {
	res := &result{start: time.Now(), reason: "stop", progress: c.progress}
	var p *engine.Proc
	var release func(*time.Duration)
	var err error
	if c.exact != nil {
		p, release, err = c.s.Engines.Acquire(ctx, *c.exact)
	} else {
		if c.forced == "" {
			c.forced = c.s.eyes(c.name, c.body)
		}
		p, release, err = c.s.acquire(ctx, c.name, c.forced)
	}
	if err != nil {
		return nil, err
	}
	defer release(c.keep)
	res.loaded = time.Now()
	if c.loaded != nil {
		c.loaded(p)
	}
	if p.Engine == router.LlamaCpp && c.progress != nil && c.body["prompt"] == nil {
		c.body["return_progress"] = true
	}
	if p.Engine == router.Colibri {
		// colibrì répond 400 à toute pénalité non nulle ; Ollama les accepte en silence.
		for _, k := range []string{"presence_penalty", "frequency_penalty", "repeat_penalty", "repeat_last_n"} {
			delete(c.body, k)
		}
	}
	c.body["model"], c.body["stream"], c.body["stream_options"] = p.Upstream, true, map[string]any{"include_usage": true}
	b, _ := json.Marshal(c.body)
	path := "/v1/chat/completions"
	if c.body["prompt"] != nil {
		path = "/v1/completions"
	}
	req, _ := http.NewRequestWithContext(ctx, "POST", p.URL+path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	authorize(req, p)
	r, err := c.s.http.Do(req)
	if err != nil {
		if why := crash(ctx, p); why != "" {
			return nil, errors.New(why)
		}
		return nil, fmt.Errorf("%s ne répond plus : %w", p.Engine, err)
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		return nil, &httpError{r.StatusCode, p.Engine + " : " + upstreamError(b)}
	}
	if err := res.read(r.Body, emit); err != nil {
		if why := crash(ctx, p); why != "" {
			return res, errors.New(why)
		}
		return res, err
	}
	// Une conversation ne sert de mesure que s'il n'y en a pas encore : sa vitesse dépend
	// de sa longueur, alors que les essais comparent les réglages sur la même question.
	if v := res.speed(); v > 0 && c.exact == nil && c.s.Engines.State().Active == 1 {
		if m := c.s.Reg.Get(c.name); m != nil && c.s.Reg.Speeds(m.ID)[router.Key(p.Engine, p.Profile)] == 0 {
			go c.s.Reg.Measured(m, router.Key(p.Engine, p.Profile), v, false)
		}
	}
	return res, nil
}

func crash(ctx context.Context, p *engine.Proc) string {
	if ctx.Err() != nil {
		return ""
	}
	return p.Crash()
}

func upstreamError(b []byte) string {
	var e struct{ Error json.RawMessage }
	if json.Unmarshal(b, &e) == nil {
		var o struct{ Message string }
		if json.Unmarshal(e.Error, &o) == nil && o.Message != "" {
			return o.Message
		}
	}
	return strings.TrimSpace(string(b))
}

// read consomme un flux SSE OpenAI.
func (res *result) read(body io.Reader, emit func(delta)) error {
	sc := bufio.NewScanner(body)
	sc.Buffer(nil, 16<<20)
	var args []*strings.Builder // les arguments d'outils arrivent en morceaux
	finished, parts := false, 0
	for sc.Scan() {
		data, ok := strings.CutPrefix(sc.Text(), "data:")
		if !ok {
			continue
		}
		data = strings.TrimSpace(data)
		if data == "[DONE]" {
			finished = true
			break
		}
		var ch struct {
			Error   json.RawMessage
			Model   string
			Choices []struct {
				Text  string
				Delta struct {
					Content          string
					ReasoningContent string `json:"reasoning_content"`
					ToolCalls        []struct {
						Index    int
						ID       string
						Function struct{ Name, Arguments string }
					} `json:"tool_calls"`
				}
				FinishReason string `json:"finish_reason"`
			}
			Progress *struct {
				Total, Processed float64
			} `json:"prompt_progress"`
			Usage *struct {
				Prompt     int `json:"prompt_tokens"`
				Completion int `json:"completion_tokens"`
			}
		}
		if err := json.Unmarshal([]byte(data), &ch); err != nil {
			return fmt.Errorf("réponse illisible du moteur : %w", err)
		}
		if len(ch.Error) > 0 && string(ch.Error) != "null" {
			return errors.New(upstreamError([]byte(data)))
		}
		if ch.Progress != nil && res.progress != nil && ch.Progress.Total > 0 {
			res.progress(ch.Progress.Processed / ch.Progress.Total)
		}
		res.model = cmp.Or(ch.Model, res.model)
		if ch.Usage != nil {
			res.prompt, res.tokens = ch.Usage.Prompt, ch.Usage.Completion
		}
		for _, c := range ch.Choices {
			d := delta{content: c.Delta.Content + c.Text, thinking: c.Delta.ReasoningContent}
			for _, t := range c.Delta.ToolCalls {
				for len(args) <= t.Index {
					args = append(args, &strings.Builder{})
					res.tools = append(res.tools, toolCall{})
				}
				tc := &res.tools[t.Index]
				tc.ID, tc.Function.Name, tc.Function.Index = cmp.Or(tc.ID, t.ID), tc.Function.Name+t.Function.Name, t.Index
				args[t.Index].WriteString(t.Function.Arguments)
			}
			if d.content != "" || d.thinking != "" || len(c.Delta.ToolCalls) > 0 {
				res.last = time.Now()
				parts++
				if res.first.IsZero() {
					res.first = res.last
				}
				res.content += d.content
				res.thinking += d.thinking
			}
			if emit != nil && (d.content != "" || d.thinking != "") {
				emit(d)
			}
			res.reason = cmp.Or(c.FinishReason, res.reason)
			finished = finished || c.FinishReason != "" // « transformers serve » n'envoie pas [DONE]
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	if !finished {
		return errors.New("le moteur a coupé la réponse avant la fin")
	}
	for i := range res.tools {
		raw := json.RawMessage(args[i].String())
		if !json.Valid(raw) {
			raw = json.RawMessage("{}")
		}
		res.tools[i].Function.Arguments = raw
	}
	if len(res.tools) > 0 && emit != nil {
		emit(delta{tools: res.tools})
	}
	if res.tokens == 0 {
		res.tokens = parts // moteur qui ne compte pas ses tokens : un morceau, un token
	}
	if res.reason != "length" {
		res.reason = "stop"
	}
	return nil
}

func (s *Server) chat(w http.ResponseWriter, r *http.Request)     { s.ollama(w, r, true) }
func (s *Server) generate(w http.ResponseWriter, r *http.Request) { s.ollama(w, r, false) }

func (s *Server) ollama(w http.ResponseWriter, r *http.Request, chat bool) {
	var raw map[string]json.RawMessage
	var q ollamaRequest
	err := readJSON(w, r, &raw)
	if err == nil {
		b, _ := json.Marshal(raw)
		if e := json.Unmarshal(b, &q); e != nil {
			err = &httpError{400, "requête invalide : " + e.Error()}
		}
	}
	var keep *time.Duration
	if err == nil {
		keep, err = q.keep()
	}
	if err != nil {
		s.failErr(w, r, err)
		return
	}
	if strings.HasPrefix(q.Model, engine.OllamaPrefix) || s.Reg.Get(q.Model) == nil && s.inLibrary(q.Model) { // Ollama parle déjà cette API
		p, release, err := s.acquire(r.Context(), q.Model, "")
		if err != nil {
			s.failErr(w, r, err)
			return
		}
		defer release(keep)
		raw["model"], _ = json.Marshal(p.Upstream)
		s.forward(w, r, p, raw)
		return
	}
	if q.Suffix != "" {
		s.fail(w, r, 400, "« suffix » n'est pas géré")
		return
	}
	if !chat && !q.Raw && q.Prompt != "" {
		if q.System != "" {
			q.Messages = append(q.Messages, ollamaMessage{Role: "system", Content: q.System})
		}
		q.Messages = append(q.Messages, ollamaMessage{Role: "user", Content: q.Prompt, Images: q.Images})
	}
	frame := func(done bool, reason string) map[string]any {
		f := map[string]any{"model": q.Model, "created_at": time.Now().UTC(), "done": done}
		if chat {
			f["message"] = map[string]any{"role": "assistant", "content": ""}
		} else {
			f["response"] = ""
		}
		if reason != "" {
			f["done_reason"] = reason
		}
		return f
	}
	if len(q.Messages) == 0 && q.Prompt == "" { // sans message : charger, ou décharger avec keep_alive 0
		if keep != nil && *keep == 0 {
			if m := s.Reg.Get(q.Model); m != nil && s.Engines.State().Model == m.ID {
				s.Engines.Unload()
			}
			reply(w, 200, frame(true, "unload"))
			return
		}
		_, release, err := s.acquire(r.Context(), q.Model, "")
		if err != nil {
			s.failErr(w, r, err)
			return
		}
		release(keep)
		reply(w, 200, frame(true, "load"))
		return
	}
	body, err := q.toOpenAI()
	if err != nil {
		s.failErr(w, r, err)
		return
	}
	fill := func(f map[string]any, d delta) {
		if !chat {
			f["response"] = d.content
			if d.thinking != "" {
				f["thinking"] = d.thinking
			}
			return
		}
		m := map[string]any{"role": "assistant", "content": d.content}
		if d.thinking != "" {
			m["thinking"] = d.thinking
		}
		if len(d.tools) > 0 {
			m["tool_calls"] = d.tools
		}
		f["message"] = m
	}
	stream := q.Stream == nil || *q.Stream
	started := false
	var emit func(delta)
	enc, rc := json.NewEncoder(w), http.NewResponseController(w)
	var mu sync.Mutex
	last := time.Now()
	if stream {
		emit = func(d delta) {
			mu.Lock()
			defer mu.Unlock()
			last = time.Now()
			if !started {
				w.Header().Set("Content-Type", "application/x-ndjson")
				started = true
			}
			f := frame(false, "")
			fill(f, d)
			enc.Encode(f)
			rc.Flush()
		}
	}
	end := make(chan struct{})
	var beat sync.WaitGroup
	if stream { // une trame vide toutes les 10 s : l'application cliente n'abandonne pas une réponse lente
		beat.Go(func() {
			t := time.NewTicker(time.Second)
			defer t.Stop()
			for {
				select {
				case <-end:
					return
				case <-t.C:
				}
				mu.Lock()
				quiet := time.Since(last) > patience
				mu.Unlock()
				if quiet {
					emit(delta{})
				}
			}
		})
	}
	res, err := (&call{s: s, name: q.Model, keep: keep, body: body}).run(r.Context(), emit)
	close(end)
	beat.Wait()
	if err != nil {
		if started {
			enc.Encode(map[string]string{"error": err.Error()})
		} else {
			s.failErr(w, r, err)
		}
		return
	}
	f := frame(true, res.reason)
	if !stream {
		fill(f, delta{res.content, res.thinking, res.tools})
	}
	stop := time.Now()
	f["total_duration"], f["load_duration"] = stop.Sub(res.start), res.loaded.Sub(res.start)
	f["prompt_eval_count"], f["eval_count"] = res.prompt, res.tokens
	if !res.first.IsZero() {
		f["prompt_eval_duration"], f["eval_duration"] = res.first.Sub(res.loaded), res.last.Sub(res.first)
	}
	if stream && !started {
		w.Header().Set("Content-Type", "application/x-ndjson")
	} else if !stream {
		w.Header().Set("Content-Type", "application/json")
	}
	enc.Encode(f)
}

func (s *Server) embed(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Model  string
		Input  any
		Prompt string
	}
	if err := readJSON(w, r, &q); err != nil {
		s.failErr(w, r, err)
		return
	}
	p, release, err := s.acquire(r.Context(), q.Model, "")
	if err != nil {
		s.failErr(w, r, err)
		return
	}
	defer release(nil)
	old := strings.HasSuffix(r.URL.Path, "/embeddings")
	if old {
		q.Input = q.Prompt
	}
	b, _ := json.Marshal(map[string]any{"model": p.Upstream, "input": q.Input})
	req, _ := http.NewRequestWithContext(r.Context(), "POST", p.URL+"/v1/embeddings", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	authorize(req, p)
	res, err := s.http.Do(req)
	if err != nil {
		s.failErr(w, r, err)
		return
	}
	defer res.Body.Close()
	b, _ = io.ReadAll(res.Body)
	if res.StatusCode != 200 {
		s.fail(w, r, res.StatusCode, p.Engine+" : "+upstreamError(b))
		return
	}
	var out struct {
		Data []struct{ Embedding []float64 }
	}
	json.Unmarshal(b, &out)
	vecs := [][]float64{}
	for _, d := range out.Data {
		vecs = append(vecs, d.Embedding)
	}
	if old && len(vecs) > 0 {
		reply(w, 200, map[string]any{"embedding": vecs[0]})
		return
	}
	reply(w, 200, map[string]any{"model": q.Model, "embeddings": vecs})
}

func details(m *registry.Model) map[string]any {
	d := map[string]any{"format": m.Format, "family": m.Arch, "families": []string{m.Arch}, "quantization_level": m.Quant, "parameter_size": ""}
	if m.GGUF != nil && m.GGUF.Params > 0 {
		d["parameter_size"] = fmt.Sprintf("%.1fB", float64(m.GGUF.Params)/1e9)
	}
	return d
}

// digest identifie le fichier par son chemin, sa taille et sa date : hacher des
// centaines de Go à chaque ajout n'apporterait rien ici.
func digest(m *registry.Model) string {
	return fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(nil, "%s|%d|%d", m.Path, m.Size, m.Modified.UnixNano())))
}

func (s *Server) tags(w http.ResponseWriter, _ *http.Request) {
	out := []map[string]any{}
	for _, m := range s.Reg.List() {
		if m.Decision.Engine == "" {
			continue
		}
		n := m.ID + ":latest"
		out = append(out, map[string]any{"name": n, "model": n, "modified_at": m.Modified, "size": m.Size, "digest": digest(m), "details": details(m)})
	}
	for _, m := range s.library() {
		n := engine.OllamaPrefix + m.Name
		out = append(out, map[string]any{"name": n, "model": n, "modified_at": time.Time{}, "size": m.Size, "digest": "", "details": map[string]any{}})
	}
	reply(w, 200, map[string]any{"models": out})
}

func (s *Server) ps(w http.ResponseWriter, _ *http.Request) {
	out := []map[string]any{}
	if st := s.Engines.State(); st.Model != "" {
		e := map[string]any{"name": st.Model, "model": st.Model, "expires_at": st.Expires, "runner": st.Engine, "context_length": s.Cfg.Context}
		if m := s.Reg.Get(st.Model); m != nil {
			e["context_length"] = m.Context
			e["name"], e["model"] = m.ID+":latest", m.ID+":latest"
			e["size"], e["size_vram"], e["digest"], e["details"] = m.Size, m.Decision.Placement.GPU, digest(m), details(m)
		}
		out = append(out, e)
	}
	reply(w, 200, map[string]any{"models": out})
}

func (s *Server) show(w http.ResponseWriter, r *http.Request) {
	var q struct{ Model, Name string }
	if err := readJSON(w, r, &q); err != nil {
		s.failErr(w, r, err)
		return
	}
	m := s.Reg.Get(cmp.Or(q.Model, q.Name))
	if m == nil {
		s.fail(w, r, 404, "modèle introuvable")
		return
	}
	info := map[string]any{"general.architecture": m.Arch}
	caps := []string{"completion"}
	if g := m.GGUF; g != nil {
		info["general.parameter_count"] = g.Params
		info[m.Arch+".context_length"], info[m.Arch+".block_count"], info[m.Arch+".embedding_length"] = g.ContextLength, g.Layers, g.Embedding
		if g.HasChatTemplate {
			caps = append(caps, "tools")
		}
	}
	if m.MMProj != "" {
		caps = append(caps, "vision")
	}
	reply(w, 200, map[string]any{"modelfile": "FROM " + m.Path, "details": details(m), "model_info": info, "capabilities": caps,
		"modified_at": m.Modified, "hub-ia": m.Decision})
}
