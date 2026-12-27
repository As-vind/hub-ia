// ggml-flux : fait tourner avec llama.cpp un modèle plus gros que la mémoire.
//
// C'est un moteur ggml externe (chargé par GGML_BACKEND_PATH), sans modification de
// llama.cpp. Il prend les matrices que le processeur aurait gardées en RAM et n'y laisse
// que ce qui tient dans FLUX_RAM_MIB :
//
//  - couches denses : l'ordre de lecture est le même à chaque passage. Une partie reste en
//    RAM pour toujours ; le reste passe par quelques tampons, lus sur le SSD un peu avant
//    d'être utilisés, pendant que le processeur calcule. Un passage ne lit donc que ce qui
//    dépasse. La pagination du système, elle, évince justement ce qui servira ensuite, et
//    finit par relire presque tout le fichier.
//  - experts d'un MoE : seuls ceux que le routeur demande sont lus. Les plus demandés
//    restent en RAM.
//
// Le calcul est confié au moteur CPU de llama.cpp, sur les mêmes octets : le résultat est le même.

#include "ggml.h"
#include "ggml-backend.h"
#include "ggml-backend-impl.h"
#include "ggml-impl.h"
#include "gguf.h"

#include <algorithm>
#include <atomic>
#include <cerrno>
#include <chrono>
#include <condition_variable>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <deque>
#include <map>
#include <memory>
#include <mutex>
#include <string>
#include <thread>
#include <vector>

#ifdef _WIN32
#include <windows.h>
#define FLUX_API extern "C" __declspec(dllexport)
#else
#include <fcntl.h>
#include <sys/mman.h>
#include <unistd.h>
#define FLUX_API extern "C" __attribute__((visibility("default")))
#endif

namespace {

constexpr size_t PAGE  = 4096;
constexpr size_t CHUNK = 2u << 20; // une lecture : assez grande pour le débit, assez petite pour en faire plusieurs à la fois

size_t down(size_t v) { return v & ~(PAGE - 1); }
size_t up(size_t v) { return down(v + PAGE - 1); }

double now() { return std::chrono::duration<double>(std::chrono::steady_clock::now().time_since_epoch()).count(); }

[[noreturn]] void die(const std::string & why) { // un calcul sur des poids faux serait pire qu'un arrêt
    fprintf(stderr, "flux : %s\n", why.c_str());
    fflush(stderr);
    abort();
}

std::string env(const char * name) { // en UTF-8, comme llama.cpp lit les chemins
#ifdef _WIN32
    const std::wstring key(name, name + strlen(name));
    std::wstring w(32768, L'\0');
    w.resize(GetEnvironmentVariableW(key.c_str(), &w[0], (DWORD) w.size()));
    std::string s(WideCharToMultiByte(CP_UTF8, 0, w.c_str(), (int) w.size(), nullptr, 0, nullptr, nullptr), '\0');
    WideCharToMultiByte(CP_UTF8, 0, w.c_str(), (int) w.size(), &s[0], (int) s.size(), nullptr, nullptr);
    return s;
#else
    const char * v = getenv(name);
    return v ? v : "";
#endif
}

// Mémoire : réservée d'un bloc, occupée page par page.

#ifdef _WIN32
char * reserve(size_t n) { return (char *) VirtualAlloc(nullptr, n, MEM_RESERVE, PAGE_READWRITE); }
void   release(char * p, size_t) { VirtualFree(p, 0, MEM_RELEASE); }
bool   commit(char * p, size_t n) { return n == 0 || VirtualAlloc(p, n, MEM_COMMIT, PAGE_READWRITE) != nullptr; }
void   decommit(char * p, size_t n) { if (n) VirtualFree(p, n, MEM_DECOMMIT); }
#else
char * reserve(size_t n) {
    void * p = mmap(nullptr, n, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS | MAP_NORESERVE, -1, 0);
    return p == MAP_FAILED ? nullptr : (char *) p;
}
void release(char * p, size_t n) { munmap(p, n); }
bool commit(char *, size_t) { return true; }
void decommit(char * p, size_t n) { if (n) madvise(p, n, MADV_DONTNEED); }
#endif

// Fichier : lu sans passer par le cache du système, qui garderait une seconde copie.

struct File {
#ifdef _WIN32
    HANDLE h = INVALID_HANDLE_VALUE;
    bool open(const std::string & path) {
        std::wstring w(MultiByteToWideChar(CP_UTF8, 0, path.c_str(), -1, nullptr, 0), L'\0');
        MultiByteToWideChar(CP_UTF8, 0, path.c_str(), -1, &w[0], (int) w.size());
        h = CreateFileW(w.c_str(), GENERIC_READ, FILE_SHARE_READ | FILE_SHARE_DELETE, nullptr, OPEN_EXISTING, FILE_FLAG_NO_BUFFERING, nullptr);
        if (h == INVALID_HANDLE_VALUE) {
            h = CreateFileW(w.c_str(), GENERIC_READ, FILE_SHARE_READ | FILE_SHARE_DELETE, nullptr, OPEN_EXISTING, FILE_FLAG_RANDOM_ACCESS, nullptr);
        }
        return h != INVALID_HANDLE_VALUE;
    }
    long long read(char * to, size_t n, uint64_t at) {
        OVERLAPPED o = {};
        o.Offset = (DWORD) at;
        o.OffsetHigh = (DWORD) (at >> 32);
        DWORD got = 0;
        if (!ReadFile(h, to, (DWORD) n, &got, &o) && GetLastError() != ERROR_HANDLE_EOF) {
            return -1;
        }
        return got;
    }
    ~File() { if (h != INVALID_HANDLE_VALUE) CloseHandle(h); }
#else
    int fd = -1;
    bool open(const std::string & path) {
#ifdef O_DIRECT
        fd = ::open(path.c_str(), O_RDONLY | O_CLOEXEC | O_DIRECT);
#endif
        if (fd < 0) {
            fd = ::open(path.c_str(), O_RDONLY | O_CLOEXEC);
        }
        return fd >= 0;
    }
    long long read(char * to, size_t n, uint64_t at) { return pread(fd, to, n, (off_t) at); }
    ~File() { if (fd >= 0) close(fd); }
#endif
};

struct Batch { // des lectures qu'on attend ensemble
    std::atomic<int> left{0};
};

struct Job {
    int      file;
    uint64_t at;
    char *   to;
    size_t   n;    // aligné
    size_t   need; // utile : la fin du fichier peut manquer au-delà
    Batch *  batch;
};

class Disk {
  public:
    std::atomic<uint64_t> bytes{0};

