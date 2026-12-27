package main

import (
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// tellWindows met à jour la version montrée dans « Applications installées », après une mise à
// jour faite par la page. Sans installeur, il n'y a rien à écrire.
func tellWindows(exe string) {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Uninstall\Hub-IA`, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return
	}
	defer k.Close()
	if dir, _, err := k.GetStringValue("InstallLocation"); err == nil && strings.EqualFold(filepath.Clean(dir), filepath.Dir(exe)) {
		k.SetStringValue("DisplayVersion", version)
	}
}
