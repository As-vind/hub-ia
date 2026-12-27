package main

import (
	"os"
	"strconv"

	"vsollama/internal/engine"
)

// Relancé par engine pour fermer un moteur proprement : rien d'autre ne doit démarrer.
func init() {
	if len(os.Args) == 3 && os.Args[1] == engine.AskArg {
		pid, err := strconv.Atoi(os.Args[2])
		if err != nil || engine.Interrupt(pid) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
}
