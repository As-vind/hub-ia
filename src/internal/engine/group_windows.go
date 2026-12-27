package engine

import (
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// group : un Job Object. Fermer sa poignée tue tout l'arbre, y compris quand
// VsOllama plante ou est tué depuis le Gestionnaire des tâches. Tuer le seul
// processus Python laisserait le moteur de colibrì orphelin, avec toute sa mémoire.
type group struct {
	job windows.Handle
	pid int
}

func (g *group) start(c *exec.Cmd) error {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		windows.CloseHandle(job)
		return err
	}
	// Priorité sous la normale : une longue analyse prend tout le processeur libre, mais
	// jamais avant les autres applications du PC.
	// Démarrage suspendu : aucun petit-enfant ne peut naître avant l'entrée dans le job.
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_SUSPENDED | windows.BELOW_NORMAL_PRIORITY_CLASS}
	if err := c.Start(); err != nil {
		windows.CloseHandle(job)
		return err
	}
	pid := uint32(c.Process.Pid)
	err = assign(job, pid)
	if err == nil {
		err = resume(pid)
	}
	if err != nil {
		c.Process.Kill()
		c.Wait()
		windows.CloseHandle(job)
		return err
	}
	g.job, g.pid = job, int(pid)
	return nil
}

func assign(job windows.Handle, pid uint32) error {
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	return windows.AssignProcessToJobObject(job, h)
}

func resume(pid uint32) error {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(snap)
	e := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
	for err = windows.Thread32First(snap, &e); err == nil; err = windows.Thread32Next(snap, &e) {
		if e.OwnerProcessID == pid {
			t, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, e.ThreadID)
			if err != nil {
				return err
			}
			defer windows.CloseHandle(t)
			_, err = windows.ResumeThread(t)
			return err
		}
	}
	return err
}

// AskArg : argument caché avec lequel VsOllama se relance pour envoyer un Ctrl+C.
const AskArg = "-interrompre"

// ask demande au moteur de se fermer lui-même. Windows n'a pas de SIGTERM : il faut un
// Ctrl+C dans la console cachée du moteur. Un processus n'a qu'une console, donc un
// second VsOllama s'en charge, sans perdre la fenêtre du premier.
func (g *group) ask() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	c := exec.Command(exe, AskArg, strconv.Itoa(g.pid))
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.DETACHED_PROCESS}
	return c.Run()
}

// Interrupt envoie Ctrl+C à la console du processus pid. Le processus appelant ne doit pas avoir de console.
func Interrupt(pid int) error {
	k := windows.NewLazySystemDLL("kernel32.dll")
	if r, _, err := k.NewProc("AttachConsole").Call(uintptr(pid)); r == 0 {
		return err
	}
	k.NewProc("SetConsoleCtrlHandler").Call(0, 1) // ne pas s'interrompre soi-même
	return windows.GenerateConsoleCtrlEvent(windows.CTRL_C_EVENT, 0)
}

// kill peut être appelé deux fois, y compris depuis deux goroutines : on termine
// le job sans fermer la poignée, que la fin de VsOllama fermera.
func (g *group) kill() { windows.TerminateJobObject(g.job, 1) }

// usage additionne le temps processeur (ns) et les octets lus par tout l'arbre.
func (g *group) usage() uint64 {
	var a struct {
		userTime, kernelTime, periodUser, periodKernel int64 // unités de 100 ns
		faults, processes, active, terminated          uint32
		readOps, writeOps, otherOps                    uint64
		readBytes, writeBytes, otherBytes              uint64
	}
	const basicAndIO = 8 // JobObjectBasicAndIoAccountingInformation
	if windows.QueryInformationJobObject(g.job, basicAndIO, uintptr(unsafe.Pointer(&a)), uint32(unsafe.Sizeof(a)), nil) != nil {
		return 0
	}
	return uint64(a.userTime+a.kernelTime)*100 + a.readBytes
}

var getProcessMemoryInfo = windows.NewLazySystemDLL("kernel32.dll").NewProc("K32GetProcessMemoryInfo")

// memory additionne la RAM occupée par tout l'arbre, fichiers projetés compris : Windows ne
// les compte comme disponibles qu'une fois le processus terminé.
func (g *group) memory() (n uint64) {
	var l struct {
		assigned, listed uint32
		pids             [64]uintptr
	}
	const processIDList = 3 // JobObjectBasicProcessIdList
	if windows.QueryInformationJobObject(g.job, processIDList, uintptr(unsafe.Pointer(&l)), uint32(unsafe.Sizeof(l)), nil) != nil {
		return 0
	}
	for _, pid := range l.pids[:min(int(l.listed), len(l.pids))] {
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
		if err != nil {
			continue
		}
		var c struct { // PROCESS_MEMORY_COUNTERS
			size, faults                   uint32
			peak, working                  uintptr
			pagedPeak, paged, nonPagedPeak uintptr
			nonPaged, pagefile, filePeak   uintptr
		}
		c.size = uint32(unsafe.Sizeof(c))
		if r, _, _ := getProcessMemoryInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&c)), uintptr(c.size)); r != 0 {
			n += uint64(c.working)
		}
		windows.CloseHandle(h)
	}
	return n
}
