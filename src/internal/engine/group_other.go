//go:build !linux && !windows

package engine

import (
	"os/exec"
	"syscall"
)

// group : un groupe de processus.
type group struct{ pid int }

func (g *group) start(c *exec.Cmd) error {
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := c.Start(); err != nil {
		return err
	}
	g.pid = c.Process.Pid
	return nil
}

// ask demande au moteur de se fermer lui-même.
func (g *group) ask() error { return syscall.Kill(g.pid, syscall.SIGTERM) }

func (g *group) kill() { syscall.Kill(-g.pid, syscall.SIGKILL) }

func (g *group) usage() uint64 { return 0 } // inconnu : jamais signalé comme bloqué

func (g *group) memory() uint64 { return 0 }