    void start(const std::vector<std::string> & paths, int n) {
        for (int i = 0; i < n; i++) {
            // Sous Windows, un même descripteur fait ses lectures l'une après l'autre : chacun le sien.
            auto files = std::make_shared<std::vector<std::unique_ptr<File>>>();
            for (auto & p : paths) {
                files->push_back(std::make_unique<File>());
                if (!files->back()->open(p)) {
                    die("impossible d'ouvrir " + p);
                }
            }
            threads.emplace_back([this, files] { work(*files); });
        }
    }

    // [at, at+n[ du fichier vers to, avec to et at de même reste modulo PAGE.
    void read(int file, uint64_t at, size_t n, char * to, Batch & b, bool urgent) {
        const uint64_t end = at + n;
        const uint64_t a = down(at);
        to -= at - a;
        std::vector<Job> jobs;
        for (uint64_t p = a; p < end; p += CHUNK) {
            const size_t len = (size_t) std::min<uint64_t>(CHUNK, up(end) - p);
            jobs.push_back({ file, p, to + (p - a), len, (size_t) std::min<uint64_t>(len, end - p), &b });
        }
        b.left += (int) jobs.size();
        {
            std::lock_guard<std::mutex> l(mu);
            queue.insert(urgent ? queue.begin() : queue.end(), jobs.begin(), jobs.end());
        }
        wake.notify_all();
    }

    void wait(Batch & b) {
        if (b.left.load(std::memory_order_acquire) == 0) {
            return;
        }
        std::unique_lock<std::mutex> l(mu);
        done.wait(l, [&] { return b.left.load(std::memory_order_acquire) == 0; });
    }

    ~Disk() {
        {
            std::lock_guard<std::mutex> l(mu);
            stop = true;
        }
        wake.notify_all();
        for (auto & t : threads) {
            t.join();
        }
    }

  private:
    std::mutex mu;
    std::condition_variable wake, done;
    std::deque<Job> queue;
    std::vector<std::thread> threads;
    bool stop = false;

    void work(std::vector<std::unique_ptr<File>> & files) {
        for (;;) {
            Job j;
            {
                std::unique_lock<std::mutex> l(mu);
                wake.wait(l, [&] { return stop || !queue.empty(); });
                if (stop) {
                    return;
                }
                j = queue.front();
                queue.pop_front();
            }
            size_t got = 0;
            int empty = 0;
            while (got < j.need) {
                const long long r = files[j.file]->read(j.to + got, j.n - got, j.at + got);
                if (r <= 0 && ++empty > 5) { // un SSD externe qui se réveille mérite quelques essais
                    die("lecture du modèle impossible (" + std::to_string(j.n) + " octets à " + std::to_string(j.at) + ", " + strerror(errno) + "), disque débranché ou fichier modifié ?");
                }
                if (r <= 0) {
                    std::this_thread::sleep_for(std::chrono::milliseconds(200 * empty));
                    continue;
                }
                got += (size_t) r;
                if (got < j.need) {
                    got = down(got);
                }
            }
            bytes += j.n;
            {
                std::lock_guard<std::mutex> l(mu); // sous le verrou, sinon un réveil peut se perdre
                j.batch->left.fetch_sub(1, std::memory_order_release);
            }
            done.notify_all();
        }
    }
};

struct Expert {
    bool  in = false;
    float heat = 0;
};

struct Weight {
    std::string name;
    int      file = 0;
    uint64_t at = 0;
    size_t   size = 0;
    char *   home = nullptr; // place réservée, début de page
    int      block = -1;
    int      rank = 0;       // 0 : en RAM d'abord ; 2 : le premier à passer par le disque
    bool     known = false;  // retrouvé dans le fichier
    bool     resident = false;
    bool     placed = false; // le partage de la RAM l'a pris en compte
    bool     rows = false; // vocabulaire : quelques lignes par passage, lues à la demande
    size_t   experts = 0, stride = 0;

