package registry

import (
	"cmp"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"vsollama/internal/router"
)

// inspectSafetensors lit config.json et l'en-tête JSON de chaque fichier (jamais les poids).
func (r *Registry) inspectSafetensors(m *Model, c candidate) error {
	b, err := os.ReadFile(filepath.Join(m.Path, "config.json"))
	if err != nil {
		return err
	}
	var cfg map[string]any
	if err := json.Unmarshal(b, &cfg); err != nil {
		return errors.New("config.json illisible : " + err.Error())
	}
	m.Arch, _ = cfg["model_type"].(string)
	text, _ := cfg["text_config"].(map[string]any)
	get := func(keys ...string) float64 {
		for _, k := range keys {
			for _, src := range []map[string]any{cfg, text} {
				if v, ok := src[k].(float64); ok {
					return v
				}
			}
		}
		return 0
	}
	if q, ok := cfg["quantization_config"].(map[string]any); ok {
		m.Quant, _ = q["quant_method"].(string)
		if m.Quant == "exl2" || m.Quant == "exl3" {
			m.Format = m.Quant
		}
	}
	if _, ok := cfg["quantization"].(map[string]any); ok {
		m.Quant = "mlx" // seuls les fichiers quantifiés par MLX portent cette clé
	}
	f := router.Facts{Format: m.Format, Quant: m.Quant, Arch: m.Arch}
	for _, p := range c.files {
		if !strings.HasSuffix(p, ".safetensors") {
			continue
		}
		total, experts, err := safetensorsSizes(p)
		if err != nil {
			return errors.New(filepath.Base(p) + " : " + err.Error())
		}
		f.Total += total
		f.Experts += experts
	}
	if n := get("n_routed_experts", "num_experts", "num_local_experts"); n > 0 {
		f.ActiveShare = get("num_experts_per_tok") / n
	}
	m.Context = cmp.Or(r.Context, min(32768, uint64(cmp.Or(get("max_position_embeddings"), 32768))))
	f.KV = uint64(4 * get("num_hidden_layers") * get("num_key_value_heads") * get("head_dim") * float64(m.Context))
	if m.Format == "safetensors" {
		if r.Tool == nil {
			m.ColibriWhy = r.ToolErr
		} else if v, err := r.Tool.Recognizes(m.Path); err != nil {
			m.ColibriWhy = err.Error()
		} else {
			f.ColibriOK, m.Vision = true, v
		}
		if !f.ColibriOK && m.Quant == "mlx" {
			m.Format, f.Format = "mlx", "mlx"
		}
	}
	m.facts = f
	return nil
}

func safetensorsSizes(path string) (total, experts uint64, err error) {
	fh, err := os.Open(path)
	if err != nil {
		return 0, 0, err
	}
	defer fh.Close()
	var n uint64
	if err := binary.Read(fh, binary.LittleEndian, &n); err != nil || n > 200<<20 {
		return 0, 0, errors.New("en-tête safetensors invalide")
	}
	var h map[string]json.RawMessage
	if err := json.NewDecoder(io.LimitReader(fh, int64(n))).Decode(&h); err != nil {
		return 0, 0, errors.New("en-tête safetensors invalide")
	}
	for name, raw := range h {
		var t struct {
			Offsets [2]uint64 `json:"data_offsets"`
		}
		if name == "__metadata__" || json.Unmarshal(raw, &t) != nil || t.Offsets[1] < t.Offsets[0] {
			continue
		}
		size := t.Offsets[1] - t.Offsets[0]
		total += size
		if strings.Contains(name, ".experts.") && !strings.Contains(name, "shared") {
			experts += size
		}
	}
	return total, experts, nil
}
