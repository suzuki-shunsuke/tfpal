// Package cli provides the command-line interface of tfpal.
package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/suzuki-shunsuke/cobra-util/cobrautil"
	"github.com/suzuki-shunsuke/cobra-util/jsonschema"
	"github.com/suzuki-shunsuke/go-error-with-exit-code/ecerror"
	"github.com/suzuki-shunsuke/slog-util/slogutil"
	schema "github.com/suzuki-shunsuke/tfpal/json-schema"
	"github.com/suzuki-shunsuke/tfpal/pkg/command"
)

// ExitCodeUpdated is the exit code when tfpal updates files without other errors.
// 2 isn't used because the Go runtime exits with 2 on a panic or a fatal error.
const ExitCodeUpdated = 3

const (
	outputText = "text"
	outputJSON = "json"
)

// Run creates and executes the tfpal command.
func Run(ctx context.Context, logger *slogutil.Logger, env *cobrautil.Env) error {
	return withHelp(newCommand(logger, env, nil).ExecuteContext(ctx)) //nolint:contextcheck
}

type globalFlags struct {
	logLevel string
}

// newCommand builds the command tree.
// executor is used in tests to replace the execution of terraform. nil means os/exec.
func newCommand(logger *slogutil.Logger, env *cobrautil.Env, executor command.Executor) *cobra.Command {
	gf := &globalFlags{}
	cmd := &cobra.Command{
		Use:   "tfpal",
		Short: "Restrict Terraform providers to a central allow list. https://github.com/suzuki-shunsuke/tfpal",
		Long: `tfpal restricts the Terraform and OpenTofu providers and their versions to a central allow list.

  tfpal generate: generate tf-provider-allowlist-lock.yaml from tf-provider-allowlist.yaml
  tfpal lock: generate or check .terraform.lock.hcl from tf-provider-allowlist-lock.yaml
  tfpal update: update the providers in .terraform.lock.hcl to the latest versions allowed by tf-provider-allowlist-lock.yaml
  tfpal migrate: add the provider versions in existing .terraform.lock.hcl to tf-provider-allowlist.yaml and report lock files which the allow list would reject
  tfpal docs: list and output the documentation embedded in tfpal

Run 'terraform init -lockfile=readonly' after 'tfpal lock' and 'tfpal update'.
See https://github.com/suzuki-shunsuke/tfpal for details.

` + docsCommand().Hint(),
	}
	cmd.PersistentFlags().StringVar(&gf.logLevel, "log-level", "", "log level (debug, info, warn, error)")
	cobrautil.Envs(cmd.PersistentFlags(), "log-level", "TFPAL_LOG_LEVEL")
	if executor == nil {
		executor = &command.Command{Stderr: env.Stderr, Logger: logger.Logger}
	}
	cmd.AddCommand(
		newGenerateCommand(logger, env, gf, executor),
		newLockCommand(logger, env, gf, executor),
		newUpdateCommand(logger, env, gf, executor),
		newMigrateCommand(logger, env, gf, executor),
		newDocsCommand(),
	)
	jsonschema.With(cmd, schema.Schema)
	return cobrautil.Command(env, cmd, &cobrautil.Options{
		// Checking the version is often the only tfpal command a coding agent runs
		// before it starts answering.
		AfterVersion: func() {
			hintDocs(logger, gf)
		},
	})
}

// commonFlags is the flags of generate, lock, update, and migrate.
type commonFlags struct {
	tfCommand string
	output    string
}

// set sets the flags. tfCommandUsage is the usage of --terraform-command.
func (cf *commonFlags) set(fs *pflag.FlagSet, tfCommandUsage string) {
	fs.StringVar(&cf.tfCommand, "terraform-command", "terraform", tfCommandUsage)
	cobrautil.Envs(fs, "terraform-command", "TFPAL_TERRAFORM_COMMAND")
	fs.StringVar(&cf.output, "output", outputText, "the output format (text or json). json outputs the result to stdout in JSON")
	cobrautil.Envs(fs, "output", "TFPAL_OUTPUT")
}

func (cf *commonFlags) validateOutput() error {
	if cf.output != outputText && cf.output != outputJSON {
		return fmt.Errorf("--output must be text or json, but got %s", cf.output)
	}
	return nil
}

const tfCommandUsage = "terraform or tofu"

// validateTFCommand validates --terraform-command of generate and migrate, which don't support Terragrunt.
func validateTFCommand(tfCommand string) error {
	if tfCommand != "terraform" && tfCommand != "tofu" {
		return fmt.Errorf("--terraform-command must be terraform or tofu, but got %s", tfCommand)
	}
	return nil
}

func setLogLevel(logger *slogutil.Logger, gf *globalFlags) error {
	if gf.logLevel == "" {
		return nil
	}
	if err := logger.SetLevel(gf.logLevel); err != nil {
		return fmt.Errorf("set the log level: %w", err)
	}
	return nil
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return fmt.Errorf("output the result as JSON: %w", err)
	}
	return nil
}

// printErrors prints error messages for the text output.
func printErrors(w io.Writer, title string, errs []string) {
	if len(errs) == 0 {
		return
	}
	if title == "" && len(errs) == 1 {
		fmt.Fprintln(w, "ERROR "+errs[0])
		return
	}
	if title == "" {
		title = "errors"
	}
	lines := make([]string, len(errs))
	for i, e := range errs {
		lines[i] = "- " + e
	}
	fmt.Fprintf(w, "ERROR %s:\n%s\n", title, strings.Join(lines, "\n"))
}

// exitError returns the error representing the exit code.
// The messages are already output, so the error has no message.
// On errors it logs the hint about the documentation, since Main logs nothing for
// an error without a message and withHelp leaves it alone.
func exitError(logger *slogutil.Logger, gf *globalFlags, hasError, updated bool) error {
	if hasError {
		hintDocs(logger, gf)
		return cobrautil.ErrSilent
	}
	if updated {
		return ecerror.Wrap(cobrautil.ErrSilent, ExitCodeUpdated)
	}
	return nil
}
