// SPDX-License-Identifier: LGPL-2.1-or-later

package run

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"testing"
)

func TestCommandWritesToStdout(t *testing.T) {
	var out bytes.Buffer
	if err := Command(t.Context(), &out, "echo", "a b", "c"); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "a b c\n" {
		t.Errorf("got %q", got)
	}
}

func TestCommandStopsWithContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Command(ctx, io.Discard, "sleep", "60"); err == nil {
		t.Error("no error from a command that was stopped")
	}
}

func TestStatus(t *testing.T) {
	failed := Command(t.Context(), io.Discard, "sh", "-c", "exit 42")
	for _, test := range []struct {
		name string
		err  error
		want int
	}{
		{"success", nil, 0},
		{"usage", UsageError("image build DIR TAG"), 2},
		{"the program's own", failed, 42},
		{"the program's own, wrapped", fmt.Errorf("saving: %w", failed), 42},
		{"no such program", Command(t.Context(), io.Discard, "no-such-program"), 1},
		{"other", errors.New("other"), 1},
	} {
		if got := status(test.err); got != test.want {
			t.Errorf("%s: got %d, want %d", test.name, got, test.want)
		}
	}
}
