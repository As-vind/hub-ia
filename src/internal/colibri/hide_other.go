//go:build !windows

package colibri

import "os/exec"

func hideWindow(*exec.Cmd) {}