    // dense lu à chaque passage
    int slot = -1;
    int turn = -1; // rang dans le passage
    // MoE
    std::vector<Expert> e;

    char * data() const { return home + at % PAGE; }
};

struct Slot {
    char *   mem = nullptr;
    Weight * w = nullptr;
    Batch    batch;
};

struct Flux {
    std::vector<std::string> paths;
    struct Where { int file; uint64_t at; size_t size; };
    std::map<std::string, Where> index;
    int      mtp_from = 1 << 30; // blocs de prédiction : relus plusieurs fois par passage, donc toujours en RAM
    size_t   budget = 0;

    std::mutex mu; // un seul calcul ou chargement à la fois
    std::map<const ggml_tensor *, std::unique_ptr<Weight>> weights;
    std::vector<std::unique_ptr<Slot>> slots;
    size_t   slot_size = 0;
    std::vector<Weight *> order; // poids denses lus sur le disque, dans l'ordre du calcul
    bool     planned = false;
    size_t   expert_room = 0, expert_used = 0;
    std::vector<Weight *> moe;
    uint64_t ticks = 0;
    double   waited = 0, busy = 0;
    std::unique_ptr<Disk> disk;

    ggml_backend_t cpu = nullptr;
    std::atomic<int> engines{0}; // contextes de calcul ouverts

    bool open(const std::string & path) {
        paths.push_back(path);
        for (size_t i = 0; i < paths.size(); i++) {
            gguf_init_params p = { true, nullptr };
            gguf_context * g = gguf_init_from_file(paths[i].c_str(), p);
            if (!g) {
                return false;
            }
            if (i == 0) {
                const int64_t arch = gguf_find_key(g, "general.architecture");
                if (arch >= 0) {
                    const std::string a = gguf_get_val_str(g, arch);
                    const int64_t n = gguf_find_key(g, (a + ".nextn_predict_layers").c_str());
                    const int64_t l = gguf_find_key(g, (a + ".block_count").c_str());
                    if (n >= 0 && l >= 0 && gguf_get_kv_type(g, n) == GGUF_TYPE_UINT32 && gguf_get_kv_type(g, l) == GGUF_TYPE_UINT32 && gguf_get_val_u32(g, n) > 0) {
                        mtp_from = (int) gguf_get_val_u32(g, l) - (int) gguf_get_val_u32(g, n);
                    }
                }
                const int64_t s = gguf_find_key(g, "split.count");
                const std::string first = paths[0];
                const size_t at = first.rfind("-00001-of-");
                if (s >= 0 && gguf_get_kv_type(g, s) == GGUF_TYPE_UINT16 && at != std::string::npos) {
                    for (int k = 2; k <= gguf_get_val_u16(g, s); k++) {
                        char num[16];
                        snprintf(num, sizeof num, "-%05d-of-", k);
                        paths.push_back(first.substr(0, at) + num + first.substr(at + 10));
                    }
                }
            }
            for (int64_t t = 0; t < gguf_get_n_tensors(g); t++) {
                index[gguf_get_tensor_name(g, t)] = { (int) i, gguf_get_data_offset(g) + gguf_get_tensor_offset(g, t), gguf_get_tensor_size(g, t) };
            }
            gguf_free(g);
        }
        return true;
    }

    // add enregistre un poids que llama.cpp vient de placer ici.
    void add(ggml_tensor * t) {
        auto w = std::make_unique<Weight>();
        w->name = t->name;
        w->size = ggml_nbytes(t);
        w->home = (char *) t->data;
        std::lock_guard<std::mutex> l(mu);
        auto it = index.find(w->name);
        if (it != index.end() && it->second.size == w->size) {
            w->known = true;
            w->file = it->second.file;
            w->at = it->second.at;
        }
        sscanf(t->name, "blk.%d.", &w->block);
        // Sans matrice de sortie, le vocabulaire en tient lieu : il est alors lu en entier.
        w->rows = strstr(t->name, "per_layer_token_embd.weight") || (w->name == "token_embd.weight" && index.count("output.weight"));
        if (t->ne[2] > 1 && strstr(t->name, "exps")) {
            w->experts = (size_t) t->ne[2];
            w->stride = t->nb[2];
        } else {
            w->rank = w->block < 0 || w->block >= mtp_from ? 0 : strstr(t->name, ".ffn_") ? 2 : 1;
        }
        weights[t] = std::move(w);
        planned = false;
    }

