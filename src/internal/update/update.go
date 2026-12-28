// Package update demande à GitHub s'il existe une version plus récente de Hub-IA et, sur
// demande seulement, remplace le programme. Rien n'est envoyé en dehors de cette question.
package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Asset est le fichier attendu dans chaque version publiée.
var Asset = map[bool]string{true: "hub-ia.exe", false: "hub-ia-" + runtime.GOOS + "-" + runtime.GOARCH}[runtime.GOOS == "windows"]

// State est ce que la page montre.
type State struct {
	Status  string    `json:"status"` // "", "checking", "available", "current", "downloading", "ready", "error"
	Latest  string    `json:"latest,omitempty"`
	Notes   string    `json:"notes,omitempty"`
	Page    string    `json:"page,omitempty"`
	Done    int64     `json:"done,omitempty"`
	Total   int64     `json:"total,omitempty"`
	Error   string    `json:"error,omitempty"`
	Checked time.Time `json:"checked,omitzero"`
}

type asset struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"` // « sha256:... », calculé par GitHub à la publication
	URL    string `json:"browser_download_url"`
}

type Updater struct {
	Repo, Version string
	Exe           string // programme à remplacer
	Restart       func() // arrêt propre, puis Relaunch
	API, Site     string // vides : GitHub ; remplacés dans les tests

	mu   sync.Mutex
	st   State
	file asset
}

func (u *Updater) State() State {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.st
}

// Fail montre pourquoi la dernière mise à jour a été annulée.
func (u *Updater) Fail(msg string) { u.set(func(s *State) { s.Status, s.Error = "error", msg }) }

func (u *Updater) set(f func(*State)) {
	u.mu.Lock()
	f(&u.st)
	u.mu.Unlock()
}

// Loop vérifie peu après le démarrage, puis une fois par jour.
func (u *Updater) Loop(ctx context.Context) {
	for wait := 20 * time.Second; ; wait = 24 * time.Hour {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		if err := u.Check(ctx); err != nil {
			slog.Info("vérification de mise à jour", "err", err) // PC hors ligne : sans importance
		}
	}
}

var repoName = regexp.MustCompile(`^[A-Za-z0-9-]+/[A-Za-z0-9._-]+$`)

func (u *Updater) Check(ctx context.Context) error {
	u.mu.Lock()
	if u.st.Status == "checking" || u.st.Status == "downloading" || u.st.Status == "ready" {
		u.mu.Unlock()
		return nil
	}
	old := u.st
	u.st.Status = "checking"
	u.mu.Unlock()
	next, file, err := u.latest(ctx)
	u.mu.Lock()
	defer u.mu.Unlock()
	if err != nil {
		if u.st = old; old.Status != "available" { // une version déjà vue reste proposée
			u.st.Status, u.st.Error = "error", err.Error()
		}
		return err
	}
	u.st, u.file = next, file
	return nil
}

