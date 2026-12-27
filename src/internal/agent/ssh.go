package agent

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// SSH est natif (golang.org/x/crypto/ssh), compilé dans VsOllama : rien à installer. On vérifie
// toujours l'empreinte du serveur au premier contact, et jamais d'acceptation aveugle ensuite.

// Fingerprint rend l'empreinte SHA256 d'une clé publique SSH (ligne « ssh-ed25519 AAAA... »).
func Fingerprint(pub string) (string, error) {
	f := strings.Fields(strings.TrimSpace(pub))
	if len(f) < 2 || !strings.HasPrefix(f[0], "ssh-") && !strings.HasPrefix(f[0], "ecdsa-") && !strings.HasPrefix(f[0], "sk-") {
		return "", errors.New("clé publique SSH attendue, du genre « ssh-ed25519 AAAA... »")
	}
	raw, err := base64.StdEncoding.DecodeString(f[1])
	if err != nil {
		return "", errors.New("clé publique SSH illisible")
	}
	sum := sha256.Sum256(raw)
	return "SHA256:" + strings.TrimRight(base64.StdEncoding.EncodeToString(sum[:]), "="), nil
}

// ScanKeys lit la clé d'hôte qu'un serveur présente, pour que la personne vérifie l'empreinte
// avant de l'enregistrer. Lecture seule : on ne s'authentifie pas, on note juste la clé offerte.
func ScanKeys(host string, port int) ([]string, string, error) {
	if !hostOK(host) || port < 1 || port > 65535 {
		return nil, "", errors.New("adresse ou port invalide")
	}
	var seen ssh.PublicKey
	cfg := &ssh.ClientConfig{
		User:            "vsollama",
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error { seen = key; return nil },
		Timeout:         8 * time.Second,
	}
	c, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), 8*time.Second)
	if err != nil {
		return nil, "", fmt.Errorf("aucune réponse SSH de %s", clean(host, 100))
	}
	defer c.Close()
	conn, _, _, _ := ssh.NewClientConn(c, host, cfg)
	if conn != nil {
		conn.Close()
	}
	// L'authentification échoue (c'est voulu), mais la clé d'hôte a été captée pendant la poignée de main.
	if seen == nil {
		return nil, "", fmt.Errorf("%s n'a présenté aucune clé SSH lisible", clean(host, 100))
	}
	line := seen.Type() + " " + base64.StdEncoding.EncodeToString(seen.Marshal())
	fp, _ := Fingerprint(line)
	return []string{line}, seen.Type() + " " + fp, nil
}

// declaredHostKey construit le contrôle de clé d'hôte à partir des clés déclarées par la personne.
func declaredHostKey(v Server) (ssh.HostKeyCallback, error) {
	var keys []ssh.PublicKey
	for _, k := range v.Keys {
		if pk, _, _, _, err := ssh.ParseAuthorizedKey([]byte(k)); err == nil {
			keys = append(keys, pk)
		}
	}
	if len(keys) == 0 {
		return nil, errors.New("aucune clé d'hôte déclarée pour ce serveur")
	}
	return func(_ string, _ net.Addr, key ssh.PublicKey) error {
		for _, k := range keys {
			if k.Type() == key.Type() && string(k.Marshal()) == string(key.Marshal()) {
				return nil
			}
		}
		return errors.New("la clé du serveur ne correspond pas à celle que vous avez déclarée")
	}, nil
}

// authFor rend les moyens d'authentification : la clé indiquée, sinon les clés habituelles.
func authFor(v Server) []ssh.AuthMethod {
	var signers []ssh.Signer
	add := func(path string) {
		if b, err := os.ReadFile(path); err == nil {
			if s, err := ssh.ParsePrivateKey(b); err == nil {
				signers = append(signers, s)
			}
		}
	}
	if v.Key != "" {
		add(v.Key)
	} else if home, err := os.UserHomeDir(); err == nil {
		for _, name := range []string{"id_ed25519", "id_ecdsa", "id_rsa"} {
			add(filepath.Join(home, ".ssh", name))
		}
	}
	if len(signers) == 0 {
		return nil
	}
	return []ssh.AuthMethod{ssh.PublicKeys(signers...)}
}

// runSSH exécute une commande sur un serveur déclaré et rend sa sortie. L'hôte est vérifié.
func (a *Agent) runSSH(v Server, cmd string) (string, error) {
	cb, err := declaredHostKey(v)
	if err != nil {
		return "", errOf("%s", err.Error())
	}
	auth := authFor(v)
	if auth == nil {
		return "", errOf("aucune clé privée trouvée pour se connecter à %s ; indiquez son chemin", v.Name)
	}
	cfg := &ssh.ClientConfig{User: v.User, Auth: auth, HostKeyCallback: cb, Timeout: 12 * time.Second}
	cl, err := ssh.Dial("tcp", net.JoinHostPort(v.Host, strconv.Itoa(v.Port)), cfg)
	if err != nil {
		return "", errOf("connexion SSH impossible : %s", err.Error())
	}
	defer cl.Close()
	sess, err := cl.NewSession()
	if err != nil {
		return "", errOf("session SSH impossible : %s", err.Error())
	}
	defer sess.Close()
	out, err := sess.CombinedOutput(cmd)
	text := Hide(string(out))
	if err != nil {
		return text, errOf("la commande a échoué sur %s : %s", v.Name, err.Error())
	}
	return text, nil
}
