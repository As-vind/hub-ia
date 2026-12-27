package engine

import (
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32           = windows.NewLazySystemDLL("kernel32.dll")
	powerCreateRequest = kernel32.NewProc("PowerCreateRequest")
	powerSetRequest    = kernel32.NewProc("PowerSetRequest")
	powerClearRequest  = kernel32.NewProc("PowerClearRequest")
)

// keepAwake empêche la mise en veille automatique pendant un calcul (visible dans
// « powercfg /requests »). Fermer le capot ou choisir « Mettre en veille » suspend
// quand même le PC : le calcul reprend alors là où il en était au réveil.
func keepAwake() func() {
	why, _ := windows.UTF16PtrFromString("VsOllama : un modèle travaille")
	reason := struct {
		version, flags uint32
		text           *uint16
		_              [2]uintptr // place de la variante « Detailed » de l'union
	}{flags: 1, text: why}
	h, _, _ := powerCreateRequest.Call(uintptr(unsafe.Pointer(&reason)))
	if h == 0 || windows.Handle(h) == windows.InvalidHandle {
		return func() {}
	}
	const system, execution = 1, 3
	powerSetRequest.Call(h, system)
	powerSetRequest.Call(h, execution) // veille moderne des portables
	return sync.OnceFunc(func() {
		powerClearRequest.Call(h, system)
		powerClearRequest.Call(h, execution)
		windows.CloseHandle(windows.Handle(h))
	})
}
