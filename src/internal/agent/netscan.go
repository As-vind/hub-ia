package agent

import (
	"bufio"
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Scanner réseau natif, écrit en Go : aucun outil à installer, tout est dans le binaire. Il fait
// un scan de ports « TCP connect » (il ouvre une vraie connexion, puis la ferme : rien de
// destructif), lit la bannière ou l'en-tête pour reconnaître le service et sa version, et compare
// la version à une petite liste de failles connues. Il ne reproduit pas les scripts avancés de
// nmap : la reconnaissance de CVE se fait par la version (« à confirmer »), pas par une preuve active.

type svc struct {
	port             int
	name             string
	banner           string
	product, version string
	vulns            []string
}

type scanHost struct {
	addr string
	svcs []svc
}

// ports les plus utiles, quand la personne n'en donne pas.
var commonPorts = []int{21, 22, 23, 25, 53, 80, 110, 135, 139, 143, 443, 445, 465, 587, 993, 995,
	1433, 1521, 3306, 3389, 5432, 5900, 6379, 8000, 8080, 8443, 9000, 27017}

const (
	maxAddrs = 1024 // plafond d'adresses pour une plage, pour ne pas partir trop loin
	workers  = 128
	dialTO   = 1200 * time.Millisecond
)

// scan est le point d'entrée appelé par planScan. what : machines, ports, versions, failles.
func (set Settings) scan(ctx context.Context, target, what, portsArg string) (string, error) {
	p, err := parsePrefix(target)
	if err != nil {
		return "", errOf("adresse ou plage invalide")
	}
	addrs := enumerate(p)
	if len(addrs) == 0 {
		return "", errOf("aucune adresse à examiner")
	}
	truncated := false
	if len(addrs) > maxAddrs {
		addrs, truncated = addrs[:maxAddrs], true
	}

	discover := strings.HasPrefix(what, "machine") || what == "hosts" || what == "ping"
	wantVer := strings.HasPrefix(what, "version") || what == "services" || strings.HasPrefix(what, "faille") || what == "vuln" || what == "cve"
	wantVuln := strings.HasPrefix(what, "faille") || what == "vuln" || what == "cve"

	ports := commonPorts
	if portsArg != "" {
		ports = parsePorts(portsArg)
	}
	if discover {
		ports = livePorts(ports)
	}

	hosts := sweep(ctx, addrs, ports, wantVer, discover)
	if wantVuln {
		for hi := range hosts {
			for si := range hosts[hi].svcs {
				s := &hosts[hi].svcs[si]
				matchCVE(s)
				confirmVulns(ctx, hosts[hi].addr, s) // preuve active non destructive
			}
		}
	}
	return render(target, hosts, what, wantVuln, truncated, len(addrs)), nil
}

// enumerate liste les adresses d'un préfixe (cap plus loin).
func enumerate(p netip.Prefix) []netip.Addr {
	if p.IsSingleIP() {
		return []netip.Addr{p.Addr()}
	}
	var out []netip.Addr
	a := p.Masked().Addr()
	for p.Contains(a) {
		out = append(out, a)
		if len(out) > maxAddrs {
			break
		}
		a = a.Next()
		if !a.IsValid() {
			break
		}
	}
	// pour IPv4, on laisse réseau et broadcast : un hôte peut répondre quand même sur un /24 domestique.
	return out
}

// livePorts : jeu réduit pour juste savoir si une machine répond.
func livePorts(in []int) []int {
	keep := map[int]bool{22: true, 80: true, 135: true, 139: true, 443: true, 445: true, 3389: true}
	var out []int
	for _, p := range in {
		if keep[p] {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		out = []int{80, 443, 22, 445}
	}
	return out
}

type target struct {
	addr string
	port int
}

// sweep ouvre les ports en parallèle. Pour une découverte, un seul port ouvert suffit à dire
// « machine présente ». Sinon on liste les ports ouverts, avec version si demandé.
func sweep(ctx context.Context, addrs []netip.Addr, ports []int, wantVer, discover bool) []scanHost {
	jobs := make(chan target, workers)
	var mu sync.Mutex
	found := map[string][]svc{}

	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for t := range jobs {
				if ctx.Err() != nil {
					return
				}
				conn, ok := dial(ctx, t.addr, t.port)
				if !ok {
					continue
				}
				s := svc{port: t.port, name: serviceName(t.port)}
				if wantVer && !discover {
					grab(ctx, conn, t.addr, t.port, &s)
				}
				conn.Close()
				mu.Lock()
				found[t.addr] = append(found[t.addr], s)
				mu.Unlock()
			}
		}()
	}
	for _, a := range addrs {
		host := a.String()
		for _, p := range ports {
			jobs <- target{host, p}
		}
	}
	close(jobs)
	wg.Wait()

	var out []scanHost
	for _, a := range addrs {
		svcs := found[a.String()]
		if len(svcs) == 0 {
			continue
		}
		sort.Slice(svcs, func(i, j int) bool { return svcs[i].port < svcs[j].port })
		out = append(out, scanHost{addr: a.String(), svcs: svcs})
	}
	return out
}

