//go:build windows

package main

import (
	"context"
	"os"
	"os/exec"
	"os/signal"
)

func notifyShutdownContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt)
}

func forwardSignalsToChild(cmd *exec.Cmd) func() {
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range sigCh {
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
		}
	}()
	return func() {
		signal.Stop(sigCh)
		close(sigCh)
		<-done
	}
}
