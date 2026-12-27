package agent

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Modules d'audit natifs de VsOllama, écrits en Go : rien à installer, tout est dans le binaire.
// Deux outils de test supplémentaires, non destructifs (ouverture de connexion et requêtes GET
// seulement, aucune écriture, aucune charge d'exploitation) :
//   - tlsAudit : qualité du chiffrement TLS/SSL (protocoles anciens, certificat, expiration).
//   - webAudit : exposition d'un service web (en-têtes de sécurité, listing de dossier, chemins
//     sensibles courants laissés accessibles).
// Comme le scanner de ports, ils ne tournent que sur une adresse déclarée (vérifié par planScan).

const (
	auditAddrs   = 256 // plafond d'adresses pour un audit (plus lourd qu'un simple scan de ports)
	auditDialTO  = 4 * time.Second
	auditWeak    = "faible" // mention portée sur une trouvaille à corriger
	webBodyLimit = 4096     // on ne lit qu'un début de page, jamais la page entière
)

// enumForAudit liste les adresses d'une cible, bornées pour un audit.
func enumForAudit(target string) ([]netip.Addr, bool, error) {
	p, err := parsePrefix(target)
	if err != nil {
		return nil, false, errOf("adresse ou plage invalide")
	}
	addrs := enumerate(p)
	if len(addrs) == 0 {
		return nil, false, errOf("aucune adresse à examiner")
	}
	if len(addrs) > auditAddrs {
		return addrs[:auditAddrs], true, nil
	}
	return addrs, false, nil
}

// ---- Audit TLS / chiffrement ----

func tlsAudit(ctx context.Context, target, portsArg string) (string, error) {
	addrs, truncated, err := enumForAudit(target)
	if err != nil {
		return "", err
	}
	ports := []int{443, 8443}
	if portsArg != "" {
		ports = parsePorts(portsArg)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Audit TLS/chiffrement de %s (non destructif)\n", target)
	found := 0
	for _, a := range addrs {
		host := a.String()
		for _, port := range ports {
			if ctx.Err() != nil {
				return b.String(), nil
			}
			line := tlsOne(ctx, host, port)
			if line != "" {
				found++
				b.WriteString(line)
			}
		}
	}
	if found == 0 {
		b.WriteString("Aucun service TLS n'a répondu sur les ports testés.\n")
	}
	b.WriteString("\nNote : ces vérifications ouvrent une connexion TLS et lisent le certificat ; elles ne déchiffrent rien et ne forcent rien.\n")
	if truncated {
		fmt.Fprintf(&b, "Plage tronquée à %d adresses.\n", auditAddrs)
	}
	return b.String(), nil
}

// tlsOne teste un hôte:port : certificat (expiration, auto-signé, nom) et protocoles anciens acceptés.
func tlsOne(ctx context.Context, host string, port int) string {
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	d := &tls.Dialer{NetDialer: &net.Dialer{Timeout: auditDialTO}, Config: &tls.Config{InsecureSkipVerify: true}}
	c, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return ""
	}
	state := c.(*tls.Conn).ConnectionState()
	c.Close()

	var notes []string
	if len(state.PeerCertificates) > 0 {
		leaf := state.PeerCertificates[0]
		days := int(time.Until(leaf.NotAfter).Hours() / 24)
		switch {
		case days < 0:
			notes = append(notes, fmt.Sprintf("certificat EXPIRÉ depuis %d j (%s)", -days, auditWeak))
		case days < 30:
			notes = append(notes, fmt.Sprintf("certificat expire dans %d j", days))
		}
		if selfSigned(leaf) {
			notes = append(notes, "certificat auto-signé ("+auditWeak+")")
		}
		if err := leaf.VerifyHostname(host); err != nil && !looksLikeIP(host) {
			notes = append(notes, "le nom du certificat ne correspond pas à "+host)
		}
	}
	// protocoles anciens : un handshake réussi en TLS 1.0 ou 1.1 est une faiblesse.
	for v, name := range map[uint16]string{tls.VersionTLS10: "TLS 1.0", tls.VersionTLS11: "TLS 1.1"} {
		if oldTLSAccepted(ctx, addr, v) {
			notes = append(notes, name+" accepté ("+auditWeak+")")
		}
	}
	proto := tlsName(state.Version)
	if len(notes) == 0 {
		return fmt.Sprintf("- %s:%d — %s, certificat valide, rien à signaler\n", host, port, proto)
	}
	sort.Strings(notes)
	return fmt.Sprintf("- %s:%d — %s ; %s\n", host, port, proto, strings.Join(notes, " ; "))
}