    void keep(Weight * w) {
        w->placed = w->resident = true;
        if (!commit(w->home, up(w->size) + PAGE)) {
            die("mémoire insuffisante");
        }
    }

    // plan partage la RAM accordée. Fait une fois tous les poids placés, avant leur chargement.
    void plan() {
        if (planned) {
            return;
        }
        planned = true;
        if (disk) { // un modèle auxiliaire arrive après coup : il reste en RAM
            for (auto & kv : weights) {
                Weight * w = kv.second.get();
                if (!w->placed) {
                    keep(w);
                }
            }
            return;
        }
        std::vector<Weight *> dense;
        size_t room = budget, kept = 0, total = 0, exps = 0, first = 0, big = 0, biggest = 0, aside = 0;
        moe.clear();
        for (auto & kv : weights) {
            Weight * w = kv.second.get();
            if (!w->known) {
                w->resident = true; // absent du fichier annoncé, ou déjà pris
                room -= std::min(room, w->size);
                kept += w->size;
            } else if (w->rows) {
                aside += w->size;
            } else if (w->experts && w->block < mtp_from) {
                moe.push_back(w);
                exps += w->size;
                w->e.assign(w->experts, Expert());
            } else {
                dense.push_back(w);
                total += w->size;
                first += w->rank == 0 ? w->size : 0;
                biggest = std::max(biggest, w->size);
                big = std::max(big, w->rank == 0 ? 0 : w->size);
            }
        }
        std::sort(dense.begin(), dense.end(), [](Weight * a, Weight * b) {
            return a->rank != b->rank ? a->rank < b->rank : a->block != b->block ? a->block < b->block : a->at < b->at;
        });
        if (!moe.empty()) { // au moins de quoi calculer une couche d'experts, sans quoi rien n'avance
            size_t layer = 0;
            for (Weight * w : moe) {
                layer = std::max(layer, w->size * 3);
            }
            room -= std::min(room, std::min(exps, layer));
        }
        if (total > room) {
            if (first + 3 * big > room) { // même la sortie, souvent la plus grosse matrice, passera par un tampon
                big = biggest;
            }
            slot_size = up(big) + 2 * PAGE;
            // Tampons : jusqu'à un huitième de la place, au moins trois (un utilisé, deux en lecture).
            const size_t n = std::min<size_t>(16, std::max<size_t>(3, room / 8 / slot_size));
            room -= std::min(room, n * slot_size);
            for (size_t i = 0; i < n; i++) {
                slots.push_back(std::make_unique<Slot>());
                slots.back()->mem = reserve(slot_size);
                if (!slots.back()->mem || !commit(slots.back()->mem, slot_size)) {
                    die("mémoire insuffisante pour les tampons de lecture");
                }
            }
        }
        for (int rank = 0; rank <= 2; rank++) {
            size_t want = 0;
            for (Weight * w : dense) {
                want += w->rank == rank ? w->size : 0;
            }
            // Poids gardés et poids lus sont alternés : le disque travaille pendant que les premiers calculent.
            const double part = want == 0 ? 0 : std::min(1.0, (double) room / (double) want);
            double credit = 0;
            size_t used = 0;
            for (Weight * w : dense) {
                if (w->rank != rank) {
                    continue;
                }
                credit += part * (double) w->size;
                if (part >= 1 || (credit >= (double) w->size && used + w->size <= room)) {
                    credit -= (double) w->size;
                    used += w->size;
                    w->resident = true;
                }
            }
            room -= std::min(room, used);
            kept += used;
        }
        expert_room = budget - std::min(budget, kept + slots.size() * slot_size);
        for (auto & kv : weights) {
            Weight * w = kv.second.get();
            w->placed = true;
            if (w->resident) {
                keep(w);
            }
        }
        disk = std::make_unique<Disk>();
        disk->start(paths, 8);
        fprintf(stderr, "flux : %.2f Go denses dont %.2f gardés en RAM, %zu tampons de %.0f Mo ; %.2f Go d'experts, %.2f Go de RAM pour eux ; %.2f Go de vocabulaire lus à la demande\n",
                total / 1e9, kept / 1e9, slots.size(), slot_size / 1e6, exps / 1e9, moe.empty() ? 0 : expert_room / 1e9, aside / 1e9);
    }

