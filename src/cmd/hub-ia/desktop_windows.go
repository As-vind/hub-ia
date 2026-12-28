package main

import (
	"encoding/binary"
	"log"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"hub-ia/internal/hw"
	"hub-ia/setup"
)

// Hub-IA est compilé sans console (-H windowsgui) : rien ne s'affiche, et rien ne peut être
// fermé par erreur. Son icône, près de l'horloge, rouvre la page, montre le journal et le quitte.

var (
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")
	user32   = windows.NewLazySystemDLL("user32.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")

	consoleWindow = kernel32.NewProc("GetConsoleWindow")
	attachConsole = kernel32.NewProc("AttachConsole")
	freeConsole   = kernel32.NewProc("FreeConsole")

	notifyIcon    = shell32.NewProc("Shell_NotifyIconW")
	defWindowProc = user32.NewProc("DefWindowProcW")
)

// useConsole : lancé avec des options depuis un terminal, Hub-IA y écrit, sauf si la sortie est redirigée.
func useConsole() {
	if r, _, _ := consoleWindow.Call(); r != 0 {
		return
	}
	if r, _, _ := attachConsole.Call(uintptr(^uint32(0))); r == 0 { // ATTACH_PARENT_PROCESS
		return
	}
	for _, p := range []**os.File{&os.Stdout, &os.Stderr} {
		if t, err := windows.GetFileType(windows.Handle((*p).Fd())); err == nil && t != windows.FILE_TYPE_UNKNOWN {
			continue
		}
		if f, err := os.OpenFile("CONOUT$", os.O_RDWR, 0); err == nil {
			*p = f
		}
	}
	log.SetOutput(os.Stderr)
}

// hidden dit si Hub-IA tourne sans fenêtre à lui. Il quitte alors le terminal d'où il a été
// lancé : fermer ce terminal ne doit pas l'arrêter.
func hidden() bool {
	freeConsole.Call()
	r, _, _ := consoleWindow.Call()
	return r == 0
}

// byHand reconnaît le double-clic sur le programme. Le raccourci « Démarrer avec Windows » des
// versions d'avant demande une fenêtre réduite, et une mise à jour ne demande rien.
func byHand() bool {
	var si windows.StartupInfo
	windows.GetStartupInfo(&si)
	return si.Flags&windows.STARTF_USESHOWWINDOW != 0 && (si.ShowWindow == windows.SW_SHOWNORMAL || si.ShowWindow == windows.SW_SHOWMAXIMIZED || si.ShowWindow == windows.SW_SHOWDEFAULT)
}

// complain montre une erreur qui empêche Hub-IA de démarrer.
func complain(msg string) {
	text, _ := windows.UTF16PtrFromString(strings.ReplaceAll(msg, "\x00", ""))
	title, _ := windows.UTF16PtrFromString("Hub-IA")
	windows.MessageBox(0, text, title, windows.MB_ICONERROR|windows.MB_SETFOREGROUND)
}

