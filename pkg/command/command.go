// Package command executes external commands such as terraform and tofu.
package command

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// Param is the parameter of an execution.
type Param struct {
	// Dir is the working directory. Empty means the current directory.
	Dir string
	// Args is the arguments.
	Args []string
}

// Result is the result of an execution.
type Result struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

var ansiPattern = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

// Output returns the combined stdout and stderr without ANSI escape sequences, for error messages.
func (r *Result) Output() string {
	return ansiPattern.ReplaceAllString(r.Stdout+r.Stderr, "")
}

// Executor executes a command.
// It returns an error only if the command can't be executed or is canceled.
// A non zero exit code isn't an error.
type Executor interface {
	Exec(ctx context.Context, name string, param *Param) (*Result, error)
}

// waitDelay is how long to wait for the command to exit after it is interrupted.
// Terraform and OpenTofu stop gracefully when they receive SIGINT.
const waitDelay = 30 * time.Second

// Command is the Executor executing commands with os/exec.
// The output of commands is written to Stderr as well as captured,
// so that stdout of tfpal is kept for the JSON output.
type Command struct {
	Stderr io.Writer
	Logger *slog.Logger
}

// Exec executes a command.
func (c *Command) Exec(ctx context.Context, name string, param *Param) (*Result, error) {
	// name is terraform, tofu, or terragrunt, validated by the caller.
	cmd := exec.CommandContext(ctx, name, param.Args...) //nolint:gosec
	cmd.Dir = param.Dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = io.MultiWriter(&stdout, c.Stderr)
	cmd.Stderr = io.MultiWriter(&stderr, c.Stderr)
	// Interrupt the command instead of killing it so that Terraform can stop gracefully.
	// It is killed if it doesn't exit within waitDelay.
	cmd.Cancel = func() error {
		err := cmd.Process.Signal(os.Interrupt)
		if err == nil || errors.Is(err, os.ErrProcessDone) {
			return err //nolint:wrapcheck
		}
		// Windows doesn't support sending os.Interrupt.
		return cmd.Process.Kill()
	}
	cmd.WaitDelay = waitDelay
	dir := param.Dir
	if dir == "" {
		dir = "."
	}
	c.Logger.Info("execute a command", "command", name+" "+strings.Join(param.Args, " "), "dir", dir)
	err := cmd.Run()
	result := &Result{
		Stdout: stdout.String(),
		Stderr: stderr.String(),
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return result, fmt.Errorf("execute %s: %w", name, ctxErr)
	}
	if err == nil {
		return result, nil
	}
	exitErr := &exec.ExitError{}
	if errors.As(err, &exitErr) {
		result.ExitCode = exitErr.ExitCode()
		return result, nil
	}
	return result, fmt.Errorf("execute %s: %w", name, err)
}
