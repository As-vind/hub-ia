package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"

	"hub-ia/internal/agent"
	"hub-ia/internal/chat"
)

// pending garde l'action qui attend l'accord de la personne, par conversation, avec le fil
// du modèle à reprendre ensuite. En mémoire seulement : un redémarrage annule l'attente.
type pending struct {
	tc   toolCall
	act  *agent.Action
	msgs []map[string]any
}

type agentState struct {
	mu   sync.Mutex
	wait map[string]*pending
}

func (s *Server) pend(id string, tc toolCall, act *agent.Action, msgs []map[string]any) {
	s.agents.mu.Lock()
	defer s.agents.mu.Unlock()
	if s.agents.wait == nil {
		s.agents.wait = map[string]*pending{}
	}
	log, _ := json.Marshal(msgs)
	s.Chats.Update(id, func(m *chat.Message) { m.Log = log })
	s.agents.wait[id] = &pending{tc, act, msgs}
}

func (s *Server) take(id string) *pending {
	s.agents.mu.Lock()
	defer s.agents.mu.Unlock()
	p := s.agents.wait[id]
	delete(s.agents.wait, id)
	return p
}

// agentRoutes : réglages de l'agent et vérification d'une empreinte de serveur.
func (s *Server) agentRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /vs/agent", s.onlyHere(func(w http.ResponseWriter, _ *http.Request) {
		set := s.Agent.Settings()
		reply(w, 200, map[string]any{"settings": set, "os": agent.OS()})
	}))
	m.HandleFunc("POST /vs/agent", s.onlyHere(func(w http.ResponseWriter, r *http.Request) {
		var set agent.Settings
		if err := readJSON(w, r, &set); err != nil {
			s.failErr(w, r, err)
			return
		}
		if err := s.Agent.Save(set); err != nil {
			s.fail(w, r, 400, err.Error())
			return
		}
		reply(w, 200, ok)
	}))
	m.HandleFunc("POST /vs/agent/keyscan", s.onlyHere(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Host string
			Port int
		}
		if err := readJSON(w, r, &q); err != nil {
			s.failErr(w, r, err)
			return
		}
		keys, prints, err := agent.ScanKeys(q.Host, q.Port)
		if err != nil {
			s.fail(w, r, 400, err.Error())
			return
		}
		reply(w, 200, map[string]any{"keys": keys, "fingerprints": prints})
	}))
}

// approve exécute l'action en attente, puis laisse l'agent continuer. refuse l'annule.
func (s *Server) approve(ctx context.Context, id, model string, ok bool) {
	up := func(f func(*chat.Message)) { s.Chats.Update(id, f) }
	p := s.take(id)
	if p == nil {
		up(func(m *chat.Message) { m.Status = chat.Done })
		return
	}
	up(func(m *chat.Message) {
		n := len(m.Steps)
		if n == 0 {
			return
		}
		if ok { // doStep la remet, avec son résultat
			m.Steps = m.Steps[:n-1]
			return
		}
		m.Steps[n-1].Pending, m.Steps[n-1].Error = false, "refusé par vous"
	})
	if !ok {
		p.msgs = append(p.msgs, toolReply(p.tc, "La personne a refusé cette action. Propose autre chose ou arrête-toi."))
		s.agentLoop(ctx, id, model, p.msgs, up)
		return
	}
	out := s.doStep(ctx, id, p.act, up)
	p.msgs = append(p.msgs, toolReply(p.tc, out))
	s.agentLoop(ctx, id, model, p.msgs, up)
}
