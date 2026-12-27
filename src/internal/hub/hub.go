// Package hub cherche des modèles sur Hugging Face, dit avant tout téléchargement
// s'ils tourneront ici, et les télécharge avec reprise.
package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"vsollama/internal/gguf"
)

type Client struct {
	Base string // https://huggingface.co
	Data string // jeton et téléchargements en cours
	http *http.Client
}

func New(base, data string) *Client {
	if base == "" {
		base = "https://huggingface.co"
	}
	t := http.DefaultTransport.(*http.Transport).Clone() // suit le proxy du système s'il y en a un
	t.ResponseHeaderTimeout = 60 * time.Second
	h := &http.Client{Transport: t, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if r.URL.Host != via[0].URL.Host {
			r.Header.Del("Authorization") // le jeton n'atteint jamais le serveur de fichiers
		}
		if len(via) > 10 {
			return errors.New("trop de redirections")
		}
		return nil
	}}
	return &Client{Base: strings.TrimRight(base, "/"), Data: data, http: h}
}

func (c *Client) tokenFile() string { return filepath.Join(c.Data, "hf_token") }

func (c *Client) token() string {
	home, _ := os.UserHomeDir()
	for _, f := range []func() string{
		func() string { b, _ := os.ReadFile(c.tokenFile()); return string(b) },
		func() string { return os.Getenv("HF_TOKEN") },
		func() string {
			b, _ := os.ReadFile(filepath.Join(home, ".cache", "huggingface", "token"))
			return string(b)
		},
	} {
		if t := strings.TrimSpace(f()); t != "" {
			return t
		}
	}
	return ""
}

func (c *Client) HasToken() bool { return c.token() != "" }

// SetToken garde le jeton, lisible par ce seul compte ; vide l'efface.
func (c *Client) SetToken(t string) error {
	if t = strings.TrimSpace(t); t == "" {
		if err := os.Remove(c.tokenFile()); !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if strings.ContainsAny(t, "\r\n \t") {
		return errors.New("jeton invalide")
	}
	return os.WriteFile(c.tokenFile(), []byte(t), 0o600)
}

// StatusError : réponse HTTP qui ne changera pas en réessayant.
type StatusError struct {
	Code int
	msg  string
}

func (e *StatusError) Error() string { return e.msg }

func (c *Client) get(ctx context.Context, u string, from, to int64) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "vsollama")
	if strings.HasPrefix(u, c.Base+"/") {
		if t := c.token(); t != "" {
			req.Header.Set("Authorization", "Bearer "+t)
		}
	}
	if to > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", from, to-1))
	} else if from > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", from))
	}
	r, err := c.http.Do(req)
	if ue := (*url.Error)(nil); errors.As(err, &ue) && ctx.Err() == nil { // sans l'adresse signée, longue et illisible
		host := ""
		if x, e := url.Parse(ue.URL); e == nil {
			host = x.Host
		}
		return nil, fmt.Errorf("%s injoignable : %w", host, ue.Err)
	}
	if err != nil {
		return nil, err
	}
	if r.StatusCode == 200 || r.StatusCode == 206 {
		return r, nil
	}
	b, _ := io.ReadAll(io.LimitReader(r.Body, 4096))
	r.Body.Close()
	e := &StatusError{r.StatusCode, ""}
	switch r.StatusCode {
	case 401, 403:
		e.msg = "Hugging Face refuse l'accès : ce modèle demande d'accepter sa licence sur son site, puis d'enregistrer votre jeton dans VsOllama"
		if r.Header.Get("X-Error-Code") == "" && !strings.HasPrefix(u, c.Base+"/") {
			e.msg = "le serveur de fichiers refuse l'accès"
		}
	case 404:
		e.msg = "introuvable sur Hugging Face"
	case 429:
		e.msg = "Hugging Face demande de ralentir, réessayez dans quelques minutes"
	default:
		e.msg = fmt.Sprintf("Hugging Face répond %d %s", r.StatusCode, strings.TrimSpace(string(b)))
	}
	return nil, e
}

func (c *Client) json(ctx context.Context, u string, v any) (http.Header, error) {
	r, err := c.get(ctx, u, 0, 0)
	if err != nil {
		return nil, err
	}
	defer r.Body.Close()
	return r.Header, json.NewDecoder(io.LimitReader(r.Body, 64<<20)).Decode(v)
}