func dial(ctx context.Context, host string, port int) (net.Conn, bool) {
	d := net.Dialer{Timeout: dialTO}
	c, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return nil, false
	}
	return c, true
}

// grab lit la bannière ou interroge le service pour reconnaître le produit et sa version.
func grab(ctx context.Context, conn net.Conn, host string, port int, s *svc) {
	switch port {
	case 80, 8000, 8080, 9000:
		httpGrab(ctx, "http", host, port, s)
		return
	case 443, 8443:
		httpGrab(ctx, "https", host, port, s)
		return
	}
	// beaucoup de services (ssh, ftp, smtp, pop3, imap) envoient une bannière d'eux-mêmes.
	conn.SetReadDeadline(time.Now().Add(1200 * time.Millisecond))
	line, _ := bufio.NewReader(conn).ReadString('\n')
	line = clean(strings.TrimSpace(line), 200)
	if line != "" {
		s.banner = line
		s.product, s.version = parseBanner(port, line)
		return
	}
	// Rien venu : beaucoup de services sur un port non standard parlent HTTP(S). On tente.
	httpGrab(ctx, "http", host, port, s)
	if s.product == "" && s.banner == "" {
		httpGrab(ctx, "https", host, port, s)
	}
}

func httpGrab(ctx context.Context, scheme, host string, port int, s *svc) {
	cl := &http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, // on cherche la version, pas à valider le certificat
	}}
	url := fmt.Sprintf("%s://%s:%d/", scheme, host, port)
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return
	}
	req.Header.Set("User-Agent", "VsOllama")
	res, err := cl.Do(req)
	if err != nil {
		return
	}
	defer res.Body.Close()
	if server := clean(res.Header.Get("Server"), 200); server != "" {
		s.banner = server
		s.product, s.version = splitProduct(server)
	} else if pb := clean(res.Header.Get("X-Powered-By"), 200); pb != "" {
		s.banner = pb
		s.product, s.version = splitProduct(pb)
	}
	s.name = "http"
	if scheme == "https" {
		s.name = "https"
	}
}

func parseBanner(port int, line string) (string, string) {
	if strings.HasPrefix(line, "SSH-") { // SSH-2.0-OpenSSH_8.9p1 ...
		if i := strings.Index(line[4:], "-"); i >= 0 {
			i += 4
			return splitProduct(line[i+1:])
		}
	}
	return splitProduct(line)
}

// splitProduct sépare « Apache/2.4.49 (Unix) » ou « OpenSSH_8.9p1 » en produit et version.
func splitProduct(s string) (string, string) {
	s = strings.TrimSpace(s)
	for _, sep := range []string{"/", "_", " "} {
		if i := strings.Index(s, sep); i > 0 {
			name := s[:i]
			rest := strings.TrimSpace(s[i+1:])
			if v := firstVersion(rest); v != "" {
				return name, v
			}
			return name, ""
		}
	}
	return s, ""
}

var verRe = mustMatch(`[0-9]+(\.[0-9]+){1,3}[a-z]?[0-9]*`)

func firstVersion(s string) string { return verRe.FindString(s) }

func serviceName(port int) string {
	m := map[int]string{21: "ftp", 22: "ssh", 23: "telnet", 25: "smtp", 53: "dns", 80: "http",
		110: "pop3", 135: "msrpc", 139: "netbios", 143: "imap", 443: "https", 445: "smb",
		465: "smtps", 587: "smtp", 993: "imaps", 995: "pop3s", 1433: "ms-sql", 1521: "oracle",
		3306: "mysql", 3389: "rdp", 5432: "postgres", 5900: "vnc", 6379: "redis", 8080: "http",
		8443: "https", 27017: "mongodb"}
	if n, ok := m[port]; ok {
		return n
	}
	return "?"
}

func parsePorts(p string) []int {
	var out []int
	seen := map[int]bool{}
	add := func(v int) {
		if v >= 1 && v <= 65535 && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	for _, part := range strings.Split(strings.TrimPrefix(strings.TrimPrefix(p, "T:"), "U:"), ",") {
		part = strings.TrimSpace(part)
		if lo, hi, ok := strings.Cut(part, "-"); ok {
			a, _ := strconv.Atoi(strings.TrimSpace(lo))
			b, _ := strconv.Atoi(strings.TrimSpace(hi))
			if a > 0 && b >= a && b-a <= 2000 { // garde-fou : pas une plage démesurée
				for v := a; v <= b; v++ {
					add(v)
				}
			}
		} else if v, err := strconv.Atoi(part); err == nil {
			add(v)
		}
	}
	if len(out) == 0 {
		return commonPorts
	}
	return out
}
