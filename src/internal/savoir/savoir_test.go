package savoir

import (
	"testing"
)

func TestStoreSurvivesAndSearches(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	s.Add(Fiche{Kind: "scan", Title: "Scan de 192.168.1.20", Text: "Apache 2.4.49 CVE-2021-41773 VULNERABLE"})
	s.Add(Fiche{Kind: "recherche", Title: "Recherche vpn", Text: "wireguard configuration"})
	// une conversation : deux mises à jour ne font qu'une fiche (même Source)
	s.Add(Fiche{Kind: "conversation", Title: "Chat", Text: "bonjour", Source: "chat:abc"})
	s.Add(Fiche{Kind: "conversation", Title: "Chat", Text: "bonjour et au revoir", Source: "chat:abc"})
	if s.Count() != 3 {
		t.Fatalf("attendu 3 fiches, obtenu %d", s.Count())
	}
	// rouvrir : tout doit être rechargé du disque (survit au redémarrage / à la suppression d'une conversation)
	s2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if s2.Count() != 3 {
		t.Fatalf("après réouverture, attendu 3, obtenu %d", s2.Count())
	}
	res := s2.Search("CVE-2021-41773", 5)
	if len(res) == 0 || res[0].Kind != "scan" {
		t.Fatalf("la recherche doit trouver le scan en premier : %+v", res)
	}
	// la fiche conversation a bien été mise à jour, pas dupliquée
	for _, f := range s2.List(0) {
		if f.Source == "chat:abc" && f.Text != "bonjour et au revoir" {
			t.Errorf("la fiche conversation n'a pas été mise à jour : %q", f.Text)
		}
	}
	// effacement total
	s2.Clear()
	if s2.Count() != 0 {
		t.Error("Clear doit tout effacer")
	}
	if s3, _ := Open(dir); s3.Count() != 0 {
		t.Error("après Clear, le disque doit être vide")
	}
}
