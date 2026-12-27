package hw

import (
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

type memoryCounters struct {
	size, faults                                                                         uint32
	peakWorkingSet, workingSet, peakPaged, paged, peakNonPaged, nonPaged, page, peakPage uintptr
	private                                                                              uintptr
}

var getProcessMemoryInfo = windows.NewLazySystemDLL("psapi.dll").NewProc("GetProcessMemoryInfo")

func processes(add func(string, uint64)) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return
	}
	defer windows.CloseHandle(snap)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, e.ProcessID)
		if err != nil {
			continue // programme du système ou d'une autre personne
		}
		var c memoryCounters
		c.size = uint32(unsafe.Sizeof(c))
		if r, _, _ := getProcessMemoryInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&c)), uintptr(c.size)); r != 0 {
			// La part privée encore en RAM : ni fichiers partagés, ni ce qui dort dans le fichier d'échange.
			add(strings.TrimSuffix(strings.TrimSuffix(windows.UTF16ToString(e.ExeFile[:]), ".exe"), ".EXE"), uint64(min(max(c.private, c.page), c.workingSet)))
		}
		windows.CloseHandle(h)
	}
}
