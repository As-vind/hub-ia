package registry

import (
	"io/fs"
	"syscall"

	"golang.org/x/sys/windows"
)

// elsewhere : fichier OneDrive resté en ligne. Lire son en-tête ferait tout télécharger.
func elsewhere(i fs.FileInfo) bool {
	const offline, onOpen, onRead = 0x1000, 0x40000, 0x400000
	a, ok := i.Sys().(*syscall.Win32FileAttributeData)
	return ok && a.FileAttributes&(offline|onOpen|onRead) != 0
}

// beingWritten : l'Explorateur réserve la taille finale dès le début d'une copie,
// donc une taille stable ne prouve rien. En revanche il garde le fichier ouvert en
// écriture : l'ouvrir sans partager l'écriture échoue tant que la copie dure.
func beingWritten(path string) bool {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return err == windows.ERROR_SHARING_VIOLATION
	}
	windows.CloseHandle(h)
	return false
}
