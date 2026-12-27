package agent

import (
	"fmt"
	"strings"
)

// planKnow interroge la base de connaissances locale. Lecture seule : rien n'est modifié.
func (a *Agent) planKnow(query string) (*Action, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, errOf("donne les mots à chercher dans la base")
	}
	if a.Savoir == nil {
		return nil, errOf("la base de connaissances n'est pas disponible")
	}
	act := &Action{Tool: "savoir", Title: "Chercher dans la base : " + query}
	act.read = func() (string, error) {
		list := a.Savoir.Search(query, 6)
		if len(list) == 0 {
			return "(rien dans la base pour cette recherche)", nil
		}
		var b strings.Builder
		b.WriteString("Trouvé dans la base de connaissances :\n")
		for i, f := range list {
			when := f.At.Format("2006-01-02")
			fmt.Fprintf(&b, "\n%d. [%s, %s] %s\n%s\n", i+1, f.Kind, when, f.Title, strings.TrimSpace(f.Text))
		}
		return b.String(), nil
	}
	return act, nil
}
