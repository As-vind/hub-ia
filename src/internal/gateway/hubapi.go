package gateway

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"vsollama/internal/gguf"
	"vsollama/internal/hub"
	"vsollama/internal/router"
)

// hit est un résultat de recherche, avec l'avis de VsOllama.
type hit struct {
	hub.Repo
	Kind    string `json:"kind"`         // "gguf", "safetensors" ou ""
	No      string `json:"no,omitempty"` // pourquoi il ne tournera pas
	Vision  bool   `json:"vision,omitempty"`
	Best    *offer `json:"best,omitempty"`    // la version conseillée sur ce PC
	Sizable bool   `json:"sizable,omitempty"` // les tailles se lisent dans sa fiche
}

// offer est une version téléchargeable et ce qu'elle donnerait ici.
type offer struct {
	hub.Variant
	Decision router.Decision `json:"decision"`
	Context  uint64          `json:"context"`
	Fits     bool            `json:"fits"` // la place sur le disque suffit
	Pick     bool            `json:"pick,omitempty"`
}

// tâches Hugging Face qui ne sont pas de la conversation, dites simplement.
var pipelines = map[string]string{
	"text-to-image": "crée des images", "image-to-image": "transforme des images", "text-to-video": "crée des vidéos", "image-to-video": "crée des vidéos",
	"text-to-speech": "crée de la voix", "text-to-audio": "crée du son", "automatic-speech-recognition": "transcrit la voix (VsOllama a déjà la sienne)",
	"text-classification": "classe des textes", "token-classification": "étiquette des mots", "fill-mask": "complète des mots",
	"image-classification": "classe des images", "object-detection": "repère des objets", "image-segmentation": "découpe des images",
	"depth-estimation": "estime des distances", "robotics": "pilote des robots", "time-series-forecasting": "prévoit des séries de nombres",
	"unconditional-image-generation": "crée des images", "image-to-3d": "crée des objets 3D", "text-to-3d": "crée des objets 3D",
	"tabular-classification": "classe des tableaux", "tabular-regression": "prédit des nombres", "reinforcement-learning": "joue ou agit dans un simulateur",
	"zero-shot-image-classification": "classe des images", "audio-classification": "classe des sons", "voice-activity-detection": "repère la voix"}

// verdict dit, sur la seule fiche, si un dépôt a une chance de tourner.
func (s *Server) verdict(r *hub.Repo) (kind, no string) {
	switch {
	case r.HasGGUF():
		kind = "gguf"
	case slices.Contains(r.Tags, "safetensors") || r.Safetensors != nil:
		kind = "safetensors"
	}
	if what := pipelines[r.Pipeline]; what != "" {
		return kind, "ce modèle " + what + " : il ne sait pas discuter"
	}
	if r.Library == "diffusers" {
		return kind, "ce modèle crée des images : il ne sait pas discuter"
	}
	if slices.Contains([]string{"peft", "adapter-transformers"}, r.Library) || slices.Contains(r.Tags, "lora") {
		return kind, "c'est un complément (LoRA), pas un modèle complet"
	}
	switch kind {
	case "gguf":
		if r.GGUF != nil && r.GGUF.Arch != "" {
			return kind, s.archWhy(r.GGUF.Arch)
		}
		return kind, ""
	case "safetensors":
		if q := r.Config.Quant.Method; s.Cfg.HasFormat(q) || s.Cfg.HasFormat("safetensors") {
			return kind, ""
		} else if q == "exl2" || q == "exl3" || q == "awq" || q == "gptq" || q == "bitsandbytes" || q == "mlx" {
			return kind, "format « " + q + " », prévu pour un autre logiciel : prenez sa version GGUF"
		}
		return kind, "" // colibrì tranchera d'après config.json
	}
	return "", "aucun fichier de modèle utilisable (ni GGUF, ni safetensors)"
}

// archWhy : aucun moteur installé ne connaît cette architecture ?
func (s *Server) archWhy(arch string) string {
	if arch == "t5encoder" {
		return "ce fichier sert à d'autres modèles pour lire le texte : il ne sait pas discuter"
	}
	why := s.Reg.LlamaWhy(arch)
	if why == "" || s.Reg.Tool != nil && s.Reg.Tool.CanImport(arch) {
		return ""
	}
	return why + ", et colibrì non plus"
}

