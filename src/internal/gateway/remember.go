package gateway

import (
	"fmt"
	"strings"

	"vsollama/internal/chat"
	"vsollama/internal/savoir"
)

// remember range dans la base de connaissances locale ce qui mérite d'y revenir, une fois un
// échange terminé. La base vit à côté des conversations et leur SURVIT : supprimer une
// conversation n'efface pas ces fiches. On y met toujours les scans et les recherches ; la
// conversation elle-même n'y va que si la personne l'a mise en favori (« à garder »), ou si
// elle a choisi « tout garder ». Rien ne part à l'extérieur : la base est sur le PC.
func (s *Server) remember(id string) {
	if s.Savoir == nil {
		return
	}
	c, _, err := s.Chats.Get(id)
	if err != nil || len(c.Messages) == 0 {
		return
	}
	last := c.Messages[len(c.Messages)-1]
	if last.Role != "assistant" || last.Status != chat.Done {
		return
	}
	ask := lastUser(c)

	// Scans et actions réseau de l'agent : une fiche par étape qui a produit un résultat.
	for _, st := range last.Steps {
		if st.Pending || st.Output == "" {
			continue
		}
		if st.Tool == "reseau" || st.Tool == "identifiants" {
			s.Savoir.Add(savoir.Fiche{Kind: "scan", Title: st.Title,
				Text: trimText(st.Output, 8000), Source: ""})
		}
	}
	// Recherches web : les sources consultées.
	if len(last.Sources) > 0 {
		var b strings.Builder
		if ask != "" {
			fmt.Fprintf(&b, "Question : %s\n", ask)
		}
		for _, src := range last.Sources {
			fmt.Fprintf(&b, "- %s — %s\n", src.Title, src.URL)
		}
		title := "Recherche"
		if ask != "" {
			title = "Recherche : " + clip(ask, 60)
		}
		s.Savoir.Add(savoir.Fiche{Kind: "recherche", Title: title, Text: b.String()})
	}
	// La conversation : gardée si favori (« à garder ») ou si « tout garder » est activé.
	if c.Favorite || s.Savoir.KeepAll() {
		s.Savoir.Add(savoir.Fiche{Kind: "conversation", Title: c.Title,
			Text: trimText(conversationText(c), 20000), Source: "chat:" + c.ID})
	}
}

func lastUser(c chat.Chat) string {
	for i := len(c.Messages) - 1; i >= 0; i-- {
		if c.Messages[i].Role == "user" {
			return c.Messages[i].Content
		}
	}
	return ""
}

func conversationText(c chat.Chat) string {
	var b strings.Builder
	for _, m := range c.Messages {
		who := "Vous"
		if m.Role == "assistant" {
			who = "Modèle"
		}
		if t := strings.TrimSpace(m.Content); t != "" {
			fmt.Fprintf(&b, "%s : %s\n\n", who, t)
		}
	}
	return b.String()
}

func trimText(s string, n int) string {
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}
