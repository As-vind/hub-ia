// Vérifie ggml-flux sans modèle : un petit fichier GGUF, une mémoire trop petite pour lui,
// et le même calcul fait par le moteur CPU seul. Les résultats doivent être égaux à l'octet près.
//   test <dossier des ggml-*.dll|so> <module flux> <fichier temporaire>
#include "ggml.h"
#include "ggml-backend.h"
#include "ggml-alloc.h"
#include "gguf.h"

#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <string>
#include <vector>

static void set(const char * k, const std::string & v) {
#ifdef _WIN32
    _putenv_s(k, v.c_str());
#else
    setenv(k, v.c_str(), 1);
#endif
}

#define CHECK(x) do { if (!(x)) { printf("ECHEC ligne %d : %s\n", __LINE__, #x); exit(1); } } while (0)

static const int LAYERS = 24, N = 1024, E = 256, EXPERTS = 16, USED = 3, TOK = 7;

struct Model {
    ggml_context * ctx;
    std::vector<ggml_tensor *> dense, exps;
    ggml_tensor * embd, * out;
};

static Model describe() {
    Model m;
    m.ctx = ggml_init({ ggml_tensor_overhead() * 100, nullptr, true });
    auto name = [](ggml_tensor * t, const std::string & s) { ggml_set_name(t, s.c_str()); return t; };
    m.embd = name(ggml_new_tensor_2d(m.ctx, GGML_TYPE_Q8_0, N, 20000), "token_embd.weight");
    for (int i = 0; i < LAYERS; i++) {
        const std::string b = "blk." + std::to_string(i) + ".";
        m.dense.push_back(name(ggml_new_tensor_2d(m.ctx, GGML_TYPE_F16, N, N), b + (i % 2 ? "ffn_up.weight" : "attn_q.weight")));
        m.exps.push_back(name(ggml_new_tensor_3d(m.ctx, GGML_TYPE_F32, N, N, EXPERTS), b + "ffn_up_exps.weight"));
        if (i >= 4) { // quatre couches d'experts suffisent
            m.exps.pop_back();
        }
    }
    m.out = name(ggml_new_tensor_2d(m.ctx, GGML_TYPE_Q8_0, N, 3000), "output.weight");
    return m;
}

static std::vector<float> run(ggml_backend_t be, Model & m, int seed) {
    ggml_context * c = ggml_init({ ggml_tensor_overhead() * 200 + ggml_graph_overhead(), nullptr, true });
    ggml_backend_buffer_type_t cpu = ggml_backend_dev_buffer_type(ggml_backend_dev_by_type(GGML_BACKEND_DEVICE_TYPE_CPU));
    ggml_tensor * ids = ggml_new_tensor_1d(c, GGML_TYPE_I32, TOK), * pick = ggml_new_tensor_2d(c, GGML_TYPE_I32, USED, TOK);
    ggml_cgraph * g = ggml_new_graph(c);
    ggml_tensor * x = ggml_get_rows(c, m.embd, ids);
    for (int i = 0; i < LAYERS; i++) {
        x = ggml_mul_mat(c, m.dense[i], x);
        if (i < (int) m.exps.size()) {
            ggml_tensor * y = ggml_mul_mat_id(c, m.exps[i], ggml_reshape_3d(c, x, N, 1, TOK), pick);
            ggml_build_forward_expand(g, y);
            x = ggml_view_2d(c, y, N, TOK, y->nb[2], 0);
        }
    }
    x = ggml_mul_mat(c, m.out, x);
    ggml_build_forward_expand(g, x);
    ggml_backend_buffer_t b = ggml_backend_alloc_ctx_tensors_from_buft(c, cpu);
    int32_t v[TOK], p[TOK * USED];
    for (int i = 0; i < TOK; i++) {
        v[i] = (i * 2971 + seed * 577) % 20000;
        for (int k = 0; k < USED; k++) {
            p[i * USED + k] = (i * 5 + k * 3 + seed) % EXPERTS;
        }
    }
    ggml_backend_tensor_set(ids, v, 0, sizeof v);
    ggml_backend_tensor_set(pick, p, 0, sizeof p);
    CHECK(ggml_backend_graph_compute(be, g) == GGML_STATUS_SUCCESS);
    std::vector<float> r(ggml_nelements(x));
    ggml_backend_tensor_get(x, r.data(), 0, ggml_nbytes(x));
    ggml_backend_buffer_free(b);
    ggml_free(c);
    return r;
}

