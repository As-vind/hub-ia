//go:build !windows

package hw

import (
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

func memory() (total, avail uint64) {
	if runtime.GOOS == "darwin" {
		b, _ := exec.Command("sysctl", "-n", "hw.memsize").Output()
		total, _ = strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
		return total, total / 2
	}
	b, _ := os.ReadFile("/proc/meminfo")
	for line := range strings.Lines(string(b)) {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		v, _ := strconv.ParseUint(f[1], 10, 64)
		switch f[0] {
		case "MemTotal:":
			total = v << 10
		case "MemAvailable:":
			avail = v << 10
		}
	}
	return
}

// HideWindow évite l'éclair d'une console noire sous Windows.
func HideWindow(*exec.Cmd) {}

// otherGPUs : hors Windows, seules les cartes NVIDIA sont détectées par le MVP.
func otherGPUs(bool) []GPU { return nil }

// FreeSpace donne la place libre pour l'utilisateur sur le volume de dir.
func FreeSpace(dir string) uint64 {
	var st syscall.Statfs_t
	if syscall.Statfs(dir, &st) != nil {
		return 0
	}
	return uint64(st.Bavail) * uint64(st.Bsize)
}

// cpu compte les cœurs physiques d'après /proc/cpuinfo.
func cpu() (name string, cores int) {
	if runtime.GOOS == "darwin" {
		b, _ := exec.Command("sysctl", "-n", "hw.perflevel0.physicalcpu").Output()
		cores, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		return "", max(cores, 1)
	}
	b, _ := os.ReadFile("/proc/cpuinfo")
	seen := map[string]bool{}
	pkg := ""
	for line := range strings.Lines(string(b)) {
		k, v, _ := strings.Cut(line, ":")
		switch v = strings.TrimSpace(v); strings.TrimSpace(k) {
		case "model name":
			name = v
		case "physical id":
			pkg = v
		case "core id":
			seen[pkg+"/"+v] = true
		}
	}
	if len(seen) == 0 {
		return name, runtime.NumCPU()
	}
	return name, len(seen)
}

// Drives liste les racines des disques à parcourir pour retrouver un fichier.
func Drives() []string { return []string{"/mnt", "/media", "/Volumes"} }
