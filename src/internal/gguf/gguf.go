// Package gguf lit l'en-tête d'un fichier GGUF (métadonnées + index des tenseurs)
// sans toucher aux poids : quelques Mo lus, même pour un modèle de 500 Go.
//
// Format : https://github.com/ggml-org/ggml/blob/master/docs/gguf.md
package gguf

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// ErrTruncated signale un fichier plus court que ce que son en-tête annonce :
// en pratique, une copie ou un téléchargement encore en cours.
var ErrTruncated = errors.New("fichier GGUF incomplet (copie en cours ?)")

const (
	maxString = 64 << 20 // un chat_template ou un token ne dépasse jamais cela
	maxItems  = 1 << 24
)

// PartError : une partie d'un modèle découpé est absente. C'est aussi un ErrTruncated.
type PartError struct{ Part, Total int }

func (e *PartError) Error() string {
	return fmt.Sprintf("%v : partie %d/%d absente", ErrTruncated, e.Part, e.Total)
}
func (e *PartError) Unwrap() error { return ErrTruncated }

// Info est ce que le routeur a besoin de savoir d'un modèle.
type Info struct {
	Version         uint32   `json:"version"`
	Arch            string   `json:"arch"`
	Name            string   `json:"name,omitempty"`
	Tokenizer       string   `json:"tokenizer,omitempty"`
	FileType        string   `json:"file_type,omitempty"`
	Layers          uint64   `json:"layers,omitempty"`
	ContextLength   uint64   `json:"context_length,omitempty"`
	Embedding       uint64   `json:"embedding,omitempty"`
	Heads           uint64   `json:"heads,omitempty"`
	HeadsKV         uint64   `json:"heads_kv,omitempty"`
	HeadDim         uint64   `json:"head_dim,omitempty"`
	Experts         uint64   `json:"experts,omitempty"`      // experts par couche
	ExpertsUsed     uint64   `json:"experts_used,omitempty"` // experts activés par token
	Params          uint64   `json:"params,omitempty"`
	TotalBytes      uint64   `json:"total_bytes"`         // tous les poids
	ExpertBytes     uint64   `json:"expert_bytes"`        // experts routés seulement
	EmbeddingBytes  uint64   `json:"embedding_bytes"`     // table d'entrée : une seule ligne lue par token
	FFNBytes        uint64   `json:"ffn_bytes,omitempty"` // blocs FFN denses, déplaçables un par un en RAM
	MTP             uint64   `json:"mtp,omitempty"`       // couches de prédiction multi-tokens livrées dans le fichier
	HasChatTemplate bool     `json:"has_chat_template"`
	Thinks          bool     `json:"thinks,omitempty"` // son gabarit prévoit une phase de réflexion
	BitNet          bool     `json:"bitnet,omitempty"` // type I2_S (36), propre au fork de bitnet.cpp
	Files           []string `json:"files"`
}

// IsMoE dit si le modèle a des experts routés (et donc quelque chose à streamer).
func (i *Info) IsMoE() bool { return i.Experts > 0 && i.ExpertsUsed > 0 && i.ExpertBytes > 0 }

// ActiveBytes estime les octets de poids lus pour produire un token.
func (i *Info) ActiveBytes() (dense, experts float64) {
	dense = float64(i.TotalBytes - i.ExpertBytes - i.EmbeddingBytes)
	if i.IsMoE() {
		experts = float64(i.ExpertBytes) * float64(i.ExpertsUsed) / float64(i.Experts)
	}
	return
}

// KVBytes estime le cache KV en f16 pour un contexte donné (borne haute : MLA,
// fenêtres glissantes et couches récurrentes en consomment moins).
func (i *Info) KVBytes(ctx uint64) uint64 {
	hd := i.HeadDim
	if hd == 0 && i.Heads > 0 {
		hd = i.Embedding / i.Heads
	}
	kv := i.HeadsKV
	if kv == 0 {
		kv = i.Heads
	}
	return 2 * 2 * i.Layers * kv * hd * ctx
}