    void set(ggml_tensor * t, const void * data, size_t offset, size_t size) {
        std::lock_guard<std::mutex> l(mu);
        plan();
        Weight * w = find(t);
        if (!w) {
            die("poids inconnu");
        }
        if (w->resident) {
            memcpy(w->data() + offset, data, size);
        } else if (offset == 0) { // il sera relu dans le fichier : on vérifie que c'est bien le même
            std::vector<char> seen(std::min(size, PAGE));
            read(w, 0, seen.size(), seen.data());
            if (memcmp(seen.data(), data, seen.size()) != 0) {
                die(w->name + " ne correspond pas au fichier annoncé");
            }
        }
    }

    void read(Weight * w, size_t offset, size_t size, void * data) {
        const uint64_t at = w->at + offset;
        std::vector<char> tmp(size + 3 * PAGE);
        char * to = (char *) up((size_t) tmp.data()) + at % PAGE;
        Batch b;
        disk->read(w->file, at, size, to, b, true);
        disk->wait(b);
        memcpy(data, to, size);
    }

    void get(const ggml_tensor * t, void * data, size_t offset, size_t size) {
        std::lock_guard<std::mutex> l(mu);
        Weight * w = find(t);
        if (!w) {
            die("poids inconnu");
        }
        if (w->resident) {
            memcpy(data, w->data() + offset, size);
        } else {
            read(w, offset, size, data);
        }
    }

    Weight * find(const ggml_tensor * t) {
        auto it = weights.find(t);
        return it == weights.end() ? nullptr : it->second.get();
    }

    // fetch lance la lecture d'un poids dense dans un tampon qui ne sert plus.
    bool fetch(Weight * w, const std::vector<Weight *> & keep, bool urgent) {
        if (w->slot >= 0) {
            return true;
        }
        for (size_t i = 0; i < slots.size(); i++) {
            Slot & s = *slots[i];
            if (s.batch.left.load() != 0 || (s.w && std::find(keep.begin(), keep.end(), s.w) != keep.end())) {
                continue;
            }
            if (s.w) {
                s.w->slot = -1;
            }
            s.w = w;
            w->slot = (int) i;
            disk->read(w->file, w->at, w->size, s.mem + w->at % PAGE, s.batch, urgent);
            return true;
        }
        return false;
    }

    char * dense(Weight * w) {
        if (slots.empty() || w->size > slot_size - 2 * PAGE) {
            die(w->name + " ne tient dans aucun tampon");
        }
        if (w->turn < 0) { // premier passage : on apprend l'ordre
            w->turn = (int) order.size();
            order.push_back(w);
        }
        std::vector<Weight *> next = { w };
        for (size_t k = 1; k < order.size() && next.size() < slots.size(); k++) {
            next.push_back(order[(w->turn + k) % order.size()]);
        }
        while (!fetch(w, next, true)) { // tous les tampons lisent encore des poids devenus inutiles
            for (auto & s : slots) {
                if (std::find(next.begin(), next.end(), s->w) == next.end()) {
                    disk->wait(s->batch);
                }
            }
        }
        for (size_t k = 1; k < next.size(); k++) {
            fetch(next[k], next, false);
        }
        disk->wait(slots[w->slot]->batch);
        return slots[w->slot]->mem + w->at % PAGE;
    }

    // Les pages à cheval sur deux experts restent en place : elles ne pèsent presque rien.
    void drop(Weight * w, size_t id) {
        const size_t a = up(w->at % PAGE + id * w->stride), b = down(w->at % PAGE + (id + 1) * w->stride);
        if (b > a) {
            decommit(w->home + a, b - a);
        }
        w->e[id].in = false;
        expert_used -= w->stride;
    }

