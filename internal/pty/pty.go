package pty

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"sync"
	"syscall"

	"github.com/creack/pty"
	"github.com/smford/ttybeam/internal/hub"
	"golang.org/x/term"
)

// ShellCommand returns the user's preferred shell from $SHELL, falling back to /bin/sh.
func ShellCommand() string {
	if sh := os.Getenv("SHELL"); sh != "" {
		return sh
	}
	return "/bin/sh"
}

// Run spawns the interactive shell inside a PTY, mirrors its output to os.Stdout
// and the Hub, forwards stdin and SIGWINCH, and returns the child's exit code.
func Run(ctx context.Context, h *hub.Hub) (exitCode int, err error) {
	shell := ShellCommand()
	cmd := exec.Command(shell)
	cmd.Env = os.Environ()

	ptmx, err := pty.Start(cmd)
	if err != nil {
		return 1, err
	}

	var closeOnce sync.Once
	closePTY := func() {
		closeOnce.Do(func() {
			_ = ptmx.Close()
		})
	}
	defer closePTY()

	stdinFd := int(os.Stdin.Fd())
	var oldState *term.State
	if term.IsTerminal(stdinFd) {
		state, rawErr := term.MakeRaw(stdinFd)
		if rawErr == nil {
			oldState = state
		}
	}

	var restoreOnce sync.Once
	restoreTerm := func() {
		restoreOnce.Do(func() {
			if oldState != nil {
				_ = term.Restore(stdinFd, oldState)
			}
		})
	}
	defer restoreTerm()

	// Guarantee terminal restoration even if a panic occurs.
	defer func() {
		if r := recover(); r != nil {
			restoreTerm()
			closePTY()
			panic(r)
		}
	}()

	syncSize := func() {
		if term.IsTerminal(stdinFd) {
			if rows, cols, sizeErr := pty.Getsize(os.Stdin); sizeErr == nil {
				_ = pty.Setsize(ptmx, &pty.Winsize{
					Rows: uint16(rows),
					Cols: uint16(cols),
				})
				if h != nil {
					h.Resize(cols, rows)
				}
				return
			}
		}
		// Fallback for non-TTY stdin (e.g. headless/CI tests).
		if h != nil {
			h.Resize(80, 24)
		}
	}
	syncSize()

	winchCh := make(chan os.Signal, 4)
	signal.Notify(winchCh, syscall.SIGWINCH)
	defer signal.Stop(winchCh)

	termSigCh := make(chan os.Signal, 2)
	signal.Notify(termSigCh, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(termSigCh)

	doneCh := make(chan struct{})
	defer close(doneCh)

	go func() {
		for {
			select {
			case <-doneCh:
				return
			case <-winchCh:
				syncSize()
			case sig := <-termSigCh:
				if cmd.Process != nil {
					_ = cmd.Process.Signal(sig)
				}
			case <-ctx.Done():
				if cmd.Process != nil {
					_ = cmd.Process.Signal(syscall.SIGTERM)
				}
				return
			}
		}
	}()

	// Copy stdin -> PTY. Does not block exit when child terminates.
	go func() {
		_, _ = io.Copy(ptmx, os.Stdin)
	}()

	// Copy PTY -> stdout + hub.
	outputDone := make(chan struct{})
	go func() {
		defer close(outputDone)
		buf := make([]byte, 32*1024)
		for {
			n, readErr := ptmx.Read(buf)
			if n > 0 {
				_, _ = os.Stdout.Write(buf[:n])
				if h != nil {
					h.Write(buf[:n])
				}
			}
			if readErr != nil {
				return
			}
		}
	}()

	waitErr := cmd.Wait()
	closePTY()
	<-outputDone
	restoreTerm()

	if waitErr == nil {
		return 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		return exitErr.ExitCode(), nil
	}
	return 1, waitErr
}