func (s *Server) hubSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	text := strings.TrimSpace(q.Get("q"))
	if id, ok := hub.ParseID(text); ok { // adresse ou nom complet : directement sa fiche
		text = id
	}
	filter := ""
	if q.Get("all") == "" {
		filter = "gguf"
	}
	sort := map[string]string{"": "trendingScore", "downloads": "downloads", "recent": "lastModified"}[q.Get("sort")]
	repos, err := s.Hub.Search(r.Context(), text, filter, sort, 40)
	if err != nil {
		s.hubFail(w, r, err)
		return
	}
	out := []hit{}
	for _, x := range repos {
		h := hit{Repo: x}
		h.Kind, h.No = s.verdict(&x)
		h.Vision = x.Pipeline == "image-text-to-text" || x.Pipeline == "any-to-any"
		h.Sizable = h.No == ""
		h.Tags = nil
		out = append(out, h)
	}
	reply(w, 200, out)
}

func (s *Server) hubFail(w http.ResponseWriter, r *http.Request, err error) {
	var se *hub.StatusError
	if errors.As(err, &se) {
		s.fail(w, r, map[bool]int{true: se.Code, false: 502}[se.Code < 500], se.Error())
		return
	}
	s.fail(w, r, 502, "Hugging Face est injoignable : "+err.Error())
}

// judge calcule la décision du routeur pour une version pas encore téléchargée. info est
// l'en-tête d'une version du même dépôt : les proportions sont les mêmes d'une à l'autre.
func (s *Server) judge(v hub.Variant, info *gguf.Info) offer {
	i := *info
	k := float64(v.Size) / float64(max(info.TotalBytes, 1))
	i.TotalBytes = uint64(v.Size)
	i.ExpertBytes = min(i.TotalBytes, uint64(float64(info.ExpertBytes)*k))
	i.FFNBytes = uint64(float64(info.FFNBytes) * k)
	i.EmbeddingBytes = min(i.TotalBytes-i.ExpertBytes, uint64(float64(info.EmbeddingBytes)*k))
	mach := s.Reg.Machine()
	ctx := uint64(s.Cfg.Context)
	if ctx == 0 {
		ctx = router.ContextFor(&i, mach)
	}
	f := router.FactsOf(&i, ctx)
	f.LlamaWhy = s.Reg.LlamaWhy(i.Arch)
	f.CanMTP, f.CanCache, f.CanFlux = s.Reg.CanMTP, s.Reg.CanCache, s.Reg.CanFlux
	switch {
	case s.Reg.Tool == nil:
		f.ColibriWhy = s.Reg.ToolErr
	case !s.Reg.Tool.CanImport(i.Arch):
		f.ColibriWhy = "architecture « " + i.Arch + " » absente de sa liste"
	default:
		f.ColibriOK = true
	}
	return offer{Variant: v, Decision: router.Decide(f, mach), Context: ctx, Fits: mach.DiskFree == 0 || uint64(v.Size)+2e9 < mach.DiskFree}
}

// pick marque la version conseillée : la plus fidèle qui reste confortable, sinon la plus
// rapide de celles qui gardent une qualité correcte. Au-delà de 6,5 bits par poids, le
// gain de qualité ne se voit plus ; sous 3,2, le modèle se dégrade nettement.
func pick(os []offer, params uint64) {
	fine := func(o offer) bool {
		bits := float64(o.Size) * 8 / float64(max(params, 1))
		return params == 0 || bits >= 3.2 && bits <= 6.5
	}
	if !slices.ContainsFunc(os, func(o offer) bool { return o.Format == "gguf" && fine(o) }) {
		fine = func(offer) bool { return true } // une seule version, en 8 ou 16 bits : c'est elle
	}
	best := -1
	for _, want := range []float64{12, 6, 0} { // tok/s estimés au plus bas
		for i, o := range os {
			if o.Decision.Engine == "" || !o.Fits || o.Decision.Low < want || !fine(o) {
				continue
			}
			if best < 0 || want > 0 && o.Size > os[best].Size || want == 0 && o.Decision.Low > os[best].Decision.Low {
				best = i
			}
		}
		if best >= 0 {
			os[best].Pick = true
			return
		}
	}
}

