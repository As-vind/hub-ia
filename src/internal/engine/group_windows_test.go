package engine

import (
	"os"
	"strconv"
)

// Le binaire de test se relance lui-même, comme vsollama.exe.
func init() {
	if len(os.Args) == 3 && os.Args[1] == AskArg {
		pid, _ := strconv.Atoi(os.Args[2])
		if Interrupt(pid) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
}
