package gateway

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"vsollama/internal/engine"
	"vsollama/internal/router"
)

// La lecture à voix haute passe par llama-server, sur le processeur, avec un petit modèle
// de parole livré dans engines/voix : une voix française, prête sans connexion.

// speaker est un modèle de parole avec son décodeur (mmproj).
type speaker struct{ id, model, codec string }

// speakers liste la voix livrée dans engines/voix ou posée dans models/.voix, puis les
// modèles de parole que la personne a mis avec ses autres modèles.
func (s *Server) speakers() (out []speaker) {
	self, _ := os.Executable()
	for _, dir := range []string{filepath.Join(filepath.Dir(self), "engines", "voix"), s.voiceDir()} {
		var sp speaker
		found, _ := filepath.Glob(filepath.Join(dir, "*.gguf"))
		for _, f := range found {
			if strings.HasPrefix(strings.ToLower(filepath.Base(f)), "mmproj") {
				sp.codec = cmp.Or(sp.codec, f)
			} else {
				sp.model = cmp.Or(sp.model, f)
			}
		}
		if sp.model != "" && sp.codec != "" {
			out = append(out, sp)
			break
		}
	}
	for _, m := range s.Reg.List() {
		if m.Speech && m.MMProj != "" {
			out = append(out, speaker{m.ID, m.Path, m.MMProj})
		}
	}
	return out
}

var voiceName = regexp.MustCompile(`voice\.([a-z][a-z0-9_]{1,40})`)

// voices lit les noms des voix dans l'en-tête du décodeur, sans démarrer le moteur.
func voices(codec string) []string {
	f, err := os.Open(codec)
	if err != nil {
		return nil
	}
	defer f.Close()
	head, _ := io.ReadAll(io.LimitReader(f, 1<<20))
	out := []string{}
	for _, m := range voiceName.FindAllSubmatch(head, -1) {
		if n := string(m[1]); !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	slices.SortFunc(out, func(a, b string) int { // la voix d'origine française d'abord
		if (a == "estelle") != (b == "estelle") {
			return map[bool]int{true: -1, false: 1}[a == "estelle"]
		}
		return strings.Compare(a, b)
	})
	return out
}

type speechInfo struct {
	Ready  bool     `json:"ready"`
	Why    string   `json:"why,omitempty"`
	Voices []string `json:"voices,omitempty"`

	from map[string]speaker // voix -> modèle qui la porte
}

func (s *Server) speechState() speechInfo {
	st := speechInfo{from: map[string]speaker{}}
	list := s.speakers()
	switch {
	case s.Cfg.LlamaServer == "":
		st.Why = "llama.cpp n'est pas installé"
	case len(list) == 0:
		st.Why = "la voix n'est pas installée : copiez le dossier engines\\voix du zip de VsOllama à côté de vsollama.exe"
	case !engine.Caps(s.Cfg.LlamaServer, s.Reg.Machine())["--tts-voice"]:
		st.Why = "cette version de llama.cpp ne sait pas parler : prenez une version récente (b13665 ou plus)"
	default:
		st.Ready = true
	}
	for _, sp := range list {
		names := voices(sp.codec)
		if len(names) == 0 {
			names = []string{""}
		}
		for _, n := range names {
			if sp.id != "" {
				n = strings.TrimSuffix(sp.id+" / "+n, " / ")
			}
			if _, dup := st.from[n]; n != "" && !dup {
				st.from[n], st.Voices = sp, append(st.Voices, n)
			}
		}
	}
	return st
}

// speech : POST /v1/audio/speech, comme l'API d'OpenAI, en WAV ou PCM.
func (s *Server) speech(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Input, Voice   any
		ResponseFormat string `json:"response_format"`
	}
	if err := readJSON(w, r, &q); err != nil {
		s.failErr(w, r, err)
		return
	}
	text, _ := q.Input.(string)
	if strings.TrimSpace(text) == "" {
		s.fail(w, r, 400, "champ « input » vide")
		return
	}
	if q.ResponseFormat != "" && !slices.Contains([]string{"wav", "pcm", "mp3"}, q.ResponseFormat) {
		s.fail(w, r, 400, "format « "+q.ResponseFormat+" » non géré : demandez wav ou pcm")
		return
	}
	st := s.speechState()
	if !st.Ready || len(st.Voices) == 0 {
		s.fail(w, r, 501, "lecture à voix haute indisponible : "+cmp.Or(st.Why, "aucune voix"))
		return
	}
	parts := phrases(spoken(text), 280)
	if len(parts) == 0 { // rien qui se lise : du code, une image
		w.WriteHeader(204)
		return
	}
	voice, _ := q.Voice.(string)
	sp, known := st.from[voice]
	if !known { // « alloy » et les autres noms d'OpenAI
		voice = st.Voices[0]
		sp = st.from[voice]
	}
	if sp.id != "" {
		voice = strings.TrimPrefix(strings.TrimPrefix(voice, sp.id), " / ")
	}
	p, release, err := s.Speech.Acquire(r.Context(), engine.SpeechSpec(s.Cfg.LlamaServer, sp.model, sp.codec, s.Reg.Machine()))
	if err != nil {
		s.failErr(w, r, err)
		return
	}
	defer release(nil)
	var pcm bytes.Buffer
	rate, channels := 0, 0
	for i, t := range parts {
		if i > 0 {
			pcm.Write(make([]byte, rate/5*channels*2)) // un cinquième de seconde entre deux phrases
		}
		if rate, channels, err = s.utter(r.Context(), p, t, voice, &pcm); err != nil {
			if r.Context().Err() == nil {
				s.fail(w, r, 502, "la lecture a échoué : "+err.Error())
			}
			return
		}
	}
	if q.ResponseFormat == "pcm" {
		w.Header().Set("Content-Type", fmt.Sprintf("audio/pcm;rate=%d;channels=%d", rate, channels))
	} else { // « mp3 », valeur par défaut d'OpenAI, reçoit aussi du WAV : aucun encodeur ici
		w.Header().Set("Content-Type", "audio/wav")
		w.Write(wavHeader(pcm.Len(), rate, channels))
	}
	w.Write(pcm.Bytes())
}

