package hw

import (
	"os/exec"
	"runtime"
)

// Browse ouvre une page dans le navigateur habituel.
func Browse(link string) error {
	c := exec.Command("xdg-open", link)
	switch runtime.GOOS {
	case "windows":
		c = exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", link)
	case "darwin":
		c = exec.Command("open", link)
	}
	if err := c.Start(); err != nil {
		return err
	}
	go c.Wait()
	return nil
}