func (s *Server) hubRepo(w http.ResponseWriter, r *http.Request) {
	id, valid := hub.ParseID(r.URL.Query().Get("id"))
	if !valid {
		s.fail(w, r, 400, "nom attendu : auteur/modèle")
		return
	}
	repo, files, err := s.Hub.Repo(r.Context(), id)
	if err != nil {
		s.hubFail(w, r, err)
		return
	}
	kind, no := s.verdict(repo)
	vs, extra := hub.Variants(id, files)
	out := map[string]any{"id": id, "sha": repo.SHA, "gated": repo.Gated, "kind": kind, "extra": extra, "vision": len(extra) > 0}
	offers := []offer{}
	ggufs := slices.DeleteFunc(slices.Clone(vs), func(v hub.Variant) bool { return v.Format != "gguf" })
	switch {
	case no != "":
	case len(ggufs) > 0:
		sample := ggufs[0]
		info, err := s.Hub.Header(r.Context(), id, repo.SHA, sample.Files)
		if err != nil {
			var se *hub.StatusError
			if errors.As(err, &se) {
				s.hubFail(w, r, err)
				return
			}
			no = "en-tête illisible : " + err.Error()
			break
		}
		out["arch"], out["params"], out["moe"], out["mtp"] = info.Arch, info.Params, info.IsMoE(), info.MTP > 0
		if no = s.archWhy(info.Arch); no == "" && info.Arch == "" {
			no = "ce GGUF ne contient pas de modèle de langage"
		}
		if no == "" {
			for _, v := range ggufs {
				offers = append(offers, s.judge(v, info))
			}
			pick(offers, info.Params)
		}
	case len(vs) > 0:
		o := offer{Variant: vs[0], Fits: true}
		if free := s.Reg.Machine().DiskFree; free > 0 {
			o.Fits = uint64(o.Size)+2e9 < free
		}
		o.Decision, no = s.judgeSafetensors(r.Context(), repo, vs[0])
		if no == "" {
			offers = append(offers, o)
		}
	default:
		no = "aucun fichier de modèle utilisable (ni GGUF, ni safetensors)"
	}
	out["offers"], out["no"] = offers, no
	if len(offers) == 0 || kind == "safetensors" {
		// Une version GGUF du même modèle, faite par quelqu'un d'autre, est presque toujours là.
		if alt, err := s.Hub.Search(r.Context(), "", "base_model:quantized:"+id, "downloads", 20); err == nil {
			list := []hit{}
			for _, x := range alt {
				if h := (hit{Repo: x}); x.HasGGUF() {
					if h.Kind, h.No = s.verdict(&x); h.No == "" {
						h.Tags = nil
						list = append(list, h)
					}
				}
			}
			out["alternatives"] = list[:min(5, len(list))]
		}
	}
	reply(w, 200, out)
}

// judgeSafetensors demande à colibrì s'il reconnaît le modèle d'après ses petits fichiers.
func (s *Server) judgeSafetensors(ctx context.Context, repo *hub.Repo, v hub.Variant) (router.Decision, string) {
	d := router.Decision{Mode: router.ModeRAM, Placement: router.Placement{RAM: uint64(v.Size)}}
	why := s.Reg.ToolErr
	if s.Reg.Tool != nil {
		tmp, err := os.MkdirTemp("", "vsollama-hf-")
		if err != nil {
			return d, err.Error()
		}
		defer os.RemoveAll(tmp)
		for _, f := range v.Files {
			if n := path.Base(f.Path); n == "config.json" || n == "model.safetensors.index.json" {
				b, err := s.Hub.Small(ctx, repo.ID, repo.SHA, f.Path)
				if err != nil {
					return d, err.Error()
				}
				os.WriteFile(filepath.Join(tmp, n), b, 0o600)
			}
		}
		if _, err := s.Reg.Tool.Recognizes(tmp); err == nil {
			d.Engine, d.Reason = router.Colibri, "famille prise en charge par colibrì, experts lus sur le disque si besoin"
			if m := s.Reg.Machine(); uint64(v.Size) > m.UsableRAM()+m.UsableVRAM() {
				d.Mode = router.ModeStream
			}
			return d, ""
		} else {
			why = err.Error()
		}
	}
	if name := s.Reg.Extra["safetensors"]; name != "" {
		d.Engine, d.Reason = name, "confié au moteur tiers "+name
		return d, ""
	}
	return d, "ce modèle n'existe ici qu'en safetensors, que llama.cpp ne lit pas ; et colibrì répond : " + why
}

