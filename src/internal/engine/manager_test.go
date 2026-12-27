package engine

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// Le binaire de test sert aussi de faux moteur : les tests tournent ainsi sur
// Linux comme sur Windows, sans modèle.
func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Args[1] == "fake" {
		fake(os.Args[2], os.Args[3])
		return
	}
	os.Exit(m.Run())
}

func fake(port, mode string) {
	if mode == "crash" {
		fmt.Println("load_failed: mémoire insuffisante")
		os.Exit(3)
	}
	start := time.Now()
	if dir := os.Getenv("FAKE_STATES"); dir != "" { // à la manière de llama-server
		os.WriteFile(filepath.Join(dir, "vieux.cache"), nil, 0o644)
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
		go func() {
			<-sig
			os.WriteFile(filepath.Join(dir, "etat.cache"), []byte("ok"), 0o644)
			os.Exit(0)
		}()
	}
	go func() { // arrêt propre à la manière de colibrì
		stop := filepath.Join(os.TempDir(), "coli-serve-"+port+".stop")
		for ; ; time.Sleep(20 * time.Millisecond) {
			if _, err := os.Stat(stop); err == nil {
				os.WriteFile(os.Getenv("FAKE_SAVED"), []byte("ok"), 0o644)
				os.Exit(0)
			}
		}
	}()
	http.ListenAndServe("127.0.0.1:"+port, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if mode == "slow" || time.Since(start) < 200*time.Millisecond {
			w.WriteHeader(503)
		}
	}))
}

func spec(id, mode string) Spec {
	return Spec{Key: id, ModelID: id, Engine: "faux", Cmd: []string{os.Args[0], "fake", "{port}", mode}, Health: "/health"}
}

func must(t *testing.T, m *Manager, s Spec) (*Proc, func(*time.Duration)) {
	t.Helper()
	p, rel, err := m.Acquire(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	return p, rel
}

func TestReuseAndSwitch(t *testing.T) {
	m := New(t.TempDir(), time.Minute, 20*time.Second)
	defer m.Unload()
	a, rel := must(t, m, spec("a", "ok"))
	a2, rel2 := must(t, m, spec("a", "ok"))
	if a != a2 {
		t.Fatal("même modèle : le processus aurait dû être réutilisé")
	}
	got := make(chan *Proc)
	go func() {
		b, r, err := m.Acquire(context.Background(), spec("b", "ok"))
		if err == nil {
			r(nil)
		}
		got <- b
	}()
	select {
	case <-got:
		t.Fatal("bascule faite alors que « a » répondait encore")
	case <-time.After(300 * time.Millisecond):
	}
	rel(nil)
	if !a.alive() {
		t.Fatal("« a » arrêté avant la fin de sa seconde requête")
	}
	rel2(nil)
	if b := <-got; b == nil || a.alive() || m.State().Model != "b" {
		t.Fatalf("bascule ratée : %+v", m.State())
	}
}

func TestConcurrentSwitches(t *testing.T) {
	m := New(t.TempDir(), time.Minute, 20*time.Second)
	defer m.Unload()
	var wg sync.WaitGroup
	for i := range 9 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id := string(rune('a' + i%3))
			p, rel, err := m.Acquire(context.Background(), spec(id, "ok"))
			if err != nil {
				t.Error(err)
				return
			}
			defer rel(nil)
			if !p.alive() || p.Key != id {
				t.Error("mauvais moteur")
			}
		}()
	}
	wg.Wait()
}

func TestKeepAlive(t *testing.T) {
	m := New(t.TempDir(), 150*time.Millisecond, 20*time.Second)
	defer m.Unload()
	p, rel := must(t, m, spec("a", "ok"))
	time.Sleep(300 * time.Millisecond)
	if !p.alive() {
		t.Fatal("déchargé pendant une requête")
	}
	rel(nil)
	select {
	case <-p.done:
	case <-time.After(10 * time.Second):
		t.Fatal("jamais déchargé")
	}
	forever := time.Duration(-1)
	p, rel = must(t, m, spec("a", "ok"))
	rel(&forever)
	time.Sleep(400 * time.Millisecond)
	if !p.alive() {
		t.Fatal("keep_alive -1 ignoré")
	}
}

func TestCrashIsExplained(t *testing.T) {
	m := New(t.TempDir(), time.Minute, 20*time.Second)
	_, _, err := m.Acquire(context.Background(), spec("a", "crash"))
	if err == nil || !strings.Contains(err.Error(), "mémoire insuffisante") {
		t.Fatalf("le journal du moteur manque : %v", err)
	}
	_, rel := must(t, m, spec("a", "ok")) // un échec ne bloque pas la suite
	rel(nil)
	m.Unload()
}

func TestUnloadCancelsLoad(t *testing.T) {
	m := New(t.TempDir(), time.Minute, time.Minute)
	done := make(chan error)
	go func() {
		_, _, err := m.Acquire(context.Background(), spec("a", "slow"))
		done <- err
	}()
	for m.State().Loading == "" {
		time.Sleep(10 * time.Millisecond)
	}
	m.Unload()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("chargement non annulé")
		}
	case <-time.After(20 * time.Second):
		t.Fatal("Unload n'a pas interrompu le chargement")
	}
}

func TestGracefulStop(t *testing.T) {
	saved := filepath.Join(t.TempDir(), "saved")
	m := New(t.TempDir(), time.Minute, 20*time.Second)
	s := spec("a", "ok")
	s.Stop, s.Env = stopColibri, []string{"FAKE_SAVED=" + saved}
	_, rel := must(t, m, s)
	rel(nil)
	m.Unload()
	if _, err := os.Stat(saved); err != nil {
		t.Fatal("arrêt brutal : le moteur n'a pas pu sauvegarder")
	}
}

func TestStatesKeptOrForgotten(t *testing.T) {
	for _, forget := range []bool{false, true} {
		dir := t.TempDir()
		m := New(t.TempDir(), time.Minute, 20*time.Second)
		s := spec("a", "ok")
		s.States, s.Env = dir, []string{"FAKE_STATES=" + dir}
		_, rel := must(t, m, s)
		rel(nil)
		if forget {
			m.Forget(dir)
		}
		m.Unload()
		left, _ := filepath.Glob(filepath.Join(dir, "*.cache"))
		if want := map[bool]int{false: 2, true: 0}[forget]; len(left) != want {
			t.Fatalf("oubli=%v : %v, attendu %d états", forget, left, want)
		}
	}
}
