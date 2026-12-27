package engine

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// group : un groupe de processus. Pdeathsig tue le moteur si VsOllama est tué net.
type group struct{ pid int }

func (g *group) start(c *exec.Cmd) error {
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGTERM}
	if err := c.Start(); err != nil {
		return err
	}
	g.pid = c.Process.Pid
	syscall.Setpriority(syscall.PRIO_PGRP, g.pid, 5) // les autres applications passent devant
	return nil
}

// ask demande au moteur de se fermer lui-même.
func (g *group) ask() error { return syscall.Kill(g.pid, syscall.SIGTERM) }

func (g *group) kill() { syscall.Kill(-g.pid, syscall.SIGKILL) }

// usage additionne le temps processeur (ns) et les octets lus par le groupe.
func (g *group) usage() (n uint64) {
	stats, _ := filepath.Glob("/proc/[0-9]*/stat")
	for _, p := range stats {
		b, _ := os.ReadFile(p)
		_, rest, ok := strings.Cut(string(b), ") ") // le nom peut contenir des espaces
		f := strings.Fields(rest)
		if !ok || len(f) < 13 || f[2] != strconv.Itoa(g.pid) {
			continue
		}
		u, _ := strconv.ParseUint(f[11], 10, 64)
		k, _ := strconv.ParseUint(f[12], 10, 64)
		n += (u + k) * 10e6 // 100 tops par seconde
		io, _ := os.ReadFile(filepath.Join(filepath.Dir(p), "io"))
		for line := range strings.Lines(string(io)) {
			if v, ok := strings.CutPrefix(line, "read_bytes: "); ok {
				r, _ := strconv.ParseUint(strings.TrimSpace(v), 10, 64)
				n += r
			}
		}
	}
	return n
}