// hubSuggest cherche ce qui convient à cette machine parmi les modèles les plus suivis du moment.
func (s *Server) hubSuggest(w http.ResponseWriter, r *http.Request) {
	repos, err := s.Hub.Search(r.Context(), "", "gguf", "trendingScore", 60)
	if err != nil {
		s.hubFail(w, r, err)
		return
	}
	// Les modèles du moment sont souvent trop gros : les plus téléchargés complètent pour les petits PC.
	if more, err := s.Hub.Search(r.Context(), "", "gguf", "downloads", 60); err == nil {
		for _, x := range more {
			if !slices.ContainsFunc(repos, func(o hub.Repo) bool { return o.ID == x.ID }) {
				repos = append(repos, x)
			}
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	hits := make([]*hit, len(repos))
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i, x := range repos {
		h := &hit{Repo: x, Vision: x.Pipeline == "image-text-to-text"}
		if h.Kind, h.No = s.verdict(&x); h.No != "" || x.GGUF == nil || x.Gated != false {
			continue
		}
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			repo, files, err := s.Hub.Repo(ctx, x.ID)
			if err != nil {
				return
			}
			vs, _ := hub.Variants(x.ID, files)
			vs = slices.DeleteFunc(vs, func(v hub.Variant) bool { return v.Format != "gguf" })
			if len(vs) == 0 {
				return
			}
			info, err := s.Hub.Peek(ctx, x.ID, repo.SHA, vs[0].Files[0])
			if err != nil || s.archWhy(info.Arch) != "" || strings.Contains(info.Arch, "bert") || strings.Contains(info.Arch, "embedding") {
				return
			}
			info.TotalBytes = uint64(vs[0].Size)
			if info.ExpertBytes > 0 {
				info.ExpertBytes = info.TotalBytes / 10 * 9
			}
			os := []offer{}
			for _, v := range vs {
				os = append(os, s.judge(v, info))
			}
			pick(os, x.GGUF.Params)
			for _, o := range os {
				if o.Pick && o.Decision.Low >= 4 {
					o.Files, h.Tags = nil, nil
					h.Best = &o
					hits[i] = h
				}
			}
		})
	}
	wg.Wait()
	out := []*hit{}
	for _, h := range hits {
		if h == nil {
			continue
		}
		// Un même modèle est republié par beaucoup d'auteurs : le plus téléchargé suffit.
		same := func(o *hit) bool { return o.GGUF.Arch == h.GGUF.Arch && o.GGUF.Params == h.GGUF.Params }
		if i := slices.IndexFunc(out, same); i < 0 {
			out = append(out, h)
		} else if h.Downloads > out[i].Downloads {
			out[i] = h
		}
	}
	// Les modèles fluides d'abord ; à vitesse confortable, un modèle plus grand répond mieux.
	slices.SortStableFunc(out, func(a, b *hit) int {
		if x, y := a.Best.Decision.Low >= 10, b.Best.Decision.Low >= 10; x != y {
			if x {
				return -1
			}
			return 1
		}
		return int(min(max(int64(b.GGUF.Params)-int64(a.GGUF.Params), -1), 1))
	})
	reply(w, 200, out[:min(12, len(out))])
}

func (s *Server) hubToken(w http.ResponseWriter, r *http.Request) {
	var q struct{ Token string }
	err := readJSON(w, r, &q)
	if err == nil {
		err = s.Hub.SetToken(q.Token)
	}
	if err != nil {
		s.failErr(w, r, err)
		return
	}
	reply(w, 200, map[string]bool{"token": s.Hub.HasToken()})
}

func (s *Server) download(w http.ResponseWriter, r *http.Request) {
	var q struct{ Repo, Name string }
	if err := readJSON(w, r, &q); err != nil {
		s.failErr(w, r, err)
		return
	}
	id, valid := hub.ParseID(q.Repo)
	if !valid {
		s.fail(w, r, 400, "nom attendu : auteur/modèle")
		return
	}
	// La liste des fichiers est relue ici : la page ne choisit que la version.
	repo, files, err := s.Hub.Repo(r.Context(), id)
	if err != nil {
		s.hubFail(w, r, err)
		return
	}
	vs, extra := hub.Variants(id, files)
	i := slices.IndexFunc(vs, func(v hub.Variant) bool { return v.Name == q.Name })
	if i < 0 {
		s.fail(w, r, 404, "version introuvable dans ce dépôt")
		return
	}
	v := vs[i]
	if v.Format == "gguf" {
		v.Files = append(v.Files, extra...)
	}
	job, err := s.Down.Add(id, repo.SHA, v.Name, "", v.Files)
	if err != nil {
		s.fail(w, r, 409, err.Error())
		return
	}
	reply(w, 202, map[string]string{"id": job})
}

func (s *Server) downloadAction(w http.ResponseWriter, r *http.Request) {
	var q struct{ ID string }
	err := readJSON(w, r, &q)
	if err == nil {
		switch r.PathValue("action") {
		case "pause":
			err = s.Down.Pause(q.ID)
		case "resume":
			err = s.Down.Resume(q.ID)
		case "remove":
			err = s.Down.Remove(q.ID)
		default:
			err = errors.New("action inconnue")
		}
	}
	if err != nil {
		s.fail(w, r, 400, err.Error())
		return
	}
	reply(w, 200, ok)
}
