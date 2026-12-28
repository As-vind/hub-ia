// Package agent prépare et exécute les actions que le modèle propose : commandes sur ce PC,
// fichiers d'un dossier, audit du réseau, serveurs par SSH. Le modèle ne fait que demander.
// Les limites sont ici, dans le code : adresses déclarées, dossier choisi, outils connus.
// Aucune action qui change ou contacte quelque chose ne part sans l'accord de la personne.
package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"

	"hub-ia/internal/savoir"
	"hub-ia/internal/web"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"
)

// Zone est une adresse, une plage ou un nom que la personne déclare pouvoir tester.
type Zone struct {
	Name string `json:"name,omitempty"`
	Addr string `json:"addr"`
}

type Server struct {
	Name string   `json:"name"`
	Host string   `json:"host"`
	Port int      `json:"port"`
	User string   `json:"user"`
	Key  string   `json:"key,omitempty"` // chemin de la clé privée ; vide : agent SSH et clés habituelles
	Keys []string `json:"keys"`          // clés publiques du serveur, vérifiées par la personne
}

type Settings struct {
	Folder  string   `json:"folder"`
	Zones   []Zone   `json:"zones"`
	Servers []Server `json:"servers"`
	Auto    bool     `json:"auto,omitempty"` // exécuter sans demander un clic à chaque action ; une commande risquée le demande toujours
}

type Agent struct {
	Data   string        // dossier privé de l'agent
	Web    *web.Client   // recherche et lecture web côté service (le PC ne visite pas les pages)
	Savoir *savoir.Store // base de connaissances locale, pour y revenir plus tard

	mu  sync.RWMutex
	set Settings
}

func Open(data string) (*Agent, error) {
	a := &Agent{Data: data}
	b, err := os.ReadFile(a.file())
	if errors.Is(err, os.ErrNotExist) {
		return a, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &a.set)
	}
	return a, err
}

func (a *Agent) file() string { return filepath.Join(a.Data, "agent.json") }

func (a *Agent) Settings() Settings {
	a.mu.RLock()
	defer a.mu.RUnlock()
	s := a.set
	s.Zones, s.Servers = slices.Clone(s.Zones), slices.Clone(s.Servers)
	return s
}