type Repo struct {
	ID        string   `json:"id"`
	SHA       string   `json:"sha,omitempty"`
	Downloads int      `json:"downloads"`
	Likes     int      `json:"likes"`
	Modified  string   `json:"lastModified"`
	Gated     any      `json:"gated"` // false, "auto" ou "manual"
	Pipeline  string   `json:"pipeline_tag"`
	Library   string   `json:"library_name"`
	Tags      []string `json:"tags"`
	GGUF      *struct {
		Arch    string `json:"architecture"`
		Params  uint64 `json:"total"`
		Context uint64 `json:"context_length"`
	} `json:"gguf"`
	Config struct {
		ModelType     string   `json:"model_type"`
		Architectures []string `json:"architectures"`
		Quant         struct {
			Method string `json:"quant_method"`
		} `json:"quantization_config"`
	} `json:"config"`
	Safetensors *struct {
		Total uint64 `json:"total"`
	} `json:"safetensors"`
}

func (r *Repo) HasGGUF() bool { return r.GGUF != nil || slices.Contains(r.Tags, "gguf") }

var idRe = regexp.MustCompile(`^[\w.-]+/[\w.-]+$`)

// ParseID accepte « auteur/modèle » ou une adresse copiée du navigateur.
func ParseID(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if u, err := url.Parse(s); err == nil && u.Host != "" {
		p := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(p) < 2 {
			return "", false
		}
		s = p[0] + "/" + p[1]
	}
	return s, idRe.MatchString(s) && !strings.Contains(s, "..")
}

const fields = "&expand[]=gguf&expand[]=downloads&expand[]=likes&expand[]=lastModified&expand[]=gated&expand[]=pipeline_tag&expand[]=library_name&expand[]=tags&expand[]=config&expand[]=safetensors"

// Search cherche des dépôts. filter : "gguf", "base_model:quantized:…" ou "".
func (c *Client) Search(ctx context.Context, q, filter, sort string, limit int) ([]Repo, error) {
	v := url.Values{"limit": {strconv.Itoa(limit)}, "sort": {sort}, "direction": {"-1"}}
	if q != "" {
		v.Set("search", q)
	}
	if filter != "" {
		v.Set("filter", filter)
	}
	out := []Repo{}
	_, err := c.json(ctx, c.Base+"/api/models?"+v.Encode()+fields, &out)
	return out, err
}

type File struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256,omitempty"`
}

var nextRe = regexp.MustCompile(`<([^>]+)>;\s*rel="next"`)

// Repo lit la fiche et la liste complète des fichiers d'un dépôt, à une révision figée.
func (c *Client) Repo(ctx context.Context, id string) (*Repo, []File, error) {
	r := &Repo{}
	if _, err := c.json(ctx, c.Base+"/api/models/"+id+"?"+strings.TrimPrefix(fields, "&")+"&expand[]=sha", r); err != nil {
		return nil, nil, err
	}
	if r.SHA == "" {
		r.SHA = "main"
	}
	files := []File{}
	next := c.Base + "/api/models/" + id + "/tree/" + url.PathEscape(r.SHA) + "?recursive=true"
	for page := 0; next != "" && page < 50; page++ {
		var es []struct {
			Type, Path string
			Size       int64
			LFS        *struct {
				OID  string
				Size int64
			}
		}
		h, err := c.json(ctx, next, &es)
		if err != nil {
			return nil, nil, err
		}
		for _, e := range es {
			if e.Type != "file" || !safePath(e.Path) {
				continue
			}
			f := File{Path: e.Path, Size: e.Size}
			if e.LFS != nil {
				f.SHA256, f.Size = e.LFS.OID, max(e.Size, e.LFS.Size)
			}
			files = append(files, f)
		}
		next = ""
		if m := nextRe.FindStringSubmatch(h.Get("Link")); m != nil && strings.HasPrefix(m[1], c.Base+"/") {
			next = m[1]
		}
	}
	return r, files, nil
}

// safePath refuse tout nom qui sortirait du dossier de destination, ou que Windows interprète.
func safePath(p string) bool {
	if p == "" || strings.ContainsAny(p, `\:*?"<>|`) || path.IsAbs(p) || path.Clean(p) != p || !filepath.IsLocal(filepath.FromSlash(p)) {
		return false
	}
	return !strings.HasPrefix(p, "../")
}