// Quant donne le libellé de quantification : le nom du fichier d'abord (il
// distingue les mélanges dynamiques), le code general.file_type ensuite.
var quantRe = regexp.MustCompile(`(?i)(?:^|[-_.])((?:UD-)?(?:I?Q\d(?:_[0-9KSMLXN]+)*|TQ\d_0|BF16|F16|F32|MXFP4))(?:[-_.]|$)`)

func (i *Info) Quant() string {
	if len(i.Files) > 0 {
		if m := quantRe.FindStringSubmatch(strings.TrimSuffix(filepath.Base(i.Files[0]), ".gguf")); m != nil {
			return strings.ToUpper(m[1])
		}
	}
	return i.FileType
}

var splitRe = regexp.MustCompile(`^(.*)-(\d{5})-of-(\d{5})\.gguf$`)

// SplitName décompose "nom-00001-of-00003.gguf".
func SplitName(path string) (stem string, part, total int, ok bool) {
	m := splitRe.FindStringSubmatch(filepath.Base(path))
	if m == nil {
		return "", 0, 0, false
	}
	part, _ = strconv.Atoi(m[2])
	total, _ = strconv.Atoi(m[3])
	return m[1], part, total, true
}

// Parts liste les fichiers d'un modèle, dans l'ordre. Une partie absente donne ErrTruncated.
func Parts(first string) ([]string, error) {
	stem, _, total, ok := SplitName(first)
	if !ok {
		return []string{first}, nil
	}
	if total < 1 || total > 10000 {
		return nil, fmt.Errorf("découpage GGUF invalide : %s", filepath.Base(first))
	}
	out := make([]string, total)
	for n := range total {
		out[n] = filepath.Join(filepath.Dir(first), fmt.Sprintf("%s-%05d-of-%05d.gguf", stem, n+1, total))
		if _, err := os.Stat(out[n]); err != nil {
			return nil, &PartError{n + 1, total}
		}
	}
	return out, nil
}

// Open lit l'en-tête du modèle dont first est le fichier (ou la première partie).
func Open(first string) (*Info, error) {
	parts, err := Parts(first)
	if err != nil {
		return nil, err
	}
	info := &Info{Files: parts}
	kv := map[string]any{}
	for n, p := range parts {
		h, err := readHeader(p)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", filepath.Base(p), err)
		}
		if n == 0 {
			info.Version = h.version
			kv = h.kv
		}
		info.addTensors(h.tensors)
	}
	info.fill(kv)
	return info, nil
}

// thinking : les balises que les modèles à réflexion ouvrent avant leur réponse.
var thinking = regexp.MustCompile(`(?i)enable_thinking|reasoning_content|<\|?think(?:ing)?\|?>|\[THINK\]|<\|channel\|>`)

func (i *Info) fill(kv map[string]any) {
	i.Arch = str(kv["general.architecture"])
	i.Name = str(kv["general.name"])
	i.Tokenizer = str(kv["tokenizer.ggml.model"])
	i.HasChatTemplate = str(kv["tokenizer.chat_template"]) != ""
	i.Thinks = thinking.MatchString(str(kv["tokenizer.chat_template"]))
	if ft, ok := kv["general.file_type"]; ok {
		i.FileType = fmt.Sprintf("ftype %d", num(ft))
	}
	a := func(k string) uint64 { return num(kv[i.Arch+"."+k]) }
	i.Layers = a("block_count")
	i.ContextLength = a("context_length")
	i.Embedding = a("embedding_length")
	i.Heads = a("attention.head_count")
	i.HeadsKV = a("attention.head_count_kv")
	i.HeadDim = a("attention.key_length")
	i.Experts = a("expert_count")
	i.ExpertsUsed = a("expert_used_count")
	i.MTP = a("nextn_predict_layers")
}

// Les experts routés portent le suffixe _exps (llama.cpp) ; _shexp (expert partagé)
// est lu à chaque token et compte donc comme dense.
var expertRe = regexp.MustCompile(`\.ffn_[a-z_]+_exps\.`)

