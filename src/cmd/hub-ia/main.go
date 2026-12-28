// hub-ia : un dossier de modèles, un port, le bon moteur.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"hub-ia/internal/agent"
	"hub-ia/internal/chat"
	"hub-ia/internal/colibri"
	"hub-ia/internal/config"
	"hub-ia/internal/engine"
	"hub-ia/internal/gateway"
	"hub-ia/internal/hub"
	"hub-ia/internal/hw"
	"hub-ia/internal/pack"
	"hub-ia/internal/registry"
	"hub-ia/internal/savoir"
	"hub-ia/internal/squeeze"
	"hub-ia/internal/update"
	"hub-ia/internal/web"
)

// Remplacés à la compilation pour les essais (-ldflags -X).
var (
	version   = "2.3.0"
	api, site string
)

// repo : là où les versions sont publiées ; « update_repo » le remplace.
const repo = "As-vind/hub-ia"

func main() {
	if len(os.Args) > 1 {
		useConsole()
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "erreur :", err)
		if silent && !relaunched { // après une mise à jour, l'ancienne version revient et l'explique dans la page
			complain("Hub-IA ne peut pas démarrer.\n\n" + err.Error())
		}
		os.Exit(1)
	}
}

var (
	relaunched = update.Relaunched()
	silent     bool // sans console : une erreur doit se montrer autrement
)

