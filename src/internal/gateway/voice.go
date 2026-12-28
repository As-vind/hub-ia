package gateway

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"hub-ia/internal/config"
	"hub-ia/internal/engine"
	"hub-ia/internal/hub"
	"hub-ia/internal/hw"
)

// La voix passe par whisper.cpp, sur le processeur : la carte graphique reste entière
// pour le modèle qui répond.

const (
	whisperZip    = "https://github.com/ggml-org/whisper.cpp/releases/download/v1.9.2/whisper-bin-x64.zip"
	whisperZipSHA = "49dcc16de826f20bd53d44f947a1ae49dfa81f86cad67a64d80820cb192d674a"
	whisperRepo   = "ggerganov/whisper.cpp"
	whisperModel  = "ggml-large-v3-turbo-q5_0.bin"
	whisperFast   = "ggml-small-q5_1.bin" // quatre à cinq fois plus rapide, un peu moins sûr
	voiceJob      = "voix-whisper"
)

// voiceDir est caché dans le dossier des modèles : même disque, et ignoré par le balayage.
func (s *Server) voiceDir() string {
	d := filepath.Join(s.Cfg.ModelsDir, ".voix")
	if _, err := os.Stat(d); err != nil {
		for _, old := range s.Cfg.OldModels { // déjà installée là avant
			o := filepath.Join(old, ".voix")
			voices, _ := filepath.Glob(filepath.Join(o, "*.gguf"))
			if len(voices) > 0 || config.Find("whisper-server", o) != "" {
				return o
			}
		}
	}
	return d
}

// voiceFiles rend le plus gros modèle, le plus sûr, ou avec fast le plus petit : la page
// le demande pour une conversation à voix haute quand le gros est trop lent sur ce PC.
func (s *Server) voiceFiles(fast bool) (exe, model string) {
	exe = s.Cfg.WhisperServer
	if exe == "" {
		self, _ := os.Executable()
		exe = config.Find("whisper-server", s.voiceDir(), filepath.Join(filepath.Dir(self), "engines", "whisper"))
	}
	model = s.Cfg.WhisperModel
	if model == "" {
		var size int64
		found, _ := filepath.Glob(filepath.Join(s.voiceDir(), "*.bin"))
		for _, f := range found {
			if st, err := os.Stat(f); err == nil && (model == "" || (st.Size() > size) != fast) {
				model, size = f, st.Size()
			}
		}
	}
	return
}

func (s *Server) voiceState() map[string]any {
	exe, model := s.voiceFiles(false)
	return map[string]any{"ready": exe != "" && model != "", "engine": exe != "", "model": filepath.Base(model),
		"installable": exe != "" || runtime.GOOS == "windows" && runtime.GOARCH == "amd64"}
}

func (s *Server) transcribe(w http.ResponseWriter, r *http.Request) {
	exe, model := s.voiceFiles(r.URL.Query().Get("fast") != "")
	if exe == "" || model == "" {
		s.fail(w, r, 501, "la reconnaissance vocale n'est pas installée : cliquez sur le micro dans la page de Hub-IA")
		return
	}
	mach := s.Reg.Machine()
	sp := engine.Spec{Key: exe + "|" + model, ModelID: strings.TrimSuffix(filepath.Base(model), ".bin"), Engine: "whisper.cpp", Dir: filepath.Dir(exe), Health: "/health",
		Cmd: []string{exe, "-m", model, "--host", "127.0.0.1", "--port", "{port}", "-l", "auto", "-t", strconv.Itoa(max(2, mach.Physical*3/4)),
			"--no-gpu", "--inference-path", "/v1/audio/transcriptions"}}
	p, release, err := s.Voice.Acquire(r.Context(), sp)
	if err != nil {
		s.failErr(w, r, err)
		return
	}
	defer release(nil)
	target, _ := url.Parse(p.URL)
	r.Body = http.MaxBytesReader(w, r.Body, 2<<30)
	(&httputil.ReverseProxy{Transport: s.http.Transport, Rewrite: func(q *httputil.ProxyRequest) {
		q.SetURL(target)
		q.Out.Host = target.Host
		for _, h := range []string{"Origin", "Referer", "Cookie", "Authorization"} {
			q.Out.Header.Del(h)
		}
	}, ModifyResponse: func(res *http.Response) error {
		for h := range res.Header {
			if strings.HasPrefix(h, "Access-Control-") {
				res.Header.Del(h)
			}
		}
		return nil
	}, ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
		if r.Context().Err() == nil {
			s.fail(w, r, 502, "la transcription a échoué : "+err.Error())
		}
	}}).ServeHTTP(w, r)
}

// installVoice télécharge le moteur, dont l'empreinte est fixée ici, puis le modèle.
func (s *Server) installVoice(w http.ResponseWriter, r *http.Request) {
	s.small.Lock()
	defer s.small.Unlock()
	exe, model := s.voiceFiles(false)
	if exe == "" {
		if runtime.GOOS != "windows" || runtime.GOARCH != "amd64" {
			s.fail(w, r, 501, "sur ce système, compilez whisper.cpp et indiquez whisper_server dans hub-ia.json")
			return
		}
		if err := s.fetchWhisper(r.Context()); err != nil {
			s.fail(w, r, 502, "moteur de voix : "+err.Error())
			return
		}
	}
	if model == "" {
		repo, files, err := s.Hub.Repo(r.Context(), whisperRepo)
		if err != nil {
			s.hubFail(w, r, err)
			return
		}
		var want []hub.File
		for _, f := range files {
			if f.Path == whisperModel || f.Path == whisperFast {
				want = append(want, f)
			}
		}
		if len(want) == 2 {
			if _, err := s.Down.Add(whisperRepo, repo.SHA, voiceJob, s.voiceDir(), want); err != nil {
				s.fail(w, r, 409, err.Error())
				return
			}
			reply(w, 202, ok)
			return
		}
		s.fail(w, r, 502, whisperModel+" a disparu du dépôt "+whisperRepo)
		return
	}
	reply(w, 200, ok)
}

func (s *Server) fetchWhisper(ctx context.Context) error {
	if hw.FreeSpace(s.Cfg.ModelsDir) < 2e9 {
		return errors.New("pas assez de place sur le disque")
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", whisperZip, nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("GitHub répond %s", res.Status)
	}
	tmp, err := os.CreateTemp("", "hub-ia-whisper-*.zip")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(res.Body, 500<<20)); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != whisperZipSHA {
		return errors.New("le fichier reçu n'est pas celui attendu, rien n'a été installé")
	}
	return unzipServer(tmp.Name(), s.voiceDir())
}

// unzipServer n'extrait que whisper-server et ses bibliothèques, à plat.
func unzipServer(file, dest string) error {
	z, err := zip.OpenReader(file)
	if err != nil {
		return err
	}
	defer z.Close()
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	n := 0
	for _, f := range z.File {
		name := path.Base(f.Name)
		if l := strings.ToLower(name); !strings.HasSuffix(l, ".dll") && l != "whisper-server.exe" {
			continue
		}
		in, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.Create(filepath.Join(dest, name))
		if err == nil {
			_, err = io.Copy(out, in)
			err = errors.Join(err, out.Close())
		}
		in.Close()
		if err != nil {
			return err
		}
		n++
	}
	if n == 0 {
		return errors.New("archive vide")
	}
	return nil
}