    void experts(Weight * w, const ggml_tensor * ids) {
        std::vector<char> want(w->experts, 0);
        for (int64_t j = 0; j < ids->ne[1]; j++) {
            for (int64_t i = 0; i < ids->ne[0]; i++) {
                const int32_t id = *(const int32_t *) ((const char *) ids->data + j * ids->nb[1] + i * ids->nb[0]);
                if (id < 0 || (size_t) id >= w->experts) {
                    die("numéro d'expert hors limites");
                }
                want[id] = 1;
            }
        }
        // Les matrices d'une même couche suivent le même routage : on les lit ensemble.
        std::vector<Weight *> group;
        for (Weight * o : moe) {
            if (o->block == w->block && o->experts == w->experts) {
                group.push_back(o);
            }
        }
        size_t missing = 0;
        for (Weight * o : group) {
            for (size_t id = 0; id < want.size(); id++) {
                if (want[id]) {
                    o->e[id].heat += o == w ? 1.0f : 0.0f;
                    missing += o->e[id].in ? 0 : o->stride;
                }
            }
        }
        if (missing == 0) {
            return;
        }
        if (expert_used + missing > expert_room) {
            struct Old { float heat; Weight * w; size_t id; };
            std::vector<Old> old;
            for (Weight * o : moe) {
                const bool here = std::find(group.begin(), group.end(), o) != group.end();
                for (size_t id = 0; id < o->experts; id++) {
                    if (o->e[id].in && !(here && want[id])) {
                        old.push_back({ o->e[id].heat, o, id });
                    }
                }
            }
            std::sort(old.begin(), old.end(), [](const Old & a, const Old & b) { return a.heat < b.heat; });
            for (auto & o : old) {
                if (expert_used + missing <= expert_room) {
                    break;
                }
                drop(o.w, o.id);
            }
        }
        Batch b;
        for (Weight * o : group) {
            for (size_t id = 0; id < want.size(); id++) {
                if (!want[id] || o->e[id].in) {
                    continue;
                }
                size_t n = 1; // experts voisins : une seule lecture
                while (id + n < want.size() && want[id + n] && !o->e[id + n].in) {
                    n++;
                }
                const size_t from = id * o->stride;
                char * to = o->data() + from;
                const size_t a = down(o->at % PAGE + from), z = up(o->at % PAGE + from + n * o->stride);
                if (!commit(o->home + a, z - a)) {
                    die("mémoire insuffisante pour les experts");
                }
                disk->read(o->file, o->at + from, n * o->stride, to, b, true);
                for (size_t k = 0; k < n; k++) {
                    o->e[id + k].in = true;
                }
                expert_used += n * o->stride;
                id += n - 1;
            }
        }
        disk->wait(b);
        if (++ticks % 4096 == 0) { // la popularité s'oublie : la conversation change de sujet
            for (Weight * o : moe) {
                for (auto & x : o->e) {
                    x.heat *= 0.5f;
                }
            }
        }
    }

    // rows lit les lignes demandées à leur place, et rend cette place aussitôt après le calcul.
    std::vector<size_t> rows(Weight * w, const ggml_tensor * src, const ggml_tensor * ids) {
        std::vector<size_t> pages;
        for (int64_t i = 0; i < ggml_nelements(ids); i++) {
            const int32_t id = ((const int32_t *) ids->data)[i];
            if (id < 0 || id >= src->ne[1]) {
                die("ligne " + std::to_string(id) + " hors limites dans " + w->name);
            }
            const size_t from = w->at % PAGE + (size_t) id * src->nb[1];
            for (size_t p = down(from); p < from + src->nb[1]; p += PAGE) {
                pages.push_back(p);
            }
        }
        std::sort(pages.begin(), pages.end());
        pages.erase(std::unique(pages.begin(), pages.end()), pages.end());
        Batch b;
        const uint64_t base = down(w->at), end = w->at + w->size;
        for (size_t i = 0, n; i < pages.size(); i += n) {
            for (n = 1; i + n < pages.size() && pages[i + n] == pages[i] + n * PAGE; n++) {
            }
            if (!commit(w->home + pages[i], n * PAGE)) {
                die("mémoire insuffisante pour le vocabulaire");
            }
            const uint64_t at = base + pages[i];
            disk->read(w->file, at, (size_t) std::min<uint64_t>(n * PAGE, end - at), w->home + pages[i], b, true);
        }
        disk->wait(b);
        return pages;
    }

    ggml_status compute(ggml_cgraph * g) {
        std::lock_guard<std::mutex> l(mu);
        const double start = now();
        for (int i = 0; i < ggml_graph_n_nodes(g); i++) {
            ggml_tensor * node = ggml_graph_node(g, i);
            if (!(node->flags & GGML_TENSOR_FLAG_COMPUTE)) { // branche que llama.cpp n'a pas choisie : ses entrées sont vides
                continue;
            }
            if (node->op != GGML_OP_MUL_MAT && node->op != GGML_OP_MUL_MAT_ID && node->op != GGML_OP_GET_ROWS) {
                continue;
            }
            ggml_tensor * src = node->src[0];
            Weight * w = find(src);
            if (!w) {
                die(std::string("poids inconnu : ") + src->name);
            }
            const double t = now();
            char * data;
            std::vector<size_t> pages;
            if (w->resident) {
                data = w->data();
            } else if (node->op == GGML_OP_GET_ROWS) {
                pages = rows(w, src, node->src[1]);
                data = w->data();
            } else if (!w->e.empty()) {
                if (node->op != GGML_OP_MUL_MAT_ID) {
                    die("experts utilisés hors du routage");
                }
                experts(w, node->src[2]);
                data = w->data();
            } else {
                data = dense(w);
            }
            waited += now() - t;
            void * home = src->data;
            src->data = data;
            ggml_cgraph one = *g; // la même liste, réduite à une opération
            one.nodes += i;
            one.n_nodes = 1;
            one.n_leafs = 0;
            one.uid = 0;
            const ggml_status st = ggml_backend_graph_compute(cpu, &one);
            src->data = home;
            for (size_t p : pages) {
                decommit(w->home + p, PAGE);
            }
            if (st != GGML_STATUS_SUCCESS) {
                return st;
            }
        }
        busy += now() - start;
        return GGML_STATUS_SUCCESS;
    }