var ffnRe = regexp.MustCompile(`\.ffn_(?:gate|up|down)\.weight$`)

func (i *Info) addTensors(ts []tensor) {
	for _, t := range ts {
		i.TotalBytes += t.size
		i.Params += t.elems
		i.BitNet = i.BitNet || t.typ == 36
		switch {
		case expertRe.MatchString(t.name):
			i.ExpertBytes += t.size
		case ffnRe.MatchString(t.name):
			i.FFNBytes += t.size
		case t.name == "token_embd.weight" || t.name == "per_layer_token_embd.weight":
			i.EmbeddingBytes += t.size
		}
	}
}

type tensor struct {
	name        string
	offset      uint64
	size, elems uint64
	typ         uint32
}

type header struct {
	version uint32
	kv      map[string]any
	tensors []tensor
}

type reader struct {
	r   *bufio.Reader
	pos uint64
	max uint64 // taille du fichier : aucune longueur lue ne peut la dépasser
}

func (r *reader) read(n uint64) ([]byte, error) {
	if n > maxString || n > r.max-min(r.pos, r.max) {
		return nil, ErrTruncated
	}
	b := make([]byte, n)
	m, err := io.ReadFull(r.r, b)
	r.pos += uint64(m)
	if err != nil {
		return nil, ErrTruncated
	}
	return b, nil
}

func (r *reader) skip(n uint64) error {
	if n > r.max-min(r.pos, r.max) {
		return ErrTruncated
	}
	for n > 0 {
		step := int(min(n, 1<<30))
		m, err := r.r.Discard(step)
		r.pos += uint64(m)
		if err != nil {
			return ErrTruncated
		}
		n -= uint64(m)
	}
	return nil
}

func (r *reader) u32() (uint32, error) {
	b, err := r.read(4)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint32(b), nil
}

func (r *reader) u64() (uint64, error) {
	b, err := r.read(8)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint64(b), nil
}

func (r *reader) str() (string, error) {
	n, err := r.u64()
	if err != nil {
		return "", err
	}
	b, err := r.read(n)
	return string(b), err
}

// Taille des types scalaires GGUF, indexée par code (8 = chaîne, 9 = tableau).
var scalarSize = [...]uint64{0: 1, 1: 1, 2: 2, 3: 2, 4: 4, 5: 4, 6: 4, 7: 1, 8: 0, 9: 0, 10: 8, 11: 8, 12: 8}

func (r *reader) value(typ uint32, depth int) (any, error) {
	switch {
	case typ == 8:
		return r.str()
	case typ == 9:
		if depth > 8 {
			return nil, errors.New("tableaux GGUF trop imbriqués")
		}
		et, err := r.u32()
		if err != nil {
			return nil, err
		}
		n, err := r.u64()
		if err != nil {
			return nil, err
		}
		if n > maxItems {
			return nil, fmt.Errorf("tableau GGUF de %d éléments : en-tête corrompu", n)
		}
		// Les tableaux sont surtout le vocabulaire : on n'en garde que les petits
		// tableaux de nombres (ex. head_count_kv par couche).
		if et != 8 && et != 9 {
			if int(et) >= len(scalarSize) {
				return nil, fmt.Errorf("type GGUF inconnu : %d", et)
			}
			if n > 4096 {
				return nil, r.skip(n * scalarSize[et])
			}
			out := make([]any, n)
			for i := range out {
				if out[i], err = r.value(et, depth+1); err != nil {
					return nil, err
				}
			}
			return out, nil
		}
		for range n {
			if et == 8 {
				l, err := r.u64()
				if err != nil {
					return nil, err
				}
				if err := r.skip(l); err != nil {
					return nil, err
				}
			} else if _, err := r.value(et, depth+1); err != nil {
				return nil, err
			}
		}
		return nil, nil
	case int(typ) < len(scalarSize):
		b, err := r.read(scalarSize[typ])
		if err != nil {
			return nil, err
		}
		return scalar(typ, b), nil
	}
	return nil, fmt.Errorf("type GGUF inconnu : %d", typ)
}

