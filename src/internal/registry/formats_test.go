package registry

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func TestFormatsReconnus(t *testing.T) {
	root := t.TempDir()
	put := func(p, s string) {
		p = filepath.Join(root, p)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	st := string(binary.LittleEndian.AppendUint64(nil, 2)) + "{}"
	put("onnx/genai_config.json", "{}")
	put("onnx/model.onnx", "x")
	put("mlx/config.json", `{"model_type":"llama","quantization":{"bits":4}}`)
	put("mlx/model.safetensors", st)
	put("exl3/config.json", `{"model_type":"llama","quantization_config":{"quant_method":"exl3"}}`)
	put("exl3/model.safetensors", st)
	put("awq/config.json", `{"model_type":"llama","quantization_config":{"quant_method":"awq"}}`)
	put("awq/model.safetensors", st)
	put("sdxl.safetensors", st)
	os.Truncate(filepath.Join(root, "sdxl.safetensors"), 200e6)

	r := &Registry{Dir: root, Data: t.TempDir()}
	want := map[string]string{"onnx": "onnx", "mlx": "mlx", "exl3": "exl3", "awq": "safetensors", "sdxl": "checkpoint"}
	for _, c := range candidates(root) {
		m, err := r.inspect(c, nil)
		if err != nil {
			t.Fatal(err)
		}
		if m.Format != want[m.ID] || m.Decision.Engine != "" || m.Decision.Reason == "" {
			t.Errorf("%s : format %q, décision %+v", m.ID, m.Format, m.Decision)
		}
		delete(want, m.ID)
	}
	if len(want) > 0 {
		t.Errorf("absents de la liste : %v", want)
	}
}