    // remove oublie les poids d'un tampon que llama.cpp libère.
    void remove(const char * from, const char * to) {
        std::lock_guard<std::mutex> l(mu);
        for (auto it = weights.begin(); it != weights.end();) {
            it = it->second->home >= from && it->second->home < to ? weights.erase(it) : std::next(it);
        }
        if (!weights.empty()) {
            return;
        }
        if (disk && busy > 0) {
            fprintf(stderr, "flux : %.1f Go lus sur le disque, %.1f s d'attente sur %.1f s de calcul\n", disk->bytes / 1e9, waited, busy);
        }
        disk.reset();
        for (auto & s : slots) {
            release(s->mem, slot_size);
        }
        slots.clear();
        order.clear();
        moe.clear();
    }
};

Flux * flux; // un seul par processus

ggml_backend_buffer_type_t buffer_type();
ggml_backend_dev_t device();
ggml_backend_reg_t registry();

// Tampon de poids

void buf_free(ggml_backend_buffer_t b) {
    char * base = (char *) b->context;
    flux->remove(base, base + b->size);
    release(base, b->size);
}
void * buf_base(ggml_backend_buffer_t b) { return b->context; }
ggml_status buf_init(ggml_backend_buffer_t, ggml_tensor * t) {
    if (!t->view_src) {
        flux->add(t);
    }
    return GGML_STATUS_SUCCESS;
}
void buf_set(ggml_backend_buffer_t, ggml_tensor * t, const void * d, size_t o, size_t n) { flux->set(t, d, o, n); }
void buf_get(ggml_backend_buffer_t, const ggml_tensor * t, void * d, size_t o, size_t n) { flux->get(t, d, o, n); }
void buf_clear(ggml_backend_buffer_t, uint8_t) {}

const char * buft_name(ggml_backend_buffer_type_t) { return "FLUX"; }
size_t buft_align(ggml_backend_buffer_type_t) { return PAGE; }
size_t buft_size(ggml_backend_buffer_type_t, const ggml_tensor * t) { return up(ggml_nbytes(t)) + 2 * PAGE; }
bool   buft_host(ggml_backend_buffer_type_t) { return false; }
ggml_backend_buffer_t buft_alloc(ggml_backend_buffer_type_t buft, size_t size) {
    size = up(size) + PAGE;
    char * p = reserve(size);
    if (!p) {
        return nullptr;
    }
    ggml_backend_buffer_i i = {};
    i.free_buffer = buf_free;
    i.get_base = buf_base;
    i.init_tensor = buf_init;
    i.set_tensor = buf_set;
    i.get_tensor = buf_get;
    i.clear = buf_clear;
    return ggml_backend_buffer_init(buft, i, p, size);
}

ggml_backend_buffer_type_t buffer_type() {
    static ggml_backend_buffer_type t = [] {
        ggml_backend_buffer_type b = {};
        b.iface.get_name = buft_name;
        b.iface.alloc_buffer = buft_alloc;
        b.iface.get_alignment = buft_align;
        b.iface.get_alloc_size = buft_size;
        b.iface.is_host = buft_host;
        return b;
    }();
    t.device = device();
    return &t;
}

// Moteur

const char * be_name(ggml_backend_t) { return "FLUX"; }
void be_free(ggml_backend_t b) {
    flux->engines--;
    delete b;
}
ggml_status be_compute(ggml_backend_t, ggml_cgraph * g) { return flux->compute(g); }

ggml_backend_t be_init(ggml_backend_dev_t dev, const char *) {
    static ggml_guid guid = { 0x76, 0x73, 0x6f, 0x6c, 0x6c, 0x61, 0x6d, 0x61, 0x2d, 0x66, 0x6c, 0x75, 0x78, 0x2d, 0x30, 0x31 };
    if (!flux->cpu) {
        flux->cpu = ggml_backend_dev_init(ggml_backend_dev_by_type(GGML_BACKEND_DEVICE_TYPE_CPU), nullptr);
    }
    flux->engines++;
    auto * b = new ggml_backend{};
    b->guid = &guid;
    b->iface.get_name = be_name;
    b->iface.free = be_free;
    b->iface.graph_compute = be_compute;
    b->device = dev;
    return b;
}

void set_threads(ggml_backend_t, int n) {
    auto * reg = ggml_backend_dev_backend_reg(ggml_backend_get_device(flux->cpu));
    auto fn = (ggml_backend_set_n_threads_t) ggml_backend_reg_get_proc_address(reg, "ggml_backend_set_n_threads");
    if (fn) {
        fn(flux->cpu, n);
    }
}

void set_ram(size_t mib) { flux->budget = mib << 20; } // avant de charger un modèle

// Périphérique

const char * dev_name(ggml_backend_dev_t) { return "FLUX"; }
const char * dev_desc(ggml_backend_dev_t) { return "poids lus sur le SSD au moment voulu"; }
void dev_memory(ggml_backend_dev_t, size_t * free, size_t * total) { *free = *total = 0; }
enum ggml_backend_dev_type dev_kind(ggml_backend_dev_t) { return GGML_BACKEND_DEVICE_TYPE_ACCEL; }
void dev_props(ggml_backend_dev_t d, ggml_backend_dev_props * p) {
    p->name = dev_name(d);
    p->description = dev_desc(d);
    p->type = dev_kind(d);
    dev_memory(d, &p->memory_free, &p->memory_total);
    p->caps = {};
}
// llama.cpp demande ce type deux fois : pour les poids, puis, moteur créé, pour les résultats de
// calcul. Ceux-là vont en RAM ordinaire, où le processeur les lit sans copie.
ggml_backend_buffer_type_t dev_buft(ggml_backend_dev_t) {
    return flux->engines > 0 ? ggml_backend_dev_buffer_type(ggml_backend_get_device(flux->cpu)) : buffer_type();
}
bool dev_op(ggml_backend_dev_t, const ggml_tensor * op) {
    switch (op->op) {
        case GGML_OP_NONE:
        case GGML_OP_RESHAPE:
        case GGML_OP_VIEW:
        case GGML_OP_PERMUTE:
        case GGML_OP_TRANSPOSE:
            return true; // rien à calculer
        case GGML_OP_MUL_MAT:
        case GGML_OP_MUL_MAT_ID:
            break;
        case GGML_OP_GET_ROWS: {
            const ggml_tensor * w = op->src[0];
            return w->buffer && ggml_backend_buffer_get_type(w->buffer) == buffer_type() && !w->view_src && w->ne[2] == 1 && w->ne[3] == 1 &&
                   ggml_nbytes(w) >= 16 * 1024 * 1024 && op->src[1]->type == GGML_TYPE_I32 && ggml_is_contiguous(op->src[1]);
        }
        default:
            return false;
    }
    const ggml_tensor * w = op->src[0];
    return w->buffer && ggml_backend_buffer_get_type(w->buffer) == buffer_type() && !w->view_src && ggml_nbytes(w) >= 256 * 1024 &&
           op->src[1]->type == GGML_TYPE_F32;
}
bool dev_supports_buft(ggml_backend_dev_t, ggml_backend_buffer_type_t b) { return b == buffer_type() || ggml_backend_buft_is_host(b); }

ggml_backend_dev_t device() {
    static ggml_backend_device d = [] {
        ggml_backend_device x = {};
        x.iface.get_name = dev_name;
        x.iface.get_description = dev_desc;
        x.iface.get_memory = dev_memory;
        x.iface.get_type = dev_kind;
        x.iface.get_props = dev_props;
        x.iface.init_backend = be_init;
        x.iface.get_buffer_type = dev_buft;
        x.iface.supports_op = dev_op;
        x.iface.supports_buft = dev_supports_buft;
        return x;
    }();
    d.reg = registry();
    return &d;
}

const char * reg_name(ggml_backend_reg_t) { return "FLUX"; }
size_t reg_count(ggml_backend_reg_t) { return 1; }
ggml_backend_dev_t reg_get(ggml_backend_reg_t, size_t) { return device(); }
void * reg_proc(ggml_backend_reg_t, const char * name) {
    if (strcmp(name, "ggml_backend_set_n_threads") == 0) {
        return (void *) set_threads;
    }
    return strcmp(name, "flux_set_ram_mib") == 0 ? (void *) set_ram : nullptr;
}

ggml_backend_reg_t registry() {
    static ggml_backend_reg r = [] {
        ggml_backend_reg x = {};
        x.api_version = GGML_BACKEND_API_VERSION;
        x.iface.get_name = reg_name;
        x.iface.get_device_count = reg_count;
        x.iface.get_device = reg_get;
        x.iface.get_proc_address = reg_proc;
        return x;
    }();
    return &r;
}

} // namespace

FLUX_API ggml_backend_reg_t ggml_backend_init(void) {
    const std::string path = env("FLUX_MODEL"), mib = env("FLUX_RAM_MIB");
    if (path.empty() || mib.empty()) {
        return nullptr;
    }
    if (!flux) {
        auto * f = new Flux;
        f->budget = (size_t) strtoull(mib.c_str(), nullptr, 10) << 20;
        if (!f->open(path)) {
            fprintf(stderr, "flux : %s illisible\n", path.c_str());
            delete f;
            return nullptr;
        }
        flux = f;
    }
    return registry();
}