int main(int, char ** argv) {
    const char * file = argv[3];
    Model src = describe();
    std::vector<std::vector<char>> keep;
    gguf_context * g = gguf_init_empty();
    gguf_set_val_str(g, "general.architecture", "essai");
    unsigned s = 1;
    for (ggml_tensor * t = ggml_get_first_tensor(src.ctx); t; t = ggml_get_next_tensor(src.ctx, t)) {
        std::vector<float> f(ggml_nelements(t));
        for (float & v : f) {
            s = s * 1103515245 + 12345;
            v = ((s >> 16 & 1023) - 511.5f) / 9500.0f;
        }
        keep.emplace_back(ggml_nbytes(t));
        if (t->type == GGML_TYPE_F32) {
            memcpy(keep.back().data(), f.data(), ggml_nbytes(t));
        } else {
            ggml_quantize_chunk(t->type, f.data(), keep.back().data(), 0, ggml_nelements(t) / t->ne[0], t->ne[0], nullptr);
        }
        gguf_add_tensor(g, t);
        gguf_set_tensor_data(g, t->name, keep.back().data());
    }
    CHECK(gguf_write_to_file(g, file, false));

    ggml_backend_load_all_from_path(argv[1]);
    ggml_backend_dev_t cpu_dev = ggml_backend_dev_by_type(GGML_BACKEND_DEVICE_TYPE_CPU);
    CHECK(cpu_dev);
    ggml_backend_t cpu = ggml_backend_dev_init(cpu_dev, nullptr);
    set("FLUX_MODEL", file);
    for (int mib : { 110, 170, 4000 }) { // presque tout sur le disque, moitié, tout en RAM
        set("FLUX_RAM_MIB", std::to_string(mib));
        static ggml_backend_dev_t dev = nullptr;
        if (!dev) {
            CHECK(ggml_backend_load(argv[2]));
            dev = ggml_backend_dev_by_name("FLUX");
        } else {
            ggml_backend_reg_t reg = ggml_backend_dev_backend_reg(dev);
            auto budget = (void (*)(size_t)) ggml_backend_reg_get_proc_address(reg, "flux_set_ram_mib");
            CHECK(budget);
            budget(mib);
        }
        Model a = describe(), b = describe();
        ggml_backend_buffer_t ba = ggml_backend_alloc_ctx_tensors_from_buft(a.ctx, ggml_backend_dev_buffer_type(cpu_dev));
        ggml_backend_buffer_t bb = ggml_backend_alloc_ctx_tensors_from_buft(b.ctx, ggml_backend_dev_buffer_type(dev));
        CHECK(ba && bb);
        size_t i = 0;
        for (ggml_tensor * t = ggml_get_first_tensor(a.ctx), * u = ggml_get_first_tensor(b.ctx); t; t = ggml_get_next_tensor(a.ctx, t), u = ggml_get_next_tensor(b.ctx, u), i++) {
            ggml_backend_tensor_set(t, keep[i].data(), 0, keep[i].size());
            ggml_backend_tensor_set(u, keep[i].data(), 0, keep[i].size());
        }
        ggml_backend_t flux = ggml_backend_dev_init(dev, nullptr);
        for (int seed = 0; seed < 12; seed++) {
            std::vector<float> x = run(cpu, a, seed), y = run(flux, b, seed);
            float top = 0;
            for (float v : x) {
                top = v > top ? v : top;
            }
            CHECK(top > 0 && memcmp(x.data(), y.data(), x.size() * sizeof(float)) == 0);
        }
        std::vector<char> back(keep[3].size()); // relecture d'un poids resté sur le disque
        ggml_tensor * t = ggml_get_first_tensor(b.ctx);
        for (int k = 0; k < 3; k++) {
            t = ggml_get_next_tensor(b.ctx, t);
        }
        ggml_backend_tensor_get(t, back.data(), 0, back.size());
        CHECK(back == keep[3]);
        ggml_backend_free(flux);
        ggml_backend_buffer_free(ba);
        ggml_backend_buffer_free(bb);
        printf("%d Mo : identique\n", mib);
        fflush(stdout);
    }
    printf("OK\n");
    remove(file);
}
