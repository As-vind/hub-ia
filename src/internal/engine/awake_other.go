//go:build !windows

package engine

func keepAwake() func() { return func() {} }