func scalar(typ uint32, b []byte) any {
	le := binary.LittleEndian
	switch typ {
	case 0:
		return uint64(b[0])
	case 1:
		return int64(int8(b[0]))
	case 2:
		return uint64(le.Uint16(b))
	case 3:
		return int64(int16(le.Uint16(b)))
	case 4:
		return uint64(le.Uint32(b))
	case 5:
		return int64(int32(le.Uint32(b)))
	case 6:
		return float64(math.Float32frombits(le.Uint32(b)))
	case 7:
		return b[0] != 0
	case 10:
		return le.Uint64(b)
	case 11:
		return int64(le.Uint64(b))
	default:
		return math.Float64frombits(le.Uint64(b))
	}
}

func readHeader(path string) (*header, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	return parseHeader(f, uint64(st.Size()))
}

// Fields rend les métadonnées brutes d'un fichier d'accompagnement (mmproj).
func Fields(path string) (map[string]any, error) {
	h, err := readHeader(path)
	if err != nil {
		return nil, err
	}
	return h.kv, nil
}

// Part est un fichier GGUF lu ailleurs que sur le disque (Hugging Face).
type Part struct {
	Name string
	Size uint64
	Open func() (io.ReadCloser, error)
}

// Read fait comme Open à partir de flux : seul l'en-tête de chaque partie est lu.
func Read(parts []Part) (*Info, error) {
	info := &Info{}
	kv := map[string]any{}
	for n, p := range parts {
		rc, err := p.Open()
		if err != nil {
			return nil, err
		}
		h, err := parseHeader(rc, p.Size)
		rc.Close()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p.Name, err)
		}
		if n == 0 {
			info.Version, kv = h.version, h.kv
		}
		info.Files = append(info.Files, p.Name)
		info.addTensors(h.tensors)
	}
	info.fill(kv)
	return info, nil
}

// Peek lit les clés placées avant le vocabulaire, à partir du seul début du fichier
// (256 Ko suffisent) : assez pour savoir si un modèle est un MoE et ce que pèse son contexte.
func Peek(src io.Reader, size uint64) (*Info, error) {
	h, err := parseHeader(src, size)
	if h == nil || str(h.kv["general.architecture"]) == "" {
		if err == nil {
			err = errors.New("architecture absente")
		}
		return nil, err
	}
	i := &Info{Version: h.version, TotalBytes: size}
	i.fill(h.kv)
	if i.Experts > 0 && i.ExpertsUsed > 0 {
		i.ExpertBytes = size / 10 * 9 // ordre de grandeur, remplacé par la valeur exacte dans la fiche du modèle
	}
	return i, nil
}

func parseHeader(src io.Reader, size uint64) (*header, error) {
	r := &reader{r: bufio.NewReaderSize(src, 1<<20), max: size}
	magic, err := r.read(4)
	if err != nil {
		return nil, err
	}
	if string(magic) != "GGUF" {
		if string(magic) == "\x00\x00\x00\x00" {
			return nil, ErrTruncated // Windows réserve la taille avant d'écrire les données
		}
		return nil, errors.New("ce n'est pas un fichier GGUF (signature absente)")
	}
	h := &header{kv: map[string]any{}}
	if h.version, err = r.u32(); err != nil {
		return nil, err
	}
	if h.version < 2 || h.version > 3 {
		return nil, fmt.Errorf("version GGUF %d non prise en charge", h.version)
	}
	nt, err := r.u64()
	if err != nil {
		return nil, err
	}
	nkv, err := r.u64()
	if err != nil {
		return nil, err
	}
	if nt > maxItems || nkv > maxItems {
		return nil, errors.New("en-tête GGUF corrompu")
	}
	for range nkv {
		k, err := r.str()
		if err != nil {
			return h, err
		}
		t, err := r.u32()
		if err != nil {
			return h, err
		}
		v, err := r.value(t, 0)
		if err != nil {
			return h, fmt.Errorf("clé %q : %w", k, err)
		}
		if v != nil {
			h.kv[k] = v
		}
	}
	for range nt {
		var t tensor
		if t.name, err = r.str(); err != nil {
			return nil, err
		}
		nd, err := r.u32()
		if err != nil {
			return nil, err
		}
		if nd > 8 {
			return nil, errors.New("en-tête GGUF corrompu (dimensions)")
		}
		t.elems = 1
		for range nd {
			d, err := r.u64()
			if err != nil {
				return nil, err
			}
			t.elems *= d
		}
		if t.typ, err = r.u32(); err != nil {
			return nil, err
		}
		if t.offset, err = r.u64(); err != nil {
			return nil, err
		}
		h.tensors = append(h.tensors, t)
	}
	align := num(h.kv["general.alignment"])
	if align == 0 {
		align = 32
	}
	start := (r.pos + align - 1) / align * align
	return h, h.sizeTensors(start, size)
}

