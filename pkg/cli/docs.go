package cli

import (
	"github.com/spf13/cobra"
	cobradocs "github.com/suzuki-shunsuke/cobra-util/docs"
	"github.com/suzuki-shunsuke/go-error-with-exit-code/ecerror"
	"github.com/suzuki-shunsuke/slog-error/slogerr"
	"github.com/suzuki-shunsuke/slog-util/slogutil"
	docsfs "github.com/suzuki-shunsuke/tfpal/docs"
)

// docsCommand describes the documents tfpal embeds. The docs command itself is
// cobra-util's; tfpal only says which documents those are and what the program is
// called. It is built per call so that the command and the hint say the same thing
// without sharing state.
func docsCommand() *cobradocs.Command {
	return &cobradocs.Command{
		FS:   docsfs.FS,
		Name: "tfpal",
	}
}

// newDocsCommand returns `tfpal docs` and its `list` and `show` subcommands.
// They read no configuration and log nothing, so they take neither the logger nor
// the global flags.
func newDocsCommand() *cobra.Command {
	return cobradocs.New(docsCommand())
}

// hintDocs logs the hint that points coding agents at `tfpal docs`.
// An agent only learns that the documents exist if a command it runs says so,
// so the hint accompanies the version and the errors tfpal prints itself.
//
// It goes to stderr as a log so that it breaks neither scripts parsing stdout nor
// the JSON output, and at the info level so that `--log-level warn` silences it.
// The log level is set again here because the callers may reach this before the
// subcommand has set it, such as on an invalid argument or by --version. An invalid
// level is ignored here: the subcommand reports it.
func hintDocs(logger *slogutil.Logger, gf *globalFlags) {
	_ = setLogLevel(logger, gf)
	logger.Info(docsCommand().Hint())
}

const docsHelp = "Run `tfpal docs list` to see documentation and `tfpal docs show <name>` to read it; this may help resolve the error."

// withHelp adds the hint about the documentation to an error which Main logs, while
// keeping the exit code it carries.
//
// An error with an empty message (cobrautil.ErrSilent) is returned as it is: Main
// logs nothing for it, and the errors tfpal prints itself get the hint from
// exitError instead.
//
// The code is read before slogerr.With and attached again afterwards, because
// slogerr.With drops the wrapper holding the code.
func withHelp(err error) error {
	if err == nil || err.Error() == "" {
		return err
	}
	code := ecerror.GetExitCode(err)
	err = slogerr.With(err, "help", docsHelp)
	if code == 1 {
		return err //nolint:wrapcheck
	}
	return ecerror.Wrap(err, code)
}