// claim réserve cette adresse à un seul Hub-IA dès les premières secondes : le port n'est pris
// qu'une fois le PC examiné, et un second double-clic en lancerait deux.
func claim(addr string) (release func(), first bool) {
	name, err := windows.UTF16PtrFromString(`Local\Hub-IA ` + strings.ReplaceAll(addr, `\`, "/"))
	if err != nil {
		return func() {}, true
	}
	h, err := windows.CreateMutex(nil, false, name)
	if err == windows.ERROR_ALREADY_EXISTS {
		windows.CloseHandle(h)
		return nil, false
	}
	if err != nil {
		return func() {}, true
	}
	return sync.OnceFunc(func() { windows.CloseHandle(h) }), true
}

const (
	trayMsg = 0x8001 // WM_APP + 1

	wmDestroy, wmClose, wmEndSession = 0x02, 0x10, 0x16
	wmNull, wmLButtonUp, wmRButtonUp = 0x00, 0x202, 0x205
	balloonClick                     = 0x405

	nimAdd, nimModify, nimDelete                 = 0, 1, 2
	nifMessage, nifIcon, nifTip, nifInfo         = 1, 2, 4, 16
	menuOpen, menuJournal, menuQuit              = 1, 2, 3
	mfGrayed, mfSeparator, mfDefault     uintptr = 1, 0x800, 0x1000
)

type notifyData struct { // NOTIFYICONDATAW
	size                uint32
	wnd                 windows.HWND
	id, flags, callback uint32
	icon                uintptr
	tip                 [128]uint16
	state, stateMask    uint32
	info                [256]uint16
	version             uint32
	infoTitle           [64]uint16
	infoFlags           uint32
	guid                windows.GUID
	balloonIcon         uintptr
}

type tray struct {
	mu            sync.Mutex
	d             notifyData
	page, journal string
	want, ending  bool // page demandée avant d'être prête ; arrêt en cours
	quit          func()
	again         uint32 // message envoyé quand l'Explorateur redémarre
}

// newTray pose l'icône tout de suite : le démarrage peut prendre plusieurs secondes.
func newTray(tell bool) *tray {
	t := &tray{}
	up := make(chan struct{})
	go t.loop(tell, up)
	<-up
	return t
}

func (t *tray) loop(tell bool, up chan struct{}) {
	runtime.LockOSThread() // les messages d'une fenêtre n'arrivent qu'au fil qui l'a créée
	user32.NewProc("SetProcessDPIAware").Call()
	class, _ := windows.UTF16PtrFromString("Hub-IA")
	msg, _ := windows.UTF16PtrFromString("TaskbarCreated")
	again, _, _ := user32.NewProc("RegisterWindowMessageW").Call(uintptr(unsafe.Pointer(msg)))
	t.again = uint32(again)
	inst, _, _ := kernel32.NewProc("GetModuleHandleW").Call(0)
	wc := struct { // WNDCLASSEXW
		size, style               uint32
		proc                      uintptr
		clsExtra, wndExtra        int32
		inst, icon, cursor, brush uintptr
		menu, name                *uint16
		small                     uintptr
	}{proc: windows.NewCallback(t.handle), inst: inst, name: class}
	wc.size = uint32(unsafe.Sizeof(wc))
	user32.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&wc)))
	// Une vraie fenêtre, jamais montrée : celles « à messages seulement » ne sont pas prévenues de l'arrêt de Windows.
	wnd, _, _ := user32.NewProc("CreateWindowExW").Call(0, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(class)), 0, 0, 0, 0, 0, 0, 0, inst, 0)

	t.mu.Lock()
	t.d = notifyData{wnd: windows.HWND(wnd), id: 1, callback: trayMsg, icon: loadIcon()}
	t.d.size = uint32(unsafe.Sizeof(t.d))
	t.tip("Hub-IA démarre")
	if tell {
		put(t.d.infoTitle[:], "Hub-IA démarre")
		put(t.d.info[:], "La page s'ouvre dans quelques secondes. Cette icône, près de l'horloge, sert à la rouvrir ou à quitter Hub-IA.")
	}
	t.notify(nimAdd, nifMessage|nifIcon|nifTip|map[bool]uint32{true: nifInfo}[tell])
	t.mu.Unlock()
	close(up)

	var m struct { // MSG
		wnd            uintptr
		msg            uint32
		wparam, lparam uintptr
		time           uint32
		x, y           int32
		private        uint32
	}
	get, dispatch := user32.NewProc("GetMessageW"), user32.NewProc("DispatchMessageW")
	for {
		if r, _, _ := get.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0); int32(r) <= 0 {
			return
		}
		dispatch.Call(uintptr(unsafe.Pointer(&m)))
	}
}

func (t *tray) handle(wnd, msg, wparam, lparam uintptr) uintptr {
	switch uint32(msg) {
	case trayMsg:
		switch uint32(lparam) {
		case wmLButtonUp, balloonClick:
			t.open()
		case wmRButtonUp:
			t.menu(wnd)
		}
		return 0
	case wmClose:
		t.leave()
		return 0
	case wmEndSession:
		if wparam != 0 { // Windows s'arrête : il coupe Hub-IA dès que cette fonction répond
			t.leave()
			time.Sleep(time.Minute)
		}
		return 0
	case t.again:
		t.mu.Lock()
		t.notify(nimAdd, nifMessage|nifIcon|nifTip)
		t.mu.Unlock()
		return 0
	}
	r, _, _ := defWindowProc.Call(wnd, msg, wparam, lparam)
	return r
}

func (t *tray) menu(wnd uintptr) {
	t.mu.Lock()
	journal, ending := t.journal, t.ending
	t.mu.Unlock()
	m, _, _ := user32.NewProc("CreatePopupMenu").Call()
	defer user32.NewProc("DestroyMenu").Call(m)
	add := func(flags, id uintptr, text string) {
		p, _ := windows.UTF16PtrFromString(text)
		user32.NewProc("AppendMenuW").Call(m, flags, id, uintptr(unsafe.Pointer(p)))
	}
	gray := func(b bool) uintptr { return map[bool]uintptr{true: mfGrayed}[b] }
	add(gray(ending), menuOpen, "Ouvrir Hub-IA")
	add(gray(journal == ""), menuJournal, "Voir le journal")
	add(mfSeparator, 0, "")
	add(gray(ending), menuQuit, "Quitter Hub-IA")
	user32.NewProc("SetMenuDefaultItem").Call(m, menuOpen, 0)
	var at struct{ x, y int32 }
	user32.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&at)))
	// Sans ces deux appels, le menu ne se ferme pas quand on clique ailleurs.
	user32.NewProc("SetForegroundWindow").Call(wnd)
	defer user32.NewProc("PostMessageW").Call(wnd, wmNull, 0, 0)
	const returnID = 0x100
	id, _, _ := user32.NewProc("TrackPopupMenu").Call(m, returnID, uintptr(at.x), uintptr(at.y), 0, wnd, 0)
	switch id {
	case menuOpen:
		t.open()
	case menuJournal:
		hw.OpenFolder(journal)
	case menuQuit:
		t.leave()
	}
}

func (t *tray) open() {
	t.mu.Lock()
	page := t.page
	t.want = page == ""
	t.mu.Unlock()
	if page != "" {
		hw.Browse(page)
	}
}

func (t *tray) leave() {
	t.mu.Lock()
	quit := t.quit
	t.mu.Unlock()
	if quit == nil { // encore à l'examen du PC : aucun moteur, rien à enregistrer
		t.remove()
		os.Exit(0)
	}
	t.closing()
	quit()
}

func (t *tray) ready(page, journal string, quit func()) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.page, t.journal, t.quit = page, journal, quit
	want := t.want
	t.tip("Hub-IA : cliquez pour ouvrir la page")
	t.notify(nimModify, nifTip)
	t.mu.Unlock()
	if want {
		hw.Browse(page)
	}
}

func (t *tray) closing() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.ending = true
	t.tip("Hub-IA se ferme")
	t.notify(nimModify, nifTip)
	t.mu.Unlock()
}

func (t *tray) remove() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.notify(nimDelete, 0)
	t.mu.Unlock()
}

func (t *tray) tip(s string) { clear(t.d.tip[:]); put(t.d.tip[:], s) }

func (t *tray) notify(what uintptr, flags uint32) {
	t.d.flags = flags
	notifyIcon.Call(what, uintptr(unsafe.Pointer(&t.d)))
}

func put(dst []uint16, s string) {
	u, _ := syscall.UTF16FromString(s)
	copy(dst[:len(dst)-1], u)
}

// loadIcon prend dans le fichier .ico la plus petite image assez grande pour la barre des tâches.
func loadIcon() uintptr {
	const smallWidth = 49 // SM_CXSMICON
	want, _, _ := user32.NewProc("GetSystemMetrics").Call(smallWidth)
	ico := setup.Icon
	entries := slices.Collect(slices.Chunk(ico[6:6+16*int(binary.LittleEndian.Uint16(ico[4:]))], 16))
	width := func(e []byte) int { return (int(e[0])+255)%256 + 1 } // 0 veut dire 256
	slices.SortFunc(entries, func(a, b []byte) int { return width(a) - width(b) })
	i := slices.IndexFunc(entries, func(e []byte) bool { return width(e) >= int(want) })
	if i < 0 {
		i = len(entries) - 1
	}
	size, at := binary.LittleEndian.Uint32(entries[i][8:]), binary.LittleEndian.Uint32(entries[i][12:])
	h, _, _ := user32.NewProc("CreateIconFromResourceEx").Call(uintptr(unsafe.Pointer(&ico[at])), uintptr(size), 1, 0x30000, want, want, 0)
	return h
}
