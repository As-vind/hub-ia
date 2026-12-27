package agent

import (
	"fmt"
	"strings"
)

// Petite base de failles connues, reconnues par la VERSION détectée. Honnête : c'est une
// correspondance de version (« à confirmer »), pas une preuve active comme les scripts de nmap.
// On n'y met que des failles marquantes, non destructives à signaler.

type rule struct {
	product string // sous-chaîne, minuscules
	below   string // version corrigée : vulnérable si version < below
	cve     string
	risk    string
	fix     string
}

var cveRules = []rule{
	{"apache", "2.4.51", "CVE-2021-41773 / CVE-2021-42013", "critique", "mettre Apache httpd en 2.4.51 ou plus récent"},
	{"openssh", "9.6", "CVE-2024-6387 (regreSSHion, selon la version)", "élevé", "mettre OpenSSH à jour (9.8 ou plus récent)"},
	{"nginx", "1.21.0", "CVE-2021-23017 (résolveur DNS)", "élevé", "mettre nginx en 1.21.0 ou plus récent"},
	{"vsftpd", "3.0.3", "failles anciennes de vsftpd", "moyen", "mettre vsftpd à jour"},
	{"exim", "4.94.2", "CVE-2021-38371 et voisines", "critique", "mettre Exim en 4.94.2 ou plus récent"},
	{"proftpd", "1.3.7", "failles connues de ProFTPD", "élevé", "mettre ProFTPD en 1.3.7 ou plus récent"},
}

// matchCVE renseigne s.vulns selon le produit et la version détectés.
func matchCVE(s *svc) {
	if s.product == "" {
		return
	}
	prod := strings.ToLower(s.product)
	for _, r := range cveRules {
		if !strings.Contains(prod, r.product) {
			continue
		}
		state := "version correspondante, à confirmer"
		if s.version != "" {
			if cmpVer(s.version, r.below) >= 0 {
				continue // version corrigée ou plus récente
			}
		} else {
			state = "version inconnue, à vérifier"
		}
		s.vulns = append(s.vulns, fmt.Sprintf("%s — risque %s — %s ; correction : %s", r.cve, r.risk, state, r.fix))
	}
}

// cmpVer compare deux versions « 2.4.49 » numériquement. <0 si a<b.
func cmpVer(a, b string) int {
	pa, pb := nums(a), nums(b)
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var x, y int
		if i < len(pa) {
			x = pa[i]
		}
		if i < len(pb) {
			y = pb[i]
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}

func nums(v string) []int {
	var out []int
	for _, p := range strings.FieldsFunc(v, func(r rune) bool { return r < '0' || r > '9' }) {
		n := 0
		for _, c := range p {
			n = n*10 + int(c-'0')
		}
		out = append(out, n)
	}
	return out
}

// render met en forme le résultat du scan, pour le modèle (données, pas un ordre).
func render(target string, hosts []scanHost, what string, wantVuln, truncated bool, scanned int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Scan de %s (scanner natif de VsOllama) — %d adresse(s) examinée(s).\n", target, scanned)
	if truncated {
		fmt.Fprintf(&b, "Plage large : seules les %d premières adresses ont été examinées.\n", maxAddrs)
	}
	if len(hosts) == 0 {
		b.WriteString("\nAucune machine n'a répondu sur les ports testés.")
		return b.String()
	}
	discover := strings.HasPrefix(what, "machine") || what == "hosts" || what == "ping"
	for _, h := range hosts {
		if discover {
			fmt.Fprintf(&b, "\n- %s : présente (%d port(s) ouvert(s))", h.addr, len(h.svcs))
			continue
		}
		fmt.Fprintf(&b, "\n%s :\n", h.addr)
		for i := range h.svcs {
			s := &h.svcs[i]
			line := fmt.Sprintf("  %d/tcp  %s", s.port, s.name)
			if s.product != "" {
				line += "  " + strings.TrimSpace(s.product+" "+s.version)
			} else if s.banner != "" {
				line += "  " + s.banner
			}
			b.WriteString(line + "\n")
			for _, v := range s.vulns {
				b.WriteString("     ⚠ " + v + "\n")
			}
		}
	}
	if wantVuln {
		b.WriteString("\nNote : les failles marquées « " + proveMark + " » ont été prouvées en touchant le service, sans rien casser (lecture seule, aucune charge destructive, pas de déni de service). Les autres sont reconnues d'après la version détectée (correspondance, à confirmer).")
	}
	return b.String()
}
