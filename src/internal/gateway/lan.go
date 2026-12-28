package gateway

import (
	"context"
	"errors"
	"net"
	"net/http"
	"slices"
)

// Hub-IA répond aussi aux autres appareils de la maison : ils discutent et ajoutent des
// modèles. Agir sur ce PC, régler l'agent, effacer un modèle ou une conversation ne se fait que sur place :
// la page n'a pas de mot de passe, et le réseau peut accueillir des invités.

// peer rend l'adresse de l'appareil qui demande.
func peer(r *http.Request) net.IP {
	h, _, _ := net.SplitHostPort(r.RemoteAddr)
	return net.ParseIP(h)
}

func local(r *http.Request) bool { return peer(r).IsLoopback() || own(peer(r)) }

// own : ce PC, quand il se visite lui-même par son adresse sur le réseau.
func own(ip net.IP) bool {
	return ip != nil && slices.ContainsFunc(networks(), func(n *net.IPNet) bool { return n.IP.Equal(ip) })
}

func networks() (out []*net.IPNet) {
	l, _ := net.InterfaceAddrs()
	for _, a := range l {
		if n, ok := a.(*net.IPNet); ok {
			out = append(out, n)
		}
	}
	return out
}

// near refuse ce qui vient d'Internet, si la box ou le pare-feu laissait passer.
func near(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ip := peer(r); ip == nil || !home(ip, networks()) {
			http.Error(w, "Hub-IA ne répond qu'au réseau local", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func home(ip net.IP, nets []*net.IPNet) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || slices.ContainsFunc(nets, func(n *net.IPNet) bool { return n.Contains(ip) })
}

// onlyHere réserve une demande à ce PC.
func (s *Server) onlyHere(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.here(w, r) {
			h(w, r)
		}
	}
}

type awayKey struct{}

// away marque une réponse demandée depuis un autre appareil : le modèle n'agit pas sur ce PC.
func away(ctx context.Context) context.Context { return context.WithValue(ctx, awayKey{}, true) }

var errAway = errors.New("possible seulement depuis le PC où tourne Hub-IA")

// acting : la dernière réponse a commencé à agir sur ce PC.
func (s *Server) acting(id string) bool {
	c, _, err := s.Chats.Get(id)
	return err == nil && len(c.Messages) > 0 && c.Messages[len(c.Messages)-1].Agent
}

func isAway(ctx context.Context) bool { return ctx.Value(awayKey{}) != nil }

// vacant : Windows laisse écouter sur tout le réseau un port déjà pris sur 127.0.0.1. La page
// de l'autre programme s'ouvrirait alors à la place de Hub-IA.
func vacant(addr string) error {
	h, port, err := net.SplitHostPort(addr)
	if ip := net.ParseIP(h); err != nil || port == "0" || h != "" && (ip == nil || !ip.IsUnspecified()) {
		return nil
	}
	l, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		return err
	}
	return l.Close()
}

// LANAddress est l'adresse à taper sur un autre appareil ; vide si Hub-IA ne répond qu'à ce PC.
func LANAddress(l net.Addr) string {
	a, ok := l.(*net.TCPAddr)
	if !ok || !a.IP.IsUnspecified() {
		return ""
	}
	_, port, _ := net.SplitHostPort(a.String())
	// Aucun paquet n'est envoyé : le système dit seulement quelle carte réseau servirait.
	if c, err := net.Dial("udp4", "192.0.2.1:9"); err == nil {
		defer c.Close()
		return "http://" + net.JoinHostPort(c.LocalAddr().(*net.UDPAddr).IP.String(), port) + "/"
	}
	for _, n := range networks() { // réseau sans accès à Internet
		if n.IP.To4() != nil && n.IP.IsPrivate() {
			return "http://" + net.JoinHostPort(n.IP.String(), port) + "/"
		}
	}
	return "http://<adresse de ce PC>:" + port + "/"
}