// Save vérifie les réglages venus de la page avant de les appliquer.
func (a *Agent) Save(s Settings) error {
	if s.Folder = strings.Trim(strings.TrimSpace(s.Folder), `"`); s.Folder != "" {
		if err := folderOK(s.Folder, a.Data); err != nil {
			return err
		}
		s.Folder = filepath.Clean(s.Folder)
	}
	for i, z := range s.Zones {
		addr, err := cleanZone(z.Addr)
		if err != nil {
			return err
		}
		s.Zones[i] = Zone{Name: clean(z.Name, 60), Addr: addr}
	}
	names := map[string]bool{}
	for i, v := range s.Servers {
		if v.Port == 0 {
			v.Port = 22
		}
		v.Name, v.Host, v.User = clean(v.Name, 40), strings.ToLower(strings.TrimSpace(v.Host)), strings.TrimSpace(v.User)
		if v.Name == "" {
			v.Name = v.Host
		}
		if !hostOK(v.Host) || !userName.MatchString(v.User) || v.Port < 1 || v.Port > 65535 {
			return fmt.Errorf("serveur « %s » : adresse, port ou utilisateur invalide", v.Name)
		}
		if names[v.Name] {
			return fmt.Errorf("deux serveurs s'appellent « %s »", v.Name)
		}
		if len(v.Keys) == 0 {
			return fmt.Errorf("serveur « %s » : son empreinte n'a pas été vérifiée", v.Name)
		}
		for _, k := range v.Keys {
			if _, err := Fingerprint(k); err != nil {
				return err
			}
		}
		names[v.Name] = true
		s.Servers[i] = v
	}
	b, _ := json.MarshalIndent(s, "", " ")
	if err := os.MkdirAll(a.Data, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(a.file(), b, 0o600); err != nil {
		return err
	}
	a.mu.Lock()
	a.set = s
	a.mu.Unlock()
	return nil
}

var (
	userName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.@\\-]{0,63}$`)
	hostName = regexp.MustCompile(`^(?i)[a-z0-9_](?:[a-z0-9_-]{0,62})(?:\.[a-z0-9_](?:[a-z0-9_-]{0,62}))*$`)
)

func hostOK(h string) bool {
	if _, err := netip.ParseAddr(h); err == nil {
		return !strings.Contains(h, "%")
	}
	return len(h) <= 253 && hostName.MatchString(h) && !numeric.MatchString(h)
}

// numeric : « 3232235777 » ou « 0x7f.1 » désignent une adresse sans en avoir l'air.
var numeric = regexp.MustCompile(`^(?i)(?:0x[0-9a-f]+|\d+)(?:\.(?:0x[0-9a-f]+|\d+))*$`)

func folderOK(dir, data string) error {
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() || !filepath.IsAbs(dir) {
		return errors.New("dossier de travail introuvable : donnez son chemin complet")
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	home, _ := os.UserHomeDir()
	if filepath.Dir(real) == real || real == home || holds(real, home) {
		return errors.New("choisissez un sous-dossier de travail, pas un disque ni tout votre dossier personnel")
	}
	if d, err := filepath.Abs(data); err == nil && (holds(real, d) || holds(d, real)) {
		return errors.New("ce dossier contient les données de Hub-IA")
	}
	return nil
}

func holds(dir, p string) bool {
	r, err := filepath.Rel(dir, p)
	return err == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator))
}

// cleanZone accepte un nom, une adresse ou une plage. Les plages d'Internet restent petites :
// personne n'administre un /8 depuis chez soi.
func cleanZone(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if p, err := parsePrefix(s); err == nil {
		least := 28
		if private(p.Addr()) {
			least = 16
		}
		if p.Addr().Is6() {
			least = 120
			if private(p.Addr()) {
				least = 48
			}
		}
		if p.Bits() < least {
			return "", fmt.Errorf("« %s » est trop large : /%d au plus pour ce type d'adresse", s, least)
		}
		return show(p), nil
	}
	if !hostOK(s) {
		return "", fmt.Errorf("« %s » n'est ni une adresse, ni une plage comme 192.168.1.0/24, ni un nom", s)
	}
	return s, nil
}

func parsePrefix(s string) (netip.Prefix, error) {
	if ip, err := netip.ParseAddr(s); err == nil {
		if ip.Zone() != "" {
			return netip.Prefix{}, errors.New("adresse avec interface")
		}
		ip = ip.Unmap()
		return netip.PrefixFrom(ip, ip.BitLen()), nil
	}
	p, err := netip.ParsePrefix(s)
	return p.Masked(), err
}

func show(p netip.Prefix) string {
	if p.IsSingleIP() {
		return p.Addr().String()
	}
	return p.String()
}

func private(ip netip.Addr) bool { return ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() }

// allowed dit si la cible entière est déclarée. Un nom doit être déclaré tel quel : le
// résoudre laisserait son propriétaire choisir l'adresse visée.
func (s Settings) allowed(target string) error {
	t := strings.ToLower(strings.TrimSpace(target))
	p, err := parsePrefix(t)
	for _, z := range s.Zones {
		if z.Addr == t {
			return nil
		}
		if q, e := parsePrefix(z.Addr); err == nil && e == nil && q.Bits() <= p.Bits() && q.Contains(p.Addr()) {
			return nil
		}
	}
	return fmt.Errorf("« %s » n'est pas dans les adresses déclarées. La personne peut l'ajouter dans la page Agent si elle lui appartient ou si elle a le droit de la tester", clean(target, 100))
}

var (
	ipv4   = regexp.MustCompile(`\d{1,3}(?:\.\d{1,3}){3}(?:/\d{1,2})?`)
	ipv6   = regexp.MustCompile(`(?i)[0-9a-f]{0,4}(?::[0-9a-f]{0,4}){2,7}(?:/\d{1,3})?`)
	link   = regexp.MustCompile(`(?i)\b(?:https?|ftp|ssh|smb|rdp|tcp|udp|wss?)://[^\s'"<>|;)]+`)
	tested = regexp.MustCompile(`(?i)(?:^|[\s;|&("'/\\])(nmap|zenmap|masscan|zmap|rustscan|hping3?|hydra|medusa|ncrack|crackmapexec|netexec|msf\w*|sqlmap|ettercap|bettercap|responder|mimikatz|aircrack-ng|aireplay-ng|slowloris|nikto|nuclei|wpscan)(?:\.exe|\.py)?(?:$|[\s;|&)"'])`)
	masked = regexp.MustCompile(`(?i)(?:\s-e(?:nc|ncodedcommand|c)?\s+[a-z0-9+/=]{16,}|frombase64string|base64\s+(?:-d|--decode))`)
	wipes  = regexp.MustCompile(`(?i)(?:\brm\s+-\w*[rf]|remove-item|\bdel\s|\brmdir\b|\brd\s|\berase\s|\bformat(?:-volume)?\b|clear-disk|diskpart|\bmkfs|\bdd\s+.*of=|\bshutdown\b|\breboot\b|stop-computer|restart-computer|\breg\s+delete|remove-itemproperty|bcdedit|cipher\s+/w|vssadmin|drop\s+(?:table|database)|truncate\s)`)
	alters = regexp.MustCompile(`(?i)(?:set-executionpolicy|new-netfirewallrule|set-netfirewall|netsh\s|\biptables\b|\bufw\b|\bnft\b|net\s+(?:user|localgroup)|new-localuser|\buseradd\b|\bpasswd\b|\bchmod\b|\bchown\b|\bicacls\b|\btakeown\b|set-mppreference|\bsudo\b|\brunas\b|schtasks|register-scheduledtask|\bcrontab\b|invoke-expression|\biex\b|\|\s*(?:ba|z)?sh\b)`)
	adds   = regexp.MustCompile(`(?i)(?:\b(?:winget|choco|scoop|pip3?|pipx|npm|pnpm|yarn|apt|apt-get|dnf|yum|brew|snap|cargo|gem)(?:\.exe)?\s+(?:-\S+\s+)*(?:install|add|upgrade|update|uninstall|remove|purge)\b|\bmsiexec\b|\binstall-(?:module|package|script|windowsfeature)\b|add-appxpackage|dism\s|\bdpkg\s+-i)`)
	leaves = regexp.MustCompile(`(?i)(?:invoke-webrequest|invoke-restmethod|\biwr\b|\birm\b|\bcurl\b|\bwget\b|start-bitstransfer|\bscp\b|\bsftp\b|\bftp\b|send-mailmessage|git\s+push|webclient)`)
)

