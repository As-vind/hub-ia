//go:build !windows

package registry

// beingWritten : hors Windows la taille grandit pendant la copie ; la stabilité
// entre deux balayages et la vérification de l'en-tête suffisent.
func beingWritten(string) bool { return false }
