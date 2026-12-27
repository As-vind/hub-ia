//go:build !windows

package registry

import "io/fs"

// beingWritten : hors Windows la taille grandit pendant la copie ; la stabilité
// entre deux balayages et la vérification de l'en-tête suffisent.
func beingWritten(string) bool { return false }

func elsewhere(fs.FileInfo) bool { return false }