// sizeTensors déduit la taille de chaque tenseur de l'écart entre décalages, au
// lieu d'une table des types ggml : un type de quantification publié demain est
// ainsi mesuré correctement. Le dernier tenseur, lui, va jusqu'à la fin du
// fichier ; sa taille exacte est vérifiée quand son type est connu.
func (h *header) sizeTensors(start, fileSize uint64) error {
	if len(h.tensors) == 0 {
		return nil
	}
	order := make([]int, len(h.tensors))
	for i := range order {
		order[i] = i
	}
	slices.SortFunc(order, func(a, b int) int {
		return cmpU64(h.tensors[a].offset, h.tensors[b].offset)
	})
	if fileSize < start {
		return ErrTruncated
	}
	data := fileSize - start
	for n, i := range order {
		t := &h.tensors[i]
		end := data
		if n+1 < len(order) {
			end = h.tensors[order[n+1]].offset
		}
		if t.offset > data || end > data {
			return ErrTruncated
		}
		t.size = end - t.offset
		if n+1 == len(order) {
			if b, ok := blockOf[t.typ]; ok && t.size < t.elems/b[0]*b[1] {
				return ErrTruncated
			}
		}
	}
	return nil
}

// type ggml -> {valeurs par bloc, octets par bloc}
var blockOf = map[uint32][2]uint64{
	0: {1, 4}, 1: {1, 2}, 2: {32, 18}, 3: {32, 20}, 6: {32, 22}, 7: {32, 24}, 8: {32, 34},
	10: {256, 84}, 11: {256, 110}, 12: {256, 144}, 13: {256, 176}, 14: {256, 210},
	16: {256, 66}, 17: {256, 74}, 18: {256, 104}, 19: {256, 50}, 20: {32, 18}, 21: {256, 110},
	22: {256, 82}, 23: {256, 136}, 24: {1, 1}, 25: {1, 2}, 26: {1, 4}, 27: {1, 8}, 28: {1, 8},
	29: {256, 56}, 30: {1, 2}, 34: {256, 54}, 35: {256, 66},
}

func cmpU64(a, b uint64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func str(v any) string { s, _ := v.(string); return s }

// num lit un entier ; pour un tableau par couche, le maximum.
func num(v any) uint64 {
	switch x := v.(type) {
	case uint64:
		return x
	case int64:
		if x > 0 {
			return uint64(x)
		}
	case float64:
		if x > 0 {
			return uint64(x)
		}
	case []any:
		var m uint64
		for _, e := range x {
			m = max(m, num(e))
		}
		return m
	}
	return 0
}

// Auxiliary reconnaît, au nom en minuscules, un fichier qui accompagne un modèle : matrice d'importance ou modèle brouillon.
func Auxiliary(name string) bool {
	return strings.Contains(name, "imatrix") || strings.HasPrefix(name, "mtp-") || strings.HasPrefix(name, "dspark-") ||
		strings.HasPrefix(name, "dflash-") || strings.HasPrefix(name, "eagle3-") || strings.HasPrefix(name, "draft-")
}