func (c *Client) fileURL(id, rev, p string) string {
	parts := strings.Split(p, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return c.Base + "/" + id + "/resolve/" + url.PathEscape(rev) + "/" + strings.Join(parts, "/")
}

// Small télécharge en mémoire un petit fichier (config.json).
func (c *Client) Small(ctx context.Context, id, rev, p string) ([]byte, error) {
	r, err := c.get(ctx, c.fileURL(id, rev, p), 0, 0)
	if err != nil {
		return nil, err
	}
	defer r.Body.Close()
	return io.ReadAll(io.LimitReader(r.Body, 8<<20))
}

// Header lit l'en-tête GGUF à distance : quelques Mo, quelle que soit la taille du modèle.
func (c *Client) Header(ctx context.Context, id, rev string, files []File) (*gguf.Info, error) {
	ctx, cancel := context.WithCancel(ctx) // coupe le transfert dès l'en-tête lu
	defer cancel()
	var parts []gguf.Part
	for _, f := range files {
		parts = append(parts, gguf.Part{Name: path.Base(f.Path), Size: uint64(f.Size), Open: func() (io.ReadCloser, error) {
			r, err := c.get(ctx, c.fileURL(id, rev, f.Path), 0, min(f.Size, 256<<20))
			if err != nil {
				return nil, err
			}
			return r.Body, nil
		}})
	}
	return gguf.Read(parts)
}

// Peek ne lit que les 256 premiers Ko.
func (c *Client) Peek(ctx context.Context, id, rev string, f File) (*gguf.Info, error) {
	r, err := c.get(ctx, c.fileURL(id, rev, f.Path), 0, min(f.Size, 256<<10))
	if err != nil {
		return nil, err
	}
	defer r.Body.Close()
	b, err := io.ReadAll(io.LimitReader(r.Body, 256<<10))
	if err != nil {
		return nil, err
	}
	return gguf.Peek(bytes.NewReader(b), uint64(f.Size))
}

// Variant est un modèle téléchargeable d'un dépôt : une quantification GGUF, ou le
// dépôt safetensors entier.
type Variant struct {
	Name   string `json:"name"`
	Format string `json:"format"`
	Quant  string `json:"quant,omitempty"`
	Size   int64  `json:"size"`
	Files  []File `json:"files"`
}

// Variants regroupe les fichiers d'un dépôt. extra rassemble ce qui accompagne tous les
// GGUF : la tour de vision (mmproj), une seule, la plus légère en 16 bits.
func Variants(id string, files []File) (vs []Variant, extra []File) {
	groups := map[string]int{}
	var st Variant
	var proj []File
	dir := func(p string) string { return path.Dir(p) }
	hasConfig := false
	for _, f := range files {
		base := strings.ToLower(path.Base(f.Path))
		switch {
		case strings.HasSuffix(base, ".gguf"):
			if strings.HasPrefix(base, "mmproj") || strings.Contains(base, "mmproj-") {
				proj = append(proj, f)
				continue
			}
			if gguf.Auxiliary(base) {
				continue
			}
			stem := strings.TrimSuffix(path.Base(f.Path), path.Ext(f.Path))
			if s, _, _, ok := gguf.SplitName(f.Path); ok {
				stem = s
			}
			k := path.Join(dir(f.Path), stem)
			i, ok := groups[k]
			if !ok {
				i = len(vs)
				groups[k] = i
				q := (&gguf.Info{Files: []string{stem + ".gguf"}}).Quant()
				vs = append(vs, Variant{Name: stem, Format: "gguf", Quant: q})
			}
			vs[i].Files = append(vs[i].Files, f)
			vs[i].Size += f.Size
		case dir(f.Path) != ".":
		case strings.HasSuffix(base, ".safetensors"):
			st.Files = append(st.Files, f)
			st.Size += f.Size
		case strings.HasSuffix(base, ".json"), strings.HasSuffix(base, ".jinja"), strings.HasSuffix(base, ".model"), base == "merges.txt", base == "vocab.txt":
			st.Files = append(st.Files, f) // jamais de .bin ni de .pt : ces formats peuvent exécuter du code
			hasConfig = hasConfig || base == "config.json"
		}
	}
	for i := range vs {
		slices.SortFunc(vs[i].Files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	}
	slices.SortStableFunc(vs, func(a, b Variant) int { return int(min(max(a.Size-b.Size, -1), 1)) })
	if st.Size > 0 && hasConfig {
		st.Name, st.Format = path.Base(id), "safetensors"
		vs = append(vs, st)
	}
	if len(proj) > 0 {
		best := proj[0]
		for _, f := range proj {
			if n := strings.ToLower(f.Path); strings.Contains(n, "f16") && !strings.Contains(n, "bf16") {
				best = f
			}
		}
		extra = []File{best}
	}
	return vs, extra
}
