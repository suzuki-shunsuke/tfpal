package cli

import (
	"errors"

	"github.com/spf13/cobra"
	"github.com/suzuki-shunsuke/cobra-util/cobrautil"
	"github.com/suzuki-shunsuke/slog-util/slogutil"
	"github.com/suzuki-shunsuke/tfpal/pkg/command"
	"github.com/suzuki-shunsuke/tfpal/pkg/controller/generate"
)

type generateResult struct {
	LockFile string   `json:"lock_file"`
	Updated  bool     `json:"updated"`
	Errors   []string `json:"errors"`
}

func newGenerateCommand(logger *slogutil.Logger, env *cobrautil.Env, gf *globalFlags, executor command.Executor) *cobra.Command {
	cf := &commonFlags{}
	var allowlistFile, lockFile string
	cmd := &cobra.Command{
		Use:   "generate",
		Short: "Generate tf-provider-allowlist-lock.yaml from tf-provider-allowlist.yaml",
		Long: `Generate tf-provider-allowlist-lock.yaml from tf-provider-allowlist.yaml.

tfpal gets the hashes of the allowed provider versions for the platforms by 'terraform providers lock'.
The hashes of versions and platforms already in the lock file are kept.

Exit codes:
  0: the lock file is up to date
  3: the lock file is created or updated
  1: other errors`,
		Args: cobra.ArbitraryArgs,
		RunE: func(c *cobra.Command, args []string) error {
			if err := cf.validateOutput(); err != nil {
				return err
			}
			result := &generateResult{LockFile: lockFile, Errors: []string{}}
			if err := validateGenerateInput(args, cf, logger, gf); err != nil {
				result.Errors = append(result.Errors, err.Error())
			} else {
				ctrl := &generate.Controller{Executor: executor, Logger: logger.Logger}
				r := ctrl.Run(c.Context(), &generate.Param{
					AllowlistFile: allowlistFile,
					LockFile:      lockFile,
					TFCommand:     cf.tfCommand,
				})
				result.Updated = r.Updated
				result.Errors = r.Errors
			}
			if cf.output == outputJSON {
				if err := writeJSON(env.Stdout, result); err != nil {
					return err
				}
			} else {
				printErrors(env.Stderr, "", result.Errors)
			}
			return exitError(logger, gf, len(result.Errors) > 0, result.Updated)
		},
	}
	fs := cmd.Flags()
	cf.set(fs, tfCommandUsage)
	fs.StringVar(&allowlistFile, "allowlist-file", "tf-provider-allowlist.yaml", "the path to tf-provider-allowlist.yaml")
	cobrautil.Envs(fs, "allowlist-file", "TFPAL_ALLOWLIST_FILE")
	fs.StringVar(&lockFile, "lock-file", "tf-provider-allowlist-lock.yaml", "the path to tf-provider-allowlist-lock.yaml, which is generated")
	cobrautil.Envs(fs, "lock-file", "TFPAL_LOCK_FILE")
	return cmd
}

func validateGenerateInput(args []string, cf *commonFlags, logger *slogutil.Logger, gf *globalFlags) error {
	if len(args) > 0 {
		return errors.New("tfpal generate takes no positional argument")
	}
	if err := validateTFCommand(cf.tfCommand); err != nil {
		return err
	}
	return setLogLevel(logger, gf)
}
