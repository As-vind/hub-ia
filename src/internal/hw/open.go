package hw

import (
	"os/exec"
	"runtime"
)

// OpenFolder montre un dossier dans l'Explorateur, ou son équivalent.
func OpenFolder(dir string) error {
	name := map[string]string{"windows": "explorer.exe", "darwin": "open"}[runtime.GOOS]
	if name == "" {
		name = "xdg-open"
	}
	c := exec.Command(name, dir)
	if err := c.Start(); err != nil {
		return err
	}
	go c.Wait() // l'Explorateur rend un code d'erreur même quand tout va bien
	return nil
}
