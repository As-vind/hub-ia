// Package web cherche sur Internet sans compte ni clé, par deux services publics qui
// parlent MCP. Le PC ne visite jamais les pages lui-même : il ne reçoit que leur texte,
// ce qui ferme la porte aux scripts, aux pistages et aux adresses du réseau local.
package web

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Source est une page trouvée et ce que le modèle en a lu.
type Source struct {
	Title string `json:"title"`
	URL   string `json:"url"`
	Date  string `json:"date,omitempty"` // AAAA-MM-JJ
	Text  string `json:"text,omitempty"`
}

type Client struct {
	Exa, Parallel string // adresses des services

	http *http.Client
}

func New() *Client {
	return &Client{Exa: "https://mcp.exa.ai/mcp", Parallel: "https://search.parallel.ai/mcp",
		http: &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

var ErrOffline = errors.New("pas de connexion à Internet")

// Search rend au plus n pages. Le second service ne sert que si le premier échoue.
func (c *Client) Search(ctx context.Context, query string, n int) ([]Source, error) {
	text, err := c.call(ctx, c.Exa, "web_search_exa", map[string]any{"query": query, "numResults": n})
	list := exaResults(text)
	if len(list) == 0 && ctx.Err() == nil {
		var again error
		if text, again = c.call(ctx, c.Parallel, "web_search", map[string]any{"objective": query, "search_queries": []string{query}}); again == nil {
			list, err = parallelResults(text), nil
		}
	}
	if err != nil {
		return nil, err
	}
	return clean(list, n), nil
}

// Read rend le texte de pages dont la personne a donné l'adresse.
func (c *Client) Read(ctx context.Context, urls []string, limit int) ([]Source, error) {
	var list []Source
	var err error
	for _, u := range urls {
		text, e := c.call(ctx, c.Exa, "web_fetch_exa", map[string]any{"urls": []string{u}, "maxCharacters": limit})
		s := exaPage(text, u)
		if e != nil || s.Text == "" {
			var again error
			if text, again = c.call(ctx, c.Parallel, "web_fetch", map[string]any{"urls": []string{u}}); again == nil {
				if l := parallelResults(text); len(l) > 0 {
					s, e = l[0], nil
				}
			}
		}
		if s.Text != "" {
			list = append(list, s)
		}
		err = cmp.Or(err, e)
	}
	if len(list) > 0 {
		err = nil
	}
	return clean(list, len(list)), err
}

// call lance un outil MCP et rend son texte.
func (c *Client) call(ctx context.Context, target, tool string, args map[string]any) (string, error) {
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
	req, err := http.NewRequestWithContext(ctx, "POST", target, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	res, err := c.http.Do(req)
	if err != nil {
		var dns *net.DNSError
		var op *net.OpError
		if errors.As(err, &dns) || errors.As(err, &op) && op.Op == "dial" {
			return "", ErrOffline
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", errors.New("le service de recherche ne répond pas")
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	switch {
	case res.StatusCode == http.StatusTooManyRequests:
		return "", errors.New("trop de recherches pour le moment, le service gratuit demande d'attendre")
	case res.StatusCode != 200:
		return "", fmt.Errorf("le service de recherche a répondu %d", res.StatusCode)
	case err != nil:
		return "", errors.New("la réponse du service de recherche a été coupée")
	}
	for line := range strings.Lines(string(b)) { // JSON seul, ou flux « data: »
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "data:"))
		var m struct {
			Error  *struct{ Message string }
			Result *struct {
				IsError bool
				Content []struct{ Type, Text string }
			}
		}
		if !strings.HasPrefix(line, "{") || json.Unmarshal([]byte(line), &m) != nil {
			continue
		}
		if m.Error != nil {
			return "", errors.New("le service de recherche a refusé la demande")
		}
		if m.Result != nil {
			var out []string
			for _, p := range m.Result.Content {
				if p.Type == "text" {
					out = append(out, p.Text)
				}
			}
			if m.Result.IsError {
				return "", errors.New("le service de recherche a refusé la demande")
			}
			return strings.Join(out, "\n\n---\n\n"), nil
		}
	}
	return "", errors.New("réponse illisible du service de recherche")
}

var entry = regexp.MustCompile(`(?m)^Title: (.*)\nURL: (\S+)\n(?:Published: (.*)\n)?(?:Author: .*\n?)?(?:(?:Highlights|Text):\s*)?`)

func exaResults(t string) (out []Source) {
	at := entry.FindAllStringSubmatchIndex(t, -1)
	for i, m := range at {
		end := len(t)
		if i+1 < len(at) {
			end = at[i+1][0]
		}
		s := Source{Title: t[m[2]:m[3]], URL: t[m[4]:m[5]], Text: strings.TrimSuffix(strings.TrimSpace(t[m[1]:end]), "---")}
		if m[6] >= 0 {
			s.Date = t[m[6]:m[7]]
		}
		out = append(out, s)
	}
	return out
}

func exaPage(t, u string) Source {
	head, text, ok := strings.Cut(t, "\n\n")
	if !ok || !strings.HasPrefix(head, "# ") {
		return Source{}
	}
	s := Source{URL: u, Text: text}
	for line := range strings.Lines(head) {
		line = strings.TrimSpace(line)
		if v, ok := strings.CutPrefix(line, "# "); ok && s.Title == "" {
			s.Title = v
		} else if v, ok := strings.CutPrefix(line, "Published: "); ok {
			s.Date = v
		}
	}
	return s
}

func parallelResults(t string) (out []Source) {
	var r struct {
		Results []struct {
			URL, Title string
			Date       string `json:"publish_date"`
			Excerpts   []string
		}
	}
	if json.NewDecoder(strings.NewReader(t)).Decode(&r) != nil {
		return nil
	}
	for _, x := range r.Results {
		out = append(out, Source{Title: x.Title, URL: x.URL, Date: x.Date, Text: strings.Join(x.Excerpts, "\n")})
	}
	return out
}

func clean(in []Source, n int) (out []Source) {
	seen := map[string]bool{}
	for _, s := range in {
		u, err := url.Parse(s.URL)
		if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || seen[s.URL] || strings.TrimSpace(s.Text) == "" || len(out) == n {
			continue
		}
		seen[s.URL] = true
		s.Title = clip(cmp.Or(strings.Join(strings.Fields(s.Title), " "), u.Host), 140)
		s.Text = strings.TrimSpace(blank.ReplaceAllString(images.ReplaceAllString(links.ReplaceAllString(s.Text, "$1"), ""), "\n"))
		if len(s.Date) >= 10 && s.Date[4] == '-' {
			s.Date = s.Date[:10]
		} else {
			s.Date = ""
		}
		out = append(out, s)
	}
	return out
}

var (
	images = regexp.MustCompile(`!\[[^\]]*\](?:\([^)]*\))?`)
	links  = regexp.MustCompile(`\[([^\]\n]*)\]\([^)\n]*\)`)
	blank  = regexp.MustCompile(`\s*\n[\s.]*\n\s*`)
	public = regexp.MustCompile(`https?://[^\s<>"'«»]+`)
	inst   = regexp.MustCompile(`(?i)\[/?\s*(?:INST|SYSTEM_PROMPT|AVAILABLE_TOOLS|TOOL_CALLS|TOOL_RESULTS)\s*\]`)
)

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return strings.TrimSpace(string(r[:n-1])) + "…"
	}
	return s
}

// Inert retire d'un texte venu d'une page ce qui ressemble aux balises d'un modèle : sans
// cela, « <|im_end|> » dans une page fermerait la question et ouvrirait de faux ordres.
func Inert(s string) string {
	return strings.NewReplacer("<", "‹", ">", "›").Replace(inst.ReplaceAllString(s, ""))
}

// Addresses rend les adresses publiques écrites dans un texte, trois au plus. Une adresse
// du réseau local ou avec un mot de passe ne part jamais vers un service.
func Addresses(text string) (out []string) {
	for _, a := range public.FindAllString(text, -1) {
		a = strings.TrimRight(a, ".,;:!?)]}…*`")
		u, err := url.Parse(a)
		if err != nil || u.User != nil || !publicHost(u.Hostname()) {
			continue
		}
		if len(out) == 3 {
			break
		}
		out = append(out, a)
	}
	return out
}

func publicHost(h string) bool {
	h = strings.ToLower(strings.TrimSuffix(h, "."))
	if net.ParseIP(h) != nil || !strings.Contains(h, ".") {
		return false
	}
	last := h[strings.LastIndexByte(h, '.')+1:]
	if last == "" || last[0] >= '0' && last[0] <= '9' { // 127.1, 0x7f.1 : des adresses IP déguisées
		return false
	}
	for _, s := range []string{".local", ".localhost", ".lan", ".home", ".internal", ".intranet", ".corp", ".arpa", ".box", ".test", ".onion"} {
		if strings.HasSuffix(h, s) {
			return false
		}
	}
	return true
}
