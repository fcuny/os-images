// SPDX-License-Identifier: LGPL-2.1-or-later

// Package run runs other programs for the commands in cmd.
package run

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"
)

// Func runs a program, with its standard output going to stdout. Tests replace Command with one that
// records what it's asked to run.
type Func func(ctx context.Context, stdout io.Writer, name string, args ...string) error

// Command runs the program for real. Its input and its errors are the ones of this process. When ctx ends, it
// gets the time to stop by itself.
func Command(ctx context.Context, stdout io.Writer, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, stdout, os.Stderr
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 10 * time.Second
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// UsageError is a wrong command line. Its text is how to use the command.
type UsageError string

func (e UsageError) Error() string { return "usage: " + string(e) }

// Main runs f and exits, with the status of the program that failed, if one did. The context ends when the
// process is told to stop, so that f can remove its temporary files.
func Main(name string, f func(ctx context.Context, args []string) error) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := f(ctx, os.Args[1:])
	stop()
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", name, err)
	}
	os.Exit(status(err))
}

func status(err error) int {
	var usage UsageError
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &usage):
		return 2
	case errors.As(err, &exit) && exit.ExitCode() > 0:
		return exit.ExitCode()
	}
	return 1
}