func run() error {
	exe, _ := os.Executable()
	cfgPath := flag.String("config", filepath.Join(filepath.Dir(exe), "hub-ia.json"), "fichier de configuration")
	open := flag.Bool("open", false, "ouvre la page dans le navigateur")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage : hub-ia [-config fichier] [-open] [serve | scan | stop]\n  serve  surveille le dossier et ouvre l'API et la page web (par défaut)\n  scan   affiche les modèles et le moteur choisi, puis quitte\n  stop   ferme proprement le Hub-IA déjà ouvert")
	}
	flag.Parse()
	cmd := flag.Arg(0)
	if cmd != "" && cmd != "serve" && cmd != "scan" && cmd != "stop" {
		flag.Usage()
		return fmt.Errorf("commande inconnue : %s", cmd)
	}
	silent = cmd != "scan" && cmd != "stop" && hidden()
	cfg, err := config.Load(*cfgPath)
	if err != nil {
		return err
	}
	if cmd == "stop" {
		return errors.Join(quit(cfg.Listen), quit(cfg.OldListen))
	}
	release := func() {}
	if cmd != "scan" {
		if silent && len(os.Args) == 1 && byHand() {
			*open = true // sans console, un double-clic doit montrer quelque chose
		}
		page, first := "", true
		for end := time.Now().Add(2 * time.Minute); ; time.Sleep(300 * time.Millisecond) {
			if page = running(cfg.Listen, cfg.OldListen); page != "" || !silent {
				break
			}
			if release, first = claim(cfg.Listen); first {
				break
			}
			if time.Now().After(end) {
				return errors.New("Hub-IA est déjà en train de démarrer ou de se fermer, mais ne répond pas. Redémarrez Windows si cela continue")
			}
		}
		if page != "" {
			fmt.Println("Hub-IA est déjà ouvert :", page)
			if *open {
				return hw.Browse(page)
			}
			if silent {
				return nil
			}
			return errors.New("rien d'autre à lancer")
		}
		defer func() { release() }()
	}
	var icon *tray
	if silent {
		icon = newTray(*open)
		defer icon.remove()
	}
	canceled := update.Clean(exe)
	if err := cfg.Resolve(); err != nil {
		return err
	}
	times, _ := cfg.Durations() // déjà validé par Resolve
	journal := ""
	if silent {
		if journal, err = openJournal(cfg.DataDir); err != nil {
			return err
		}
	}
	if cfg.Notice != "" {
		slog.Warn(cfg.Notice)
	}

	fmt.Printf("Hub-IA %s : examen du PC et des moteurs...\n", version)
	mach := hw.Detect()
	if cfg.RAMGB > 0 {
		mach.RAM, mach.Forced = uint64(cfg.RAMGB*hw.GB), true
	}
	if cfg.VRAMGB > 0 && len(cfg.GPUsGB) == 0 {
		cfg.GPUsGB = []float64{cfg.VRAMGB}
	}
	if len(cfg.GPUsGB) > 0 {
		mach.Forced = true
		mach.GPUs = mach.GPUs[:min(len(mach.GPUs), len(cfg.GPUsGB))]
		for i, gb := range cfg.GPUsGB {
			if i == len(mach.GPUs) {
				mach.GPUs = append(mach.GPUs, hw.GPU{Name: fmt.Sprintf("carte simulée %d", i+1), Index: i})
			}
			mach.GPUs[i].VRAM = uint64(gb * hw.GB)
			mach.GPUs[i] = hw.Describe(mach.GPUs[i])
		}
	}
	engine.RestoreVulkan(cfg.LlamaServer)
	mach = engine.Scan(cfg.LlamaServer, mach)

	eng := engine.New(cfg.DataDir, times.KeepAlive, times.Load)
	reg := &registry.Registry{Stay: !cfg.ScanPC, Held: eng.Held, Dir: cfg.ModelsDir, Old: cfg.OldModels, Data: cfg.DataDir, Context: uint64(cfg.Context), Force: cfg.Engines, Extra: map[string]string{}, LlamaOK: cfg.LlamaServer != "",
		Knows: func(a string) (bool, bool) { return engine.KnowsArch(cfg.LlamaServer, a) }}
	caps := engine.Caps(cfg.LlamaServer, mach)
	reg.CanMTP, reg.CanCache = caps["draft-mtp"], caps["--moe-cache-fit"]
	reg.CanKV8 = caps["--cache-type-k"] && caps["--cache-type-v"]
	reg.CanFlux = engine.FluxModule(cfg.LlamaServer) != ""
	for _, e := range cfg.Extra {
		if len(e.Command) == 0 {
			return fmt.Errorf("extra_engines : « %s » n'a pas de commande", e.Name)
		}
		for _, f := range e.Formats {
			reg.Extra[f] = e.Name
		}
	}
	if reg.Tool, err = colibri.New(cfg.ColibriDir, cfg.Python); err != nil {
		reg.Tool, reg.ToolErr = nil, err.Error()
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if cmd == "scan" {
		slog.SetLogLoggerLevel(slog.LevelWarn)
		if err := reg.Start(ctx, mach); err != nil {
			return err
		}
		printModels(reg)
		return nil
	}

	ls, err := gateway.Listen(cfg.Listen, cfg.OldListen)
	if err != nil {
		return err
	}
	addr := ls[0].Addr().String()
	if addr == cfg.OldListen {
		slog.Warn("port occupé par un autre programme : Hub-IA garde son ancien port", "occupé", cfg.Listen, "utilisé", addr)
	}
	page := "http://" + update.Local(addr) + "/"
	if err := reg.Start(ctx, mach); err != nil {
		return err
	}
	chats, err := chat.Open(filepath.Join(cfg.DataDir, "chats"))
	if err != nil {
		return err
	}
	ag, err := agent.Open(filepath.Join(cfg.DataDir, "agent"))
	if err != nil {
		return err
	}
	webClient := web.New()
	ag.Web = webClient // l'agent cherche et lit le web par le même service que le chat
	know, err := savoir.Open(filepath.Join(cfg.DataDir, "savoir"))
	if err != nil {
		return err
	}
	ag.Savoir = know // l'agent peut interroger la base de connaissances
	hf := hub.New(cfg.HubURL, cfg.DataDir)
	down := &hub.Downloads{Hub: hf, Models: cfg.ModelsDir, Old: cfg.OldModels, OnDone: reg.Rescan}
	down.Start()
	s := &gateway.Server{Cfg: cfg, Reg: reg, Engines: eng, Version: version, Chats: chats, Hub: hf, Web: webClient, Down: down,
		Agent: ag, Savoir: know, Speech: engine.New(cfg.DataDir, times.KeepAlive, times.Load), Voice: engine.New(cfg.DataDir, times.KeepAlive, times.Load), Side: engine.New(cfg.DataDir, times.KeepAlive, times.Load)}
	s.Quit, s.Journal, s.LAN = stop, journal, gateway.LANAddress(ls[0].Addr())
	restart := false
	s.Update = &update.Updater{API: api, Site: site, Repo: or(cfg.UpdateRepo, repo), Version: version, Exe: exe, Restart: func() { restart = true; stop() }}
	if canceled != "" {
		s.Update.Fail(canceled)
	} else if cfg.CheckUpdate {
		go s.Update.Loop(ctx)
	}
	if cfg.ScanPC {
		go reg.Discover(ctx)
	}
	tellWindows(exe)
	s.Pack = installer(cfg)
	s.Squeeze = &squeeze.Squeezer{Dir: cfg.ModelsDir, OnDone: reg.Rescan, Tool: func(ctx context.Context) (string, error) { return s.Pack.Quantize(ctx, cfg.LlamaServer) }}
	s.Pack.OnDone = func() {
		reg.SetCards(engine.Scan(cfg.LlamaServer, reg.Machine()))
		slog.Info("moteur CUDA prêt, aucun redémarrage nécessaire : le prochain message l'utilisera")
		if st := eng.State(); st.Active == 0 && st.Loading == "" {
			eng.Unload() // au prochain message, le modèle repart avec CUDA ; une réponse en cours n'est pas coupée
		}
	}
	if cfg.AutoEngine && !mach.Forced {
		s.Pack.Start(ctx, mach.GPUs)
	}
	srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second}
	if cfg.AutoTune {
		go s.TuneLoop(ctx)
	}
	printModels(reg)
	fmt.Printf("\nDossier : %s\nInterface : %s\n", cfg.ModelsDir, page)
	if s.LAN != "" {
		fmt.Printf("Depuis un autre appareil du réseau : %s\n", s.LAN)
	}
	fmt.Printf("llama.cpp : %s\ncolibrì : %s\n", or(cfg.LlamaServer, "introuvable"), or(cfg.ColibriDir, reg.ToolErr))
	fmt.Printf("\nPrêt. Ouvrez %s dans votre navigateur.\nDéposez un modèle .gguf dans %s pour commencer : il apparaîtra tout seul.\n", page, cfg.ModelsDir)
	if !silent {
		fmt.Println("Cette fenêtre n'affiche que le journal ; vous pouvez la laisser de côté.")
	}
	icon.ready(page, journal, stop)

	if *open {
		if err := hw.Browse(page); err != nil {
			slog.Warn("navigateur", "err", err)
		}
	}
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		<-ctx.Done()
		icon.closing()
		s.Closing.Store(true)
		fmt.Println("arrêt : sauvegarde et libération de la mémoire...")
		s.Squeeze.Stop()
		s.Close()
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(c)
		srv.Close()
	}()
	for _, l := range ls[1:] {
		go srv.Serve(l)
	}
	if err := srv.Serve(ls[0]); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	<-closed
	s.Close() // au cas où une requête aurait relancé un moteur pendant l'arrêt
	if restart {
		icon.remove()
		release() // la nouvelle version prend la place
		return update.Relaunch(exe, os.Args[1:], addr, 90*time.Second)
	}
	return nil
}

