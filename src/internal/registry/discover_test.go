package registry

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// big pose un vrai en-tête suivi de vide : assez gros pour être pris pour un modèle.
func big(t *testing.T, p string, size int64) {
	t.Helper()
	write(t, p, tiny())
	if err := os.Truncate(p, size); err != nil {
		t.Fatal(err)
	}
}

func ids(r *Registry) (out []string) {
	for _, m := range r.List() {
		out = append(out, m.ID)
	}
	slices.Sort(out)
	return
}

func TestDiscover(t *testing.T) {
	r, pc := registry(t), t.TempDir()
	at := func(l ...string) string { return filepath.Join(append([]string{pc}, l...)...) }
	r.Drives, r.Places = []string{pc}, []string{at(".lmstudio", "models"), at(".cache", "huggingface", "hub")}
	const hash = "0123456789abcdef0123456789abcdef01234567"
	big(t, filepath.Join(r.Dir, "deja.gguf"), 60e6)
	big(t, at(".lmstudio", "models", "auteur", "Mistral-GGUF", "mistral.gguf"), 61e6)
	big(t, at(".lmstudio", "models", "auteur", "Mistral-GGUF", "mmproj-mistral.gguf"), 61e6)
	big(t, at("Jeux", "IA", "model.gguf"), 62e6)
	big(t, at("Jeux", "Autre", "model.gguf"), 63e6)
	big(t, at("Copie", "deja.gguf"), 60e6)               // copie d'un modèle du dossier
	big(t, at("Windows", "system.gguf"), 64e6)           // dossier du système
	big(t, at("Copie", "vocabulaire.gguf"), 1000)        // trop petit
	write(t, at("Jeux", "IA", "isole.safetensors"), nil) // ne doit pas cacher model.gguf
	hf := at(".cache", "huggingface", "hub", "models--Qwen--Qwen3-8B", "snapshots", hash)
	big(t, filepath.Join(hf, "model.safetensors"), 65e6)
	write(t, filepath.Join(hf, "config.json"), []byte(`{"model_type":"qwen3","architectures":["Qwen3ForCausalLM"]}`))
	clip := at(".cache", "huggingface", "hub", "models--openai--clip", "snapshots", hash)
	big(t, filepath.Join(clip, "model.safetensors"), 65e6)
	write(t, filepath.Join(clip, "config.json"), []byte(`{"architectures":["CLIPModel"]}`))

	refresh := func() { r.discover(t.Context(), true); r.scan(false); r.scan(false) }
	refresh()
	want := []string{"Qwen3-8B", "deja", "mistral", "model"}
	got := ids(r)
	if len(got) != 5 || !slices.Contains(got, "IA-model") && !slices.Contains(got, "Autre-model") {
		t.Fatalf("%v", got)
	}
	for _, id := range want {
		if !slices.Contains(got, id) {
			t.Errorf("%s absent : %v", id, got)
		}
	}
	m := r.Get("mistral")
	if !m.Link || r.SearchState().Found != 4 {
		t.Errorf("%+v %+v", m, r.SearchState())
	}
	if err := r.Remove(m); err != nil || !exists(m.Path) {
		t.Fatal("un modèle trouvé ne doit jamais être effacé", err)
	}
	if refresh(); r.Get("mistral") != nil || r.SearchState().Hidden != 1 {
		t.Error("retiré, mais revenu")
	}
	if _, err := r.AddLink(m.Path); err != nil {
		t.Fatal(err)
	}
	if refresh(); r.Get("mistral") == nil || r.SearchState().Hidden != 0 {
		t.Error("redemandé, mais absent")
	}
	r.Remove(r.Get("mistral"))
	r.Look(true)
	if refresh(); r.Get("mistral") == nil {
		t.Error("remis, mais absent")
	}
	r.Stay = true
	if r.scan(false); len(ids(r)) != 1 {
		t.Error("recherche interdite :", ids(r))
	}
	r.Stay = false
	os.Remove(m.Path)
	if refresh(); r.Get("mistral") != nil || slices.Contains(readList(r.foundFile()), m.Path) {
		t.Error("effacé du disque, mais encore là")
	}
}
