package command_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/suzuki-shunsuke/tfpal/pkg/command"
)

// syncBuffer is a bytes.Buffer which stdout and stderr of a command can write to concurrently, like os.Stderr.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p) //nolint:wrapcheck
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func newCommand(level slog.Level) (*command.Command, *syncBuffer) {
	stderr := &syncBuffer{}
	return &command.Command{
		Stderr: stderr,
		// slog.DiscardHandler can't be used because Exec checks the level.
		Logger: slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: level})), //nolint:sloglint
	}, stderr
}

// assertStreamed checks whether the output of `echo out; echo err >&2` is written to stderr.
// The order of stdout and stderr isn't guaranteed.
func assertStreamed(t *testing.T, got string, stream bool) {
	t.Helper()
	if !stream {
		if got != "" {
			t.Fatalf("the output must not be written to stderr: %q", got)
		}
		return
	}
	if len(got) != len("out\nerr\n") || !strings.Contains(got, "out\n") || !strings.Contains(got, "err\n") {
		t.Fatalf("the output must be written to stderr: %q", got)
	}
}

func TestCommand_Exec(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		level  slog.Level
		quiet  bool
		stream bool
	}{
		{name: "not quiet", level: slog.LevelInfo, stream: true},
		{name: "quiet", level: slog.LevelInfo, quiet: true},
		{name: "quiet at the warn level", level: slog.LevelWarn, quiet: true},
		{name: "quiet at the debug level", level: slog.LevelDebug, quiet: true, stream: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, stderr := newCommand(tt.level)
			result, err := c.Exec(t.Context(), "sh", &command.Param{
				Args:  []string{"-c", "echo out; echo err >&2; exit 1"},
				Quiet: tt.quiet,
			})
			if err != nil {
				t.Fatal(err)
			}
			if result.Stdout != "out\n" || result.Stderr != "err\n" || result.ExitCode != 1 {
				t.Fatalf("the output must be captured: %+v", result)
			}
			assertStreamed(t, stderr.String(), tt.stream)
		})
	}
}

func TestCommand_Exec_canceled(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		level slog.Level
		quiet bool
		// inError is whether the output is in the error.
		inError bool
	}{
		{name: "not quiet", level: slog.LevelInfo},
		{name: "quiet", level: slog.LevelInfo, quiet: true, inError: true},
		{name: "quiet at the debug level", level: slog.LevelDebug, quiet: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, _ := newCommand(tt.level)
			ctx, cancel := context.WithCancel(t.Context())
			// Cancel after the output is written.
			timer := time.AfterFunc(time.Second, cancel)
			defer timer.Stop()
			// exec replaces sh with sleep, so that SIGINT terminates the process holding the pipes.
			_, err := c.Exec(ctx, "sh", &command.Param{
				Args:  []string{"-c", "echo out; echo err >&2; exec sleep 60"},
				Quiet: tt.quiet,
			})
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("the error must be the cancellation: %v", err)
			}
			if got := strings.Contains(err.Error(), "sh output:\nout\nerr\n"); got != tt.inError {
				t.Fatalf("whether the output is in the error: got %v, want %v: %v", got, tt.inError, err)
			}
		})
	}
}