func (u *Updater) latest(ctx context.Context) (s State, file asset, err error) {
	if !repoName.MatchString(u.Repo) {
		return s, file, errors.New("aucun dépôt GitHub configuré (update_repo)")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	res, err := get(ctx, or(u.API, "https://api.github.com")+"/repos/"+u.Repo+"/releases/latest")
	if err != nil {
		return s, file, errors.New("GitHub est injoignable : vérifiez la connexion Internet")
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 200:
	case 404:
		return s, file, errors.New("aucune version publiée sur github.com/" + u.Repo + " (ou dépôt privé)")
	case 403, 429:
		return s, file, errors.New("GitHub limite les demandes : réessayez dans une heure")
	default:
		return s, file, errors.New("GitHub répond " + res.Status)
	}
	var rel struct {
		Tag    string  `json:"tag_name"`
		Body   string  `json:"body"`
		Assets []asset `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&rel); err != nil {
		return s, file, fmt.Errorf("réponse de GitHub illisible : %w", err)
	}
	s = State{Status: "current", Latest: strings.TrimPrefix(rel.Tag, "v"), Checked: time.Now()}
	if !Newer(s.Latest, u.Version) {
		return s, file, nil
	}
	s.Status, s.Notes = "available", rel.Body
	s.Page = or(u.Site, "https://github.com") + "/" + u.Repo + "/releases/tag/" + url.PathEscape(rel.Tag)
	for _, a := range rel.Assets {
		if a.Name == Asset {
			file, s.Total = a, a.Size
		}
	}
	return s, file, nil
}

func get(ctx context.Context, link string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", link, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "hub-ia")
	return http.DefaultClient.Do(req)
}

var number = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)$`)

// Newer compare deux versions « 2.1.0 ». Une version d'essai (« 2.2.0-beta ») n'est jamais proposée.
func Newer(a, b string) bool {
	x, y := number.FindStringSubmatch(a), number.FindStringSubmatch(b)
	if x == nil || y == nil {
		return false
	}
	for i := 1; i < 4; i++ {
		n, _ := strconv.Atoi(x[i])
		m, _ := strconv.Atoi(y[i])
		if n != m {
			return n > m
		}
	}
	return false
}

// Apply télécharge et contrôle la version annoncée, la met en place, puis demande le redémarrage.
func (u *Updater) Apply() error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.st.Status == "downloading" || u.st.Status == "ready" {
		return errors.New("mise à jour déjà en cours")
	}
	f := u.file
	switch {
	case u.st.Latest == "" || !Newer(u.st.Latest, u.Version):
		return errors.New("aucune mise à jour à installer")
	case f.Name == "" || !strings.HasPrefix(f.Digest, "sha256:") || f.Size <= 0:
		return errors.New("cette version n'a pas de programme vérifiable : installez-la depuis sa page GitHub")
	case !strings.HasPrefix(f.URL, or(u.Site, "https://github.com")+"/"+u.Repo+"/releases/download/"):
		return errors.New("adresse de téléchargement inattendue : mise à jour refusée")
	}
	u.st.Status, u.st.Error, u.st.Done = "downloading", "", 0
	go func() {
		err := u.fetch(f)
		if err == nil {
			err = swap(u.Exe)
		}
		if err != nil {
			os.Remove(u.Exe + ".new")
			slog.Warn("mise à jour", "err", err)
			u.Fail("Mise à jour annulée, rien n'a changé : " + err.Error())
			return
		}
		u.set(func(s *State) { s.Status = "ready" })
		slog.Info("mise à jour en place, redémarrage", "version", u.State().Latest)
		time.Sleep(1500 * time.Millisecond) // la page a le temps de l'afficher
		u.Restart()
	}()
	return nil
}

func (u *Updater) fetch(f asset) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	out, err := os.OpenFile(u.Exe+".new", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return fmt.Errorf("impossible d'écrire dans %s : %w", filepath.Dir(u.Exe), err)
	}
	defer out.Close()
	res, err := get(ctx, f.URL)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return errors.New("GitHub répond " + res.Status)
	}
	idle := time.AfterFunc(time.Minute, cancel) // connexion muette
	defer idle.Stop()
	h, body, buf, n := sha256.New(), io.LimitReader(res.Body, f.Size+1), make([]byte, 256<<10), int64(0)
	for {
		k, err := body.Read(buf)
		if k > 0 {
			idle.Reset(time.Minute)
			if _, err := out.Write(buf[:k]); err != nil {
				return err
			}
			h.Write(buf[:k])
			n += int64(k)
			u.set(func(s *State) { s.Done = n })
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("téléchargement coupé : %w", err)
		}
	}
	if n != f.Size || "sha256:"+hex.EncodeToString(h.Sum(nil)) != f.Digest {
		return errors.New("le fichier reçu n'est pas celui publié")
	}
	return errors.Join(out.Sync(), out.Close())
}

// swap : Windows interdit d'écraser un programme en marche, mais pas de le renommer.
func swap(exe string) error {
	if err := os.Remove(exe + ".old"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Rename(exe, exe+".old"); err != nil {
		return err
	}
	if err := os.Rename(exe+".new", exe); err != nil {
		return errors.Join(err, os.Rename(exe+".old", exe))
	}
	return nil
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
