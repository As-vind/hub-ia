package hw

import (
	"encoding/binary"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

type memoryStatusEx struct {
	length, load                                     uint32
	totalPhys, availPhys, totalPage, availPage       uint64
	totalVirtual, availVirtual, availExtendedVirtual uint64
}

var globalMemoryStatusEx = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")

func memory() (total, avail uint64) {
	var m memoryStatusEx
	m.length = uint32(unsafe.Sizeof(m))
	if r, _, _ := globalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&m))); r == 0 {
		return 0, 0
	}
	// Windows ne peut accorder plus que la mémoire engageable restante.
	return m.totalPhys, min(m.availPhys, m.availPage)
}

// HideWindow évite l'éclair d'une console noire sous Windows.
func HideWindow(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
}

// openDirect contourne le cache de Windows ; tampon, décalage et longueur doivent être alignés.
func openDirect(path string) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_NO_BUFFERING, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}

// otherGPUs lit les cartes AMD et Intel dans le registre : Win32_VideoController
// plafonne la mémoire à 4 Go, HardwareInformation.qwMemorySize non.
func otherGPUs(haveNvidia bool) (out []GPU) {
	const class = `SYSTEM\CurrentControlSet\Control\Class\{4d36e968-e325-11ce-bfc1-08002be10318}`
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, class, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return nil
	}
	defer k.Close()
	names, _ := k.ReadSubKeyNames(-1)
	for _, n := range names {
		s, err := registry.OpenKey(registry.LOCAL_MACHINE, class+`\`+n, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		name, _, _ := s.GetStringValue("DriverDesc")
		size, _, err := s.GetIntegerValue("HardwareInformation.qwMemorySize")
		if err != nil {
			if b, _, e := s.GetBinaryValue("HardwareInformation.qwMemorySize"); e == nil && len(b) >= 8 {
				size = binary.LittleEndian.Uint64(b)
			}
		}
		s.Close()
		l := strings.ToLower(name)
		vendor := ""
		switch {
		case strings.Contains(l, "nvidia"):
			if haveNvidia {
				continue
			}
			vendor = "NVIDIA"
		case strings.Contains(l, "amd"), strings.Contains(l, "radeon"):
			vendor = "AMD"
		case strings.Contains(l, "intel"):
			vendor = "Intel"
		}
		// Moins de 3 Go dédiés : carte intégrée, qui partage la RAM et n'ajoute aucune capacité.
		if vendor == "" || size < 3e9 {
			continue
		}
		out = append(out, GPU{Name: name, Vendor: vendor, VRAM: size, GBs: cardGBs(name, size)})
	}
	return
}

// FreeSpace donne la place libre pour l'utilisateur sur le volume de dir.
func FreeSpace(dir string) uint64 {
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0
	}
	var free uint64
	if windows.GetDiskFreeSpaceEx(p, &free, nil, nil) != nil {
		return 0
	}
	return free
}

var getLogicalProcessorInformationEx = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetLogicalProcessorInformationEx")

// cpu compte les cœurs physiques de la meilleure classe : sur un processeur hybride,
// les cœurs économes ralentiraient tous les autres à chaque couche.
func cpu() (name string, cores int) {
	if k, err := registry.OpenKey(registry.LOCAL_MACHINE, `HARDWARE\DESCRIPTION\System\CentralProcessor\0`, registry.QUERY_VALUE); err == nil {
		name, _, _ = k.GetStringValue("ProcessorNameString")
		k.Close()
	}
	var n uint32
	getLogicalProcessorInformationEx.Call(0, 0, uintptr(unsafe.Pointer(&n))) // 0 : RelationProcessorCore
	if n == 0 {
		return strings.TrimSpace(name), runtime.NumCPU() / 2
	}
	b := make([]byte, n)
	if r, _, _ := getLogicalProcessorInformationEx.Call(0, uintptr(unsafe.Pointer(&b[0])), uintptr(unsafe.Pointer(&n))); r == 0 {
		return strings.TrimSpace(name), runtime.NumCPU() / 2
	}
	// Chaque entrée : Relationship u32, Size u32, Flags u8, EfficiencyClass u8, ...
	byClass := map[byte]int{}
	best := byte(0)
	for off := uint32(0); off+10 <= n; {
		size := binary.LittleEndian.Uint32(b[off+4:])
		if size == 0 {
			break
		}
		c := b[off+9]
		byClass[c]++
		best = max(best, c)
		off += size
	}
	return strings.TrimSpace(name), byClass[best]
}

// Drives liste les racines des disques locaux, clés USB comprises.
func Drives() (out []string) {
	mask, _ := windows.GetLogicalDrives()
	for i := range 26 {
		root := string(rune('A'+i)) + `:\`
		if mask&(1<<i) == 0 {
			continue
		}
		p, _ := windows.UTF16PtrFromString(root)
		if t := windows.GetDriveType(p); t == windows.DRIVE_FIXED || t == windows.DRIVE_REMOVABLE {
			out = append(out, root)
		}
	}
	return
}
