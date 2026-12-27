package engine

import (
	"os"
	"path/filepath"
	"testing"
)

func TestKnowsArch(t *testing.T) {
	d := t.TempDir()
	exe := filepath.Join(d, "llama-server")
	os.WriteFile(exe, []byte("\x7fELF rien"), 0o755)
	if _, sure := KnowsArch(exe, "qwen3"); sure {
		t.Error("certitude sans preuve")
	}
	d = t.TempDir()
	exe = filepath.Join(d, "llama-server")
	os.WriteFile(exe, nil, 0o755)
	os.WriteFile(filepath.Join(d, "libllama.so"), []byte("\x01\x02llama\x00qwen3moe\x00gemma3\x00\xffun texte\x00"), 0o644)
	for a, want := range map[string]bool{"qwen3moe": true, "kimi-k3": false} {
		if known, sure := KnowsArch(exe, a); known != want || !sure {
			t.Errorf("%s : %v %v", a, known, sure)
		}
	}
}
