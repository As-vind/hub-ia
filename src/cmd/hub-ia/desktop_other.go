//go:build !windows

package main

// Ailleurs que sous Windows, Hub-IA est un service ou une commande : son journal va à la
// sortie habituelle, et le système sait l'arrêter.

type tray struct{}

func useConsole()                               {}
func hidden() bool                              { return false }
func byHand() bool                              { return false }
func complain(string)                           {}
func claim(string) (release func(), first bool) { return func() {}, true }
func newTray(bool) *tray                        { return nil }
func (*tray) ready(page, journal string, quit func()) {
}
func (*tray) closing() {}
func (*tray) remove()  {}
