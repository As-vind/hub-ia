package agent

import (
	"context"
	"fmt"
	"net"
	"net/textproto"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// Test de mots de passe faibles, natif. But défensif : montrer qu'un service accepte un mot de
// passe courant, sur UNE machine de la personne. On s'arrête au premier trouvé, et on ne révèle
// jamais le mot de passe en clair. Liste courte et prudente, pas une vraie attaque par dictionnaire.

var weakList = []string{"admin", "password", "123456", "root", "toor", "motdepasse",
	"azerty", "12345678", "changeme", "qwerty", "000000"}

func weakPasswords(ctx context.Context, service, host string, users []string) (string, error) {
	if len(users) == 0 {
		users = []string{"root", "admin"}
	}
	tried := 0
	for _, u := range users {
		for _, p := range weakList {
			if ctx.Err() != nil {
				return "", errOf("test interrompu")
			}
			tried++
			ok, err := tryLogin(ctx, service, host, u, p)
			if err != nil && tried == 1 {
				return "", err // service injoignable d'emblée
			}
			if ok {
				return fmt.Sprintf("⚠ Un mot de passe faible fonctionne sur %s (%s), pour l'utilisateur « %s ». Changez-le tout de suite pour un mot de passe long et unique. (Le mot de passe n'est pas écrit ici.)", host, service, u), nil
			}
		}
	}
	return fmt.Sprintf("Aucun mot de passe faible trouvé sur %s (%s) parmi %d essais. C'est bon signe, mais ce test ne couvre qu'une courte liste.", host, service, tried), nil
}

func tryLogin(ctx context.Context, service, host, user, pass string) (bool, error) {
	switch service {
	case "ssh":
		return trySSH(host, user, pass)
	case "ftp":
		return tryFTP(ctx, host, user, pass)
	}
	return false, errOf("service non géré")
}

func trySSH(host, user, pass string) (bool, error) {
	cfg := &ssh.ClientConfig{User: user, Auth: []ssh.AuthMethod{ssh.Password(pass)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), Timeout: 6 * time.Second} // test sur sa propre machine
	cl, err := ssh.Dial("tcp", net.JoinHostPort(host, "22"), cfg)
	if err != nil {
		if strings.Contains(err.Error(), "unable to authenticate") || strings.Contains(err.Error(), "no supported methods") {
			return false, nil
		}
		return false, errOf("SSH injoignable sur %s : %s", host, err.Error())
	}
	cl.Close()
	return true, nil
}

func tryFTP(ctx context.Context, host, user, pass string) (bool, error) {
	d := net.Dialer{Timeout: 6 * time.Second}
	c, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, "21"))
	if err != nil {
		return false, errOf("FTP injoignable sur %s", host)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(8 * time.Second))
	t := textproto.NewConn(c)
	if _, _, err := t.ReadResponse(220); err != nil {
		return false, errOf("pas un service FTP")
	}
	t.Cmd("USER %s", user)
	t.ReadResponse(331)
	id, _ := t.Cmd("PASS %s", pass)
	t.StartResponse(id)
	code, _, _ := t.ReadResponse(0)
	t.EndResponse(id)
	return code == 230, nil
}
