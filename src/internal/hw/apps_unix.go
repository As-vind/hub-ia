//go:build !windows

package hw

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func processes(add func(string, uint64)) {
	files, _ := filepath.Glob("/proc/[0-9]*/status")
	for _, p := range files {
		b, _ := os.ReadFile(p)
		name, ram := "", uint64(0)
		for line := range strings.Lines(string(b)) {
			k, v, _ := strings.Cut(line, ":")
			switch k {
			case "Name":
				name = strings.TrimSpace(v)
			case "RssAnon":
				n, _ := strconv.ParseUint(strings.TrimSuffix(strings.TrimSpace(v), " kB"), 10, 64)
				ram = n << 10
			}
		}
		add(name, ram)
	}
}
