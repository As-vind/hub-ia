package engine

import (
	"context"
	"io"
	"os/exec"
	"time"
)

// Run lance une commande de l'agent, sans délai maximal. Annuler ctx arrête aussi ses enfants.
func Run(ctx context.Context, c *exec.Cmd, out io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.Stdout, c.Stderr, c.Stdin = out, out, nil
	c.WaitDelay = 2 * time.Second // un enfant détaché peut garder la sortie ouverte
	g := &group{}
	if err := g.start(c); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	select {
	case err := <-done:
		g.kill()
		return err
	case <-ctx.Done():
		g.kill()
		<-done
		return ctx.Err()
	}
}
