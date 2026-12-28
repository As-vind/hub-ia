package update

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"time"
)

const (
	failed = "HUBIA_MAJ_ANNULEE" // raison transmise à l'ancienne version remise en place
	again  = "HUBIA_RELANCE"     // lancé par la mise à jour, et non par la personne
)

// Relaunched dit si cette version vient d'être lancée par la mise à jour.
func Relaunched() bool {
	defer os.Unsetenv(again)
	return os.Getenv(again) != ""
}

// Relaunch démarre la nouvelle version, une fois l'ancienne arrêtée. Si elle ne répond pas,
// l'ancienne est remise en place et repart : une mauvaise version ne bloque jamais Hub-IA.
func Relaunch(exe string, args []string, addr string, limit time.Duration) error {
	args = slices.DeleteFunc(slices.Clone(args), func(a string) bool { return a == "-open" }) // la page est déjà ouverte
	c, err := start(exe, args)
	if err == nil {
		gone := make(chan struct{})
		go func() { c.Wait(); close(gone) }()
		for end := time.Now().Add(limit); time.Now().Before(end); time.Sleep(300 * time.Millisecond) {
			if Ping(addr) != "" {
				return nil
			}
			select {
			case <-gone:
				end = time.Now()
			default:
			}
		}
		c.Process.Kill()
		<-gone
		err = errors.New("elle n'a pas démarré")
	}
	bad := exe + ".bad"
	os.Remove(bad)
	if e := errors.Join(os.Rename(exe, bad), os.Rename(exe+".old", exe)); e != nil {
		return fmt.Errorf("nouvelle version : %w ; retour à l'ancienne : %w", err, e)
	}
	os.Setenv(failed, "La nouvelle version a été retirée : "+err.Error()+". L'ancienne est revenue.")
	_, err = start(exe, args)
	return err
}

func start(exe string, args []string) (*exec.Cmd, error) {
	c := exec.Command(exe, args...)
	c.Env = append(os.Environ(), again+"=1")
	if runtime.GOOS != "windows" { // sous Windows, chaque version ouvre son propre journal
		c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	}
	return c, c.Start()
}

// Ping rend la version de Hub-IA qui répond à cette adresse, ou "".
func Ping(addr string) string { return ask(addr)["hub-ia"] }

// Ready : un Hub-IA répond à cette adresse et n'est pas en train de se fermer.
func Ready(addr string) bool {
	v := ask(addr)
	return v["hub-ia"] != "" && v[Closing] == ""
}

// Closing : clé ajoutée à la réponse de /vs/ping pendant l'arrêt.
const Closing = "fermeture"

func ask(addr string) (v map[string]string) {
	h := http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{Proxy: nil}}
	defer h.CloseIdleConnections()
	res, err := h.Get("http://" + Local(addr) + "/vs/ping")
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	json.NewDecoder(res.Body).Decode(&v)
	return v
}

// Local : « 0.0.0.0:8888 » s'écoute, mais ne se visite pas.
func Local(addr string) string {
	h, port, err := net.SplitHostPort(addr)
	if ip := net.ParseIP(h); err == nil && (h == "" || ip != nil && ip.IsUnspecified()) {
		return net.JoinHostPort("127.0.0.1", port)
	}
	return addr
}

// Clean efface l'ancien programme, encore verrouillé tant qu'il finit de se fermer, et rend
// la raison d'un éventuel retour en arrière.
func Clean(exe string) string {
	go func() {
		for range 60 {
			left := false
			for _, x := range []string{".old", ".bad", ".new"} {
				if err := os.Remove(exe + x); err != nil && !errors.Is(err, os.ErrNotExist) {
					left = true
				}
			}
			if !left {
				return
			}
			time.Sleep(time.Second)
		}
	}()
	why := os.Getenv(failed)
	os.Unsetenv(failed)
	return why
}
