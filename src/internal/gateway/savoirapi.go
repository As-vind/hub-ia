package gateway

import (
	"net/http"
)

// savoirRoutes : la base de connaissances locale. Lecture, recherche, effacement. Tout est sur
// le PC ; rien ne part à l'extérieur.
func (s *Server) savoirRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /vs/savoir", func(w http.ResponseWriter, r *http.Request) {
		if s.Savoir == nil {
			reply(w, 200, map[string]any{"fiches": []any{}, "count": 0, "keep_all": false})
			return
		}
		q := r.URL.Query().Get("q")
		var list any
		if q != "" {
			list = s.Savoir.Search(q, 100)
		} else {
			list = s.Savoir.List(100)
		}
		reply(w, 200, map[string]any{"fiches": list, "count": s.Savoir.Count(), "keep_all": s.Savoir.KeepAll()})
	})
	m.HandleFunc("GET /vs/savoir/fiche/{id}", func(w http.ResponseWriter, r *http.Request) {
		if s.Savoir == nil {
			s.fail(w, r, 404, "base indisponible")
			return
		}
		f, ok := s.Savoir.Full(r.PathValue("id"))
		if !ok {
			s.fail(w, r, 404, "fiche introuvable")
			return
		}
		reply(w, 200, f)
	})
	m.HandleFunc("DELETE /vs/savoir/fiche/{id}", func(w http.ResponseWriter, r *http.Request) {
		if s.Savoir != nil {
			s.Savoir.Delete(r.PathValue("id"))
		}
		reply(w, 200, ok)
	})
	m.HandleFunc("POST /vs/savoir/clear", s.onlyHere(func(w http.ResponseWriter, _ *http.Request) {
		if s.Savoir != nil {
			s.Savoir.Clear()
		}
		reply(w, 200, ok)
	}))
	m.HandleFunc("POST /vs/savoir/keepall", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			KeepAll bool `json:"keep_all"`
		}
		if err := readJSON(w, r, &q); err != nil {
			s.failErr(w, r, err)
			return
		}
		if s.Savoir != nil {
			s.Savoir.SetKeepAll(q.KeepAll)
		}
		reply(w, 200, ok)
	})
}
