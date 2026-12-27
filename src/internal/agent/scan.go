package agent

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Les outils réseau utilisent le scanner natif de VsOllama (netscan.go) : rien à installer, tout
// est dans le binaire. On n'agit que sur des adresses déclarées, et jamais de façon destructive.

func (a *Agent) planScan(s Settings, target, what, ports string) (*Action, error) {
	if target == "" {
		return nil, errOf("donne une adresse ou une plage de ton réseau")
	}
	if err := s.allowed(target); err != nil {
		return nil, err
	}
	if err := portsOK(ports); err != nil {
		return nil, err
	}
	title := ""
	vuln := false
	switch {
	case strings.HasPrefix(what, "machine") || what == "hosts" || what == "ping":
		title = "Chercher les machines présentes sur " + target
	case strings.HasPrefix(what, "port"):
		title = "Chercher les ports ouverts de " + target
	case strings.HasPrefix(what, "version") || what == "services":
		title = "Identifier les services de " + target
	case strings.HasPrefix(what, "faille") || what == "vuln" || what == "cve":
		title, vuln = "Chercher les failles connues de "+target, true
	case what == "tls" || what == "ssl" || strings.HasPrefix(what, "chiffr"):
		act := &Action{Tool: "reseau", Title: "Auditer le chiffrement TLS/SSL de " + target, write: true,
			Warnings: []string{"ouvre des connexions TLS et lit le certificat ; non destructif ; à n'utiliser que sur un réseau que vous avez le droit de tester"}}
		act.do = func() (string, error) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
			defer cancel()
			return tlsAudit(ctx, target, ports)
		}
		return act, nil
	case what == "web" || what == "http" || what == "site" || strings.HasPrefix(what, "exposition"):
		act := &Action{Tool: "reseau", Title: "Auditer l'exposition web de " + target, write: true,
			Warnings: []string{"fait des requêtes GET de lecture (en-têtes, chemins sensibles) ; non destructif ; à n'utiliser que sur un réseau que vous avez le droit de tester"}}
		act.do = func() (string, error) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
			defer cancel()
			return webAudit(ctx, target, ports)
		}
		return act, nil
	default:
		return nil, errOf("« quoi » doit valoir : machines, ports, versions, failles, tls ou web")
	}
	act := &Action{Tool: "reseau", Title: title}
	act.do = func() (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		return s.scan(ctx, target, what, ports)
	}
	if vuln {
		act.Warnings = []string{"ouvre les ports et lit les versions pour reconnaître des failles connues ; à n'utiliser que sur un réseau que vous avez le droit de tester"}
		act.write = true
	}
	return act, nil
}

func (a *Agent) planCreds(s Settings, target, service, users string) (*Action, error) {
	if err := s.allowed(target); err != nil {
		return nil, err
	}
	if p, err := parsePrefix(target); err != nil || !p.IsSingleIP() {
		if !hostOK(target) {
			return nil, errOf("donne l'adresse d'une seule machine, pas une plage")
		}
	}
	svc := strings.ToLower(strings.TrimSpace(service))
	if !nativeCreds[svc] {
		return nil, errOf("le test de mots de passe faibles natif gère ssh et ftp. Pour %s, pas encore", svc)
	}
	var list []string
	for _, u := range strings.Split(users, ",") {
		if u = strings.TrimSpace(u); userName.MatchString(u) {
			list = append(list, u)
		}
	}
	act := &Action{Tool: "identifiants", write: true}
	act.Title = fmt.Sprintf("Tester des mots de passe faibles sur %s (%s)", target, svc)
	act.Warnings = []string{"n'utilisez ce test que sur vos propres machines ; il essaie quelques mots de passe courants sur le service"}
	act.do = func() (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		return weakPasswords(ctx, svc, target, list)
	}
	return act, nil
}

var nativeCreds = map[string]bool{"ssh": true, "ftp": true}

func portsOK(p string) error {
	if p == "" {
		return nil
	}
	if len(p) > 200 {
		return errOf("liste de ports trop longue")
	}
	for _, part := range strings.Split(strings.TrimPrefix(strings.TrimPrefix(p, "T:"), "U:"), ",") {
		for _, n := range strings.SplitN(part, "-", 2) {
			if n == "" {
				continue
			}
			v, err := strconv.Atoi(strings.TrimSpace(n))
			if err != nil || v < 0 || v > 65535 {
				return errOf("ports invalides : une liste comme 22,80,443 ou une plage comme 1-1024")
			}
		}
	}
	return nil
}
