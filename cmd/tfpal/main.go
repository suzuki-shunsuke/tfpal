// Package main is the entrypoint of tfpal.
package main

import (
	"context"
	"fmt"
	"runtime/debug"

	"github.com/suzuki-shunsuke/cobra-util/cobrautil"
	"github.com/suzuki-shunsuke/slog-util/slogutil"
	"github.com/suzuki-shunsuke/tfpal/pkg/cli"
)

var version = ""

func main() {
	cobrautil.Main("tfpal", version, run)
}

// run recovers a panic in the main goroutine so that tfpal exits with 1 instead of 2,
// which the Go runtime uses for a panic.
// tfpal uses 3 for "files are updated", so a panic must not be confused with it.
func run(ctx context.Context, logger *slogutil.Logger, env *cobrautil.Env) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v\n%s", r, debug.Stack())
		}
	}()
	return cli.Run(ctx, logger, env) //nolint:wrapcheck
}
