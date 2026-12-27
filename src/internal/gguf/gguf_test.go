package gguf

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

type buf struct{ bytes.Buffer }

func (b *buf) n(v any)               { binary.Write(b, binary.LittleEndian, v) }
func (b *buf) s(s string)            { b.n(uint64(len(s))); b.WriteString(s) }
func (b *buf) kv(k, v string)        { b.s(k); b.n(uint32(8)); b.s(v) }
func (b *buf) ku(k string, v uint32) { b.s(k); b.n(uint32(4)); b.n(v) }

// tiny : un MoE de deux tenseurs f32, l'un d'experts.
func tiny() []byte {
	var b buf
	b.WriteString("GGUF")
	b.n(uint32(3))
	b.n(uint64(2))
	b.n(uint64(4))
	b.kv("general.architecture", "qwen3moe")
	b.ku("qwen3moe.block_count", 1)
	b.ku("qwen3moe.expert_count", 8)
	b.ku("qwen3moe.expert_used_count", 2)
	for i, name := range []string{"token_embd.weight", "blk.0.ffn_up_exps.weight"} {
		b.s(name)
		b.n(uint32(1))
		b.n(uint64(64))
		b.n(uint32(0))
		b.n(uint64(i * 256))
	}
	b.Write(make([]byte, (32-b.Len()%32)%32+512))
	return b.Bytes()
}

func TestOpen(t *testing.T) {
	p := filepath.Join(t.TempDir(), "m.gguf")
	full := tiny()
	os.WriteFile(p, full, 0o644)
	i, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	if i.Arch != "qwen3moe" || !i.IsMoE() || i.ExpertBytes != 256 || i.EmbeddingBytes != 256 || i.ExpertsUsed != 2 {
		t.Fatalf("%+v", i)
	}
	// Un fichier coupé n'importe où est signalé incomplet, sans jamais paniquer.
	for n := range len(full) {
		os.WriteFile(p, full[:n], 0o644)
		if _, err := Open(p); !errors.Is(err, ErrTruncated) {
			t.Fatalf("coupé à %d : %v", n, err)
		}
	}
	// Un octet abîmé ne doit ni paniquer ni réserver une mémoire absurde.
	for n := range len(full) - 512 {
		bad := bytes.Clone(full)
		bad[n] ^= 0xff
		os.WriteFile(p, bad, 0o644)
		Open(p)
	}
}
