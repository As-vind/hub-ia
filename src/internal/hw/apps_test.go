package hw

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestApps(t *testing.T) {
	b := make([]byte, 200<<20)
	for i := range b {
		b[i] = 1
	}
	self := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe")
	l := Apps(1000)
	i := slices.IndexFunc(l, func(a App) bool { return strings.HasPrefix(self, a.Name) })
	if i < 0 || l[i].RAM < 200<<20 || l[i].RAM > 2<<30 { // le détecteur de concurrence triple la RAM
		t.Errorf("%s : %v", self, l)
	}
	runtime.KeepAlive(b)
}