// utter dit une phrase et ajoute ses échantillons 16 bits à out.
func (s *Server) utter(ctx context.Context, p *engine.Proc, text, voice string, out io.Writer) (rate, channels int, err error) {
	b := map[string]any{"input": text, "response_format": "pcm16", "lang": "fr"}
	if voice != "" {
		b["voice"] = voice
	}
	body, _ := json.Marshal(b)
	req, _ := http.NewRequestWithContext(ctx, "POST", p.URL+"/tts", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	authorize(req, p)
	res, err := s.http.Do(req)
	if err != nil {
		return 0, 0, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<16))
		return 0, 0, fmt.Errorf("%s : %s", router.LlamaCpp, upstreamError(b))
	}
	_, param, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	rate, _ = strconv.Atoi(param["rate"])
	channels, _ = strconv.Atoi(param["channels"])
	_, err = io.Copy(out, res.Body)
	return cmp.Or(rate, 24000), cmp.Or(channels, 1), err
}

func wavHeader(n, rate, channels int) []byte {
	var b bytes.Buffer
	le := func(v any) { binary.Write(&b, binary.LittleEndian, v) }
	b.WriteString("RIFF")
	le(uint32(36 + n))
	b.WriteString("WAVEfmt ")
	le(uint32(16))
	le([]uint16{1, uint16(channels)})
	le([]uint32{uint32(rate), uint32(rate * channels * 2)})
	le([]uint16{uint16(channels * 2), 16})
	b.WriteString("data")
	le(uint32(n))
	return b.Bytes()
}

var stop = regexp.MustCompile(`[.!?…]+[")\]]*\s+|[;:,]\s+`)

// phrases découpe un texte en morceaux d'au plus max octets, de préférence en fin de
// phrase : le modèle de parole se dégrade puis s'arrête sur un texte long.
func phrases(t string, max int) (out []string) {
	t = strings.TrimSpace(t)
	for len(t) > max {
		cut, soft := 0, 0
		for _, m := range stop.FindAllStringIndex(t[:max], -1) {
			if strings.ContainsAny(t[m[0]:m[1]], ".!?…") {
				cut = m[1]
			} else {
				soft = m[1]
			}
		}
		if cut < max/4 {
			cut = soft
		}
		if cut == 0 {
			cut = strings.LastIndexByte(t[:max], ' ') + 1
		}
		if cut == 0 {
			for cut = max; !utf8.RuneStart(t[cut]); cut-- {
			}
		}
		out = append(out, strings.TrimSpace(t[:cut]))
		t = strings.TrimSpace(t[cut:])
	}
	if t != "" {
		out = append(out, t)
	}
	return out
}
