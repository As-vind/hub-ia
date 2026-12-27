"""Fabrique de petits GGUF aux poids aléatoires pour tester le lancement des moteurs.
Le texte produit n'a aucun sens : seuls le chargement, le routage et les API sont testés.

usage : synth_gguf.py <llama.cpp> <arch> <sortie.gguf> [embd ff couches experts]
        (experts = 0 : modèle dense)"""
import sys

root, arch, out = sys.argv[1:4]
embd, ff, layers, experts = map(int, sys.argv[4:8]) if len(sys.argv) > 4 else (256, 512, 4, 16)
sys.path.insert(0, root + "/gguf-py")
import numpy as np
import gguf

vocab = gguf.GGUFReader(root + "/models/ggml-vocab-qwen2.gguf")
w = gguf.GGUFWriter(out, arch)
for name, f in vocab.fields.items():
    if not name.startswith("tokenizer.ggml") :
        continue
    v = f.contents()
    if isinstance(v, list):
        w.add_array(name, v)
    elif isinstance(v, bool):
        w.add_bool(name, v)
    elif isinstance(v, int):
        w.add_uint32(name, v)
    else:
        w.add_string(name, v)
n_vocab = len(vocab.fields["tokenizer.ggml.tokens"].data)
w.add_name(out.rsplit("/", 1)[-1][:-5])
w.add_chat_template("{% for m in messages %}<|im_start|>{{ m.role }}\n{{ m.content }}<|im_end|>\n{% endfor %}{% if add_generation_prompt %}<|im_start|>assistant\n{% endif %}")
heads, hd = 8, 32
w.add_block_count(layers); w.add_context_length(32768); w.add_embedding_length(embd)
w.add_feed_forward_length(ff); w.add_head_count(heads); w.add_head_count_kv(4)
w.add_key_length(hd); w.add_value_length(hd); w.add_rope_freq_base(1e6)
w.add_layer_norm_rms_eps(1e-6); w.add_file_type(gguf.LlamaFileType.MOSTLY_Q8_0)
if experts:
    w.add_expert_count(experts); w.add_expert_used_count(4); w.add_expert_feed_forward_length(ff)
if arch == "granitemoe":
    w.add_logit_scale(1.0); w.add_residual_scale(1.0); w.add_embedding_scale(1.0); w.add_attention_scale(1.0)
rng = np.random.default_rng(0)
block = gguf.quantize(rng.normal(0, .02, (4096, 256)).astype(np.float32), gguf.GGMLQuantizationType.Q8_0)

def q8(name, *shape):  # shape en ordre numpy ; blocs aléatoires recyclés, bien plus rapide
    n = int(np.prod(shape)) // 32
    data = np.resize(np.roll(block.reshape(-1, 34), hash(name) % 997, 0), (n, 34))
    w.add_tensor(name, data.reshape(*shape[:-1], shape[-1] // 32 * 34), raw_dtype=gguf.GGMLQuantizationType.Q8_0)

def one(name, n):
    w.add_tensor(name, np.ones(n, np.float32))

q8("token_embd.weight", n_vocab, embd); q8("output.weight", n_vocab, embd); one("output_norm.weight", embd)
for i in range(layers):
    b = f"blk.{i}."
    one(b + "attn_norm.weight", embd); one(b + "ffn_norm.weight", embd)
    q8(b + "attn_q.weight", heads * hd, embd); q8(b + "attn_k.weight", 4 * hd, embd)
    q8(b + "attn_v.weight", 4 * hd, embd); q8(b + "attn_output.weight", embd, heads * hd)
    if arch.startswith("qwen3"):
        one(b + "attn_q_norm.weight", hd); one(b + "attn_k_norm.weight", hd)
    if experts:
        q8(b + "ffn_gate_inp.weight", experts, embd)
        q8(b + "ffn_gate_exps.weight", experts, ff, embd); q8(b + "ffn_up_exps.weight", experts, ff, embd)
        q8(b + "ffn_down_exps.weight", experts, embd, ff)
    else:
        q8(b + "ffn_gate.weight", ff, embd); q8(b + "ffn_up.weight", ff, embd); q8(b + "ffn_down.weight", embd, ff)
w.write_header_to_file(); w.write_kv_data_to_file(); w.write_tensors_to_file(); w.close()
print(out, n_vocab)