// running rend la page du Hub-IA déjà ouvert à l'une de ces adresses, ou "". Celui qui se ferme ne compte pas.
func running(addrs ...string) string {
	for _, a := range addrs {
		if a != "" && update.Ready(a) {
			return "http://" + update.Local(a) + "/"
		}
	}
	return ""
}

// quit demande au Hub-IA ouvert de se fermer, et attend que ce soit fait.
func quit(addr string) error {
	if addr == "" || update.Ping(addr) == "" {
		return nil
	}
	res, err := http.Post("http://"+update.Local(addr)+"/vs/quit", "application/json", nil)
	if err != nil {
		return err
	}
	res.Body.Close()
	for range 60 {
		if update.Ping(addr) == "" {
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return errors.New("Hub-IA ne se ferme pas")
}

// installer ne vise que les moteurs livrés à côté de l'exécutable.
func installer(cfg *config.Config) *pack.Installer {
	exe, _ := os.Executable()
	here := filepath.Join(filepath.Dir(exe), "engines")
	i := &pack.Installer{Drop: here}
	if runtime.GOOS != "windows" || runtime.GOARCH != "amd64" {
		return i
	}
	if d := filepath.Join(here, "llama.cpp"); strings.EqualFold(filepath.Dir(cfg.LlamaServer), d) {
		i.Llama = d
	}
	if d := filepath.Join(here, "colibri"); strings.EqualFold(filepath.Clean(cfg.ColibriDir), d) {
		i.Colibri, i.CUDA = d, engine.ColibriCUDA(d)
	}
	return i
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func printModels(reg *registry.Registry) {
	m := reg.Machine()
	fmt.Printf("%s, %d cœurs de calcul\n", or(strings.TrimSpace(m.CPU), "processeur"), m.Physical)
	for _, g := range m.GPUs {
		fmt.Printf("%s, %.0f Go : %s\n", g.Name, float64(g.VRAM)/(1<<30), or(g.Why, "utilisée "+g.Device))
	}
	fmt.Printf("RAM %.0f Go (%.0f Go/s)  |  VRAM utilisable %.1f Go  |  disque %.1f Go/s%s\n", float64(m.RAM)/hw.GB, m.RAMGBs, float64(m.UsableVRAM())/hw.GB, m.DiskGBs,
		map[bool]string{true: "", false: " (supposé)"}[m.DiskReal])
	for _, x := range reg.List() {
		d := x.Decision
		fmt.Printf("\n%s  [%s %s, %.2f Go]\n  %s, %s : %s\n", x.ID, x.Arch, x.Quant, float64(x.Size)/hw.GB, or(d.Engine, "aucun moteur"), d.Mode, d.Reason)
		if d.Setting != "" {
			fmt.Printf("  réglage : %s, contexte de %d tokens\n", d.Setting, x.Context)
		}
		if d.Measured > 0 {
			fmt.Printf("  mesuré : %.1f tok/s\n", d.Measured)
		} else if d.High > 0 {
			fmt.Printf("  estimé : %.2g à %.2g tok/s\n", d.Low, d.High)
		}
		if d.Warning != "" {
			fmt.Println("  attention :", d.Warning)
		}
	}
}