// isTLSPort dit si le port parle TLS (un handshake aboutit). Lecture seule.
func isTLSPort(ctx context.Context, addr string) bool {
	d := &tls.Dialer{NetDialer: &net.Dialer{Timeout: auditDialTO}, Config: &tls.Config{InsecureSkipVerify: true}}
	c, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

func oldTLSAccepted(ctx context.Context, addr string, v uint16) bool {
	d := &tls.Dialer{NetDialer: &net.Dialer{Timeout: auditDialTO}, Config: &tls.Config{InsecureSkipVerify: true, MinVersion: v, MaxVersion: v}}
	c, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

func selfSigned(c *x509.Certificate) bool {
	return c.Issuer.String() == c.Subject.String()
}

func looksLikeIP(h string) bool {
	_, err := netip.ParseAddr(h)
	return err == nil
}

func tlsName(v uint16) string {
	switch v {
	case tls.VersionTLS10:
		return "TLS 1.0"
	case tls.VersionTLS11:
		return "TLS 1.1"
	case tls.VersionTLS12:
		return "TLS 1.2"
	case tls.VersionTLS13:
		return "TLS 1.3"
	}
	return "TLS ?"
}

// ---- Audit d'exposition web ----

// webPaths : chemins sensibles courants, laissés accessibles par erreur. Lecture seule (GET).
var webPaths = []string{"/robots.txt", "/.git/HEAD", "/.env", "/server-status", "/.well-known/security.txt", "/admin/", "/phpinfo.php", "/.htaccess", "/backup.zip"}

var secHeaders = map[string]string{
	"Strict-Transport-Security": "HSTS",
	"Content-Security-Policy":   "CSP",
	"X-Frame-Options":           "X-Frame-Options",
	"X-Content-Type-Options":    "X-Content-Type-Options",
}

func webAudit(ctx context.Context, target, portsArg string) (string, error) {
	addrs, truncated, err := enumForAudit(target)
	if err != nil {
		return "", err
	}
	ports := []int{80, 443, 8080, 8443}
	if portsArg != "" {
		ports = parsePorts(portsArg)
	}
	cl := &http.Client{
		Timeout:   6 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse // on ne suit pas les redirections, on lit la 1re réponse
		},
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Audit d'exposition web de %s (lecture seule, non destructif)\n", target)
	found := 0
	for _, a := range addrs {
		host := a.String()
		for _, port := range ports {
			if ctx.Err() != nil {
				return b.String(), nil
			}
			if line := webOne(ctx, cl, host, port); line != "" {
				found++
				b.WriteString(line)
			}
		}
	}
	if found == 0 {
		b.WriteString("Aucun service web n'a répondu sur les ports testés.\n")
	}
	b.WriteString("\nNote : seules des requêtes GET de lecture sont faites ; rien n'est modifié ni envoyé comme charge d'attaque. Un code 200 sur un chemin sensible ne prouve pas une intrusion, il signale un accès à vérifier.\n")
	if truncated {
		fmt.Fprintf(&b, "Plage tronquée à %d adresses.\n", auditAddrs)
	}
	return b.String(), nil
}

func webOne(ctx context.Context, cl *http.Client, host string, port int) string {
	// On reconnaît le https par un vrai handshake TLS, pas par le numéro de port : un serveur web
	// peut écouter en https sur n'importe quel port.
	scheme := "http"
	if isTLSPort(ctx, net.JoinHostPort(host, strconv.Itoa(port))) {
		scheme = "https"
	}
	base := fmt.Sprintf("%s://%s:%d", scheme, host, port)
	res, body := webGet(ctx, cl, base+"/")
	if res == nil {
		return ""
	}
	var notes []string
	if scheme == "https" {
		var miss []string
		for h, label := range secHeaders {
			if res.Header.Get(h) == "" {
				miss = append(miss, label)
			}
		}
		if len(miss) > 0 {
			sort.Strings(miss)
			notes = append(notes, "en-têtes de sécurité absents : "+strings.Join(miss, ", "))
		}
	}
	if strings.Contains(body, "Index of /") {
		notes = append(notes, "listing de dossier activé ("+auditWeak+")")
	}
	var exposed []string
	for _, p := range webPaths {
		if ctx.Err() != nil {
			break
		}
		if r, _ := webGet(ctx, cl, base+p); r != nil && r.StatusCode == 200 {
			exposed = append(exposed, p)
		}
	}
	if len(exposed) > 0 {
		notes = append(notes, "chemins accessibles (200) : "+strings.Join(exposed, ", "))
	}
	server := clean(res.Header.Get("Server"), 120)
	head := fmt.Sprintf("- %s", base)
	if server != "" {
		head += " [" + server + "]"
	}
	if len(notes) == 0 {
		return head + " — rien à signaler\n"
	}
	return head + " — " + strings.Join(notes, " ; ") + "\n"
}

// webGet fait un GET et lit un début de corps borné. Lecture seule.
func webGet(ctx context.Context, cl *http.Client, url string) (*http.Response, string) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, ""
	}
	req.Header.Set("User-Agent", "VsOllama")
	res, err := cl.Do(req)
	if err != nil {
		return nil, ""
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(res.Body, webBodyLimit))
	return res, string(data)
}
