package gateway

import (
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"hub-ia/internal/hw"
)

// Un navigateur donne le nom et la taille d'un fichier déposé, jamais son emplacement.
// Hub-IA le retrouve sur le disque et l'utilise là où il est ; copier 200 Go à travers
// le navigateur n'est que le dernier recours.

type locateRequest struct {
	Path string // collé par la personne
	Name string // ou nom du fichier déposé, « dossier/fichier » pour un dossier
	Size int64
}

func (s *Server) locate(w http.ResponseWriter, r *http.Request) {
	var q locateRequest
	if err := readJSON(w, r, &q); err != nil {
		s.failErr(w, r, err)
		return
	}
	p := strings.Trim(strings.TrimSpace(q.Path), `"`) // « Copier en tant que chemin » ajoute des guillemets
	if p == "" {
		name := filepath.FromSlash(q.Name)
		if name == "" || !filepath.IsLocal(name) {
			s.fail(w, r, 400, "nom de fichier manquant")
			return
		}
		if p = search(s.places(), name, q.Size, 6*time.Second); p == "" {
			reply(w, 200, map[string]bool{"found": false})
			return
		}
		if d := filepath.Dir(name); d != "." { // un dossier déposé : c'est lui qu'on ajoute
			p = strings.TrimSuffix(p, string(filepath.Separator)+strings.SplitN(name, string(filepath.Separator), 2)[1])
		}
	} else if !filepath.IsAbs(p) {
		s.fail(w, r, 400, "donnez le chemin complet, par exemple D:\\modeles\\mon-modele.gguf")
		return
	}
	paths, err := s.Reg.AddLink(p)
	if err != nil {
		s.fail(w, r, 422, err.Error())
		return
	}
	reply(w, 200, map[string]any{"found": true, "path": p, "models": len(paths)})
}

// places : où chercher, du plus probable au plus large.
func (s *Server) places() []string {
	out := append([]string{s.Cfg.ModelsDir}, s.Cfg.OldModels...)
	for _, l := range s.Reg.Links() {
		out = append(out, filepath.Dir(l))
	}
	home, _ := os.UserHomeDir()
	for _, d := range []string{"Downloads", "Desktop", "Documents", "OneDrive/Desktop", "OneDrive/Documents", ".lmstudio/models", ".cache/lm-studio/models", ".cache/huggingface/hub", ""} {
		out = append(out, filepath.Join(home, filepath.FromSlash(d)))
	}
	return append(out, hw.Drives()...)
}

// search trouve un fichier par nom et taille exacte. Deux modèles différents de plusieurs
// Go n'ont pas le même nom et la même taille à l'octet près.
func search(roots []string, name string, size int64, limit time.Duration) string {
	end := time.Now().Add(limit)
	stop := errors.New("trouvé")
	seen := map[string]bool{}
	found := ""
	suffix := string(filepath.Separator) + name
	for _, root := range roots {
		filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if time.Now().After(end) {
				return stop
			}
			if err != nil {
				return fs.SkipDir
			}
			if d.IsDir() {
				rel, _ := filepath.Rel(root, p)
				n := strings.ToLower(d.Name())
				if seen[p] || strings.Count(rel, string(filepath.Separator)) > 4 || rel != "." && (strings.HasPrefix(n, "$") || strings.HasPrefix(n, ".git") ||
					n == "windows" || n == "program files" || n == "program files (x86)" || n == "programdata" || n == "appdata" || n == "node_modules" || n == "proc" || n == "sys") {
					return fs.SkipDir
				}
				seen[p] = true
				return nil
			}
			if len(p) < len(suffix) || !strings.EqualFold(p[len(p)-len(suffix):], suffix) {
				return nil
			}
			if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() && st.Size() == size {
				found = p
				return stop
			}
			return nil
		})
		if found != "" || time.Now().After(end) {
			break
		}
	}
	return found
}

// upload copie un modèle introuvable sur les disques (autre PC, archive ouverte...).
func (s *Server) upload(w http.ResponseWriter, r *http.Request) {
	name := filepath.FromSlash(r.URL.Query().Get("name"))
	size, _ := strconv.ParseInt(r.URL.Query().Get("size"), 10, 64)
	ext := strings.ToLower(filepath.Ext(name))
	if !filepath.IsLocal(name) || strings.ContainsAny(filepath.Base(name), `:*?"<>|`) || strings.HasPrefix(filepath.Base(name), ".") ||
		ext != ".gguf" && ext != ".safetensors" && ext != ".json" && ext != ".jinja" && ext != ".model" && ext != ".txt" {
		s.fail(w, r, 400, "fichier refusé : "+name)
		return
	}
	dest := filepath.Join(s.Cfg.ModelsDir, name)
	if st, err := os.Stat(dest); err == nil {
		msg := filepath.Base(name) + " est déjà dans le dossier"
		if st.Size() != size {
			msg += ", mais avec une autre taille : supprimez ou renommez l'ancien, puis recommencez"
		}
		s.fail(w, r, 409, msg)
		return
	}
	if free := hw.FreeSpace(s.Cfg.ModelsDir); size <= 0 || uint64(size)+2e9 > free {
		s.fail(w, r, 507, "pas assez de place sur le disque des modèles")
		return
	}
	part := dest + ".copie"
	if _, busy := s.copies.LoadOrStore(part, true); busy {
		s.fail(w, r, 409, filepath.Base(name)+" est déjà en cours de copie")
		return
	}
	defer s.copies.Delete(part)
	err := os.MkdirAll(filepath.Dir(dest), 0o755)
	var f *os.File
	if err == nil {
		f, err = os.OpenFile(part, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644) // le reste d'une copie interrompue est remplacé
	}
	if err != nil {
		s.fail(w, r, 500, err.Error())
		return
	}
	n, err := io.CopyBuffer(f, http.MaxBytesReader(w, r.Body, size), make([]byte, 4<<20))
	err = errors.Join(err, f.Close())
	if err == nil && n != size {
		err = errors.New("copie interrompue")
	}
	if err == nil {
		err = os.Rename(part, dest)
	}
	if err != nil {
		os.Remove(part)
		s.fail(w, r, 500, err.Error())
		return
	}
	s.Reg.Rescan()
	reply(w, 201, ok)
}

func (s *Server) removeModel(w http.ResponseWriter, r *http.Request) {
	var q loadRequest
	if err := readJSON(w, r, &q); err != nil {
		s.failErr(w, r, err)
		return
	}
	m := s.Reg.Get(q.Model)
	if m == nil {
		s.fail(w, r, 404, "modèle introuvable")
		return
	}
	st := s.Engines.State()
	if st.Loading == m.ID || st.Model == m.ID && st.Active > 0 {
		s.fail(w, r, 409, "ce modèle travaille : arrêtez d'abord sa réponse")
		return
	}
	if st.Model == m.ID {
		s.Engines.Unload()
	}
	if err := s.Reg.Remove(m); err != nil {
		s.fail(w, r, 500, err.Error())
		return
	}
	reply(w, 200, ok)
}
