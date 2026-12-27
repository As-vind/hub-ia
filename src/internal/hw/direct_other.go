//go:build !windows && !linux

package hw

import "os"

func openDirect(path string) (*os.File, error) { return os.Open(path) }