// review examine une commande libre. Il refuse ce qui sort du cadre, et rend les mises en
// garde à montrer. Ce n'est pas une cage : la personne lit la commande avant d'accepter.
func (s Settings) review(cmd string) (warnings []string, err error) {
	if err := visible(cmd); err != nil {
		return nil, err
	}
	if len(cmd) > 8000 {
		return nil, errors.New("commande trop longue pour être relue : écris un fichier, puis lance-le")
	}
	if m := tested.FindStringSubmatch(cmd); m != nil {
		return nil, fmt.Errorf("« %s » ne se lance pas en commande libre. Utilise l'outil « reseau », qui vérifie les adresses", m[1])
	}
	if masked.MatchString(cmd) {
		return nil, errors.New("commande encodée : la personne ne pourrait pas la lire. Écris-la en clair")
	}
	home := func(host string) bool {
		if host == "localhost" {
			return true
		}
		if p, err := parsePrefix(host); err == nil && (p.Addr().IsLoopback() || p.Addr().IsUnspecified() && p.IsSingleIP()) {
			return true
		}
		return s.allowed(host) == nil || slices.ContainsFunc(s.Servers, func(v Server) bool { return v.Host == host })
	}
	for _, a := range append(ipv4.FindAllString(cmd, -1), ipv6.FindAllString(cmd, -1)...) {
		if _, err := parsePrefix(strings.ToLower(a)); err == nil && !home(strings.ToLower(a)) && !mask(a) {
			return nil, s.allowed(a)
		}
	}
	for _, l := range link.FindAllString(cmd, -1) {
		if u, err := url.Parse(l); err == nil && !home(strings.ToLower(u.Hostname())) {
			warnings = append(warnings, "contacte "+clean(u.Hostname(), 100)+", hors de vos adresses")
		}
	}
	if len(warnings) == 0 && leaves.MatchString(cmd) {
		warnings = append(warnings, "peut envoyer ou télécharger des données")
	}
	if wipes.MatchString(cmd) {
		warnings = append(warnings, "peut effacer des données ou arrêter la machine, sans retour possible")
	}
	if alters.MatchString(cmd) {
		warnings = append(warnings, "change des droits, des réglages du système, ou lance du code reçu")
	}
	if adds.MatchString(cmd) {
		warnings = append(warnings, "installe ou retire un programme")
	}
	return warnings, nil
}

// mask : 255.255.255.0 n'est pas une machine.
func mask(a string) bool { return strings.HasPrefix(a, "255.") }

// visible refuse les caractères qui feraient lire autre chose que ce qui sera exécuté.
func visible(s string) error {
	for _, r := range s {
		if r == '\n' || r == '\t' || r == '\r' {
			continue
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' || r == unicode.ReplacementChar {
			return fmt.Errorf("caractère invisible refusé (U+%04X)", r)
		}
	}
	return nil
}

func clean(s string, n int) string {
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

var secrets = []*regexp.Regexp{
	regexp.MustCompile(`(?s)(-----BEGIN [A-Z ]*PRIVATE KEY-----).*?(-----END [A-Z ]*PRIVATE KEY-----|$)`),
	regexp.MustCompile(`(?i)((?:password|passwd|pwd|mot de passe|mdp|secret|token|api[_-]?key|access[_-]?key)["']?\s*[:=]\s*["']?)[^\s"',;]{4,}()`),
	regexp.MustCompile(`(?i)(\b(?:bearer|basic)\s+)[a-z0-9._~+/=-]{12,}()`),
	regexp.MustCompile(`(://[^\s/:@]+:)[^\s/@]+(@)`),
	regexp.MustCompile(`()\b(?:ghp_|gho_|github_pat_|hf_|sk-|xox[bp]-|AKIA)[A-Za-z0-9_-]{12,}()`),
	regexp.MustCompile(`(?m)^([^:\s]+:)\$(?:[0-9a-z]+)\$[^:]+(:)`), // /etc/shadow
}

// Hide masque les secrets reconnaissables avant que la sortie soit enregistrée ou lue par le modèle.
func Hide(s string) string {
	for _, re := range secrets {
		s = re.ReplaceAllString(s, "${1}[masqué]${2}")
	}
	return s
}
