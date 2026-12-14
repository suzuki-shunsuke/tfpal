package cli

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/suzuki-shunsuke/cobra-util/cobrautil"
	"github.com/suzuki-shunsuke/slog-util/slogutil"
	"github.com/suzuki-shunsuke/tfpal/pkg/command"
	"github.com/suzuki-shunsuke/tfpal/pkg/controller/migrate"
)

func newMigrateCommand(logger *slogutil.Logger, env *cobrautil.Env, gf *globalFlags, executor command.Executor) *cobra.Command {
	cf := &commonFlags{}
	var allowlistFile, lockFile string
	var platforms []string
	cmd := &cobra.Command{
		Use:   "migrate [flags] [dir ...]",
		Short: "Add the provider versions in existing .terraform.lock.hcl to tf-provider-allowlist.yaml and report lock files which the allow list would reject",
		Long: `Help introduce the provider allowlist into an existing monorepo.

tfpal searches .terraform.lock.hcl in the directories (default: the current directory) recursively,
adds the provider versions in them to tf-provider-allowlist.yaml (creates it with --platform if it doesn't exist),
generates tf-provider-allowlist-lock.yaml in memory in the same way as 'tfpal generate',
and reports .terraform.lock.hcl which 'tfpal lock --check' would reject:

  mismatch: zh: hashes aren't in the allowlist lock file. The package may have been replaced or removed
  missing_platform: h1: hashes of platforms which aren't in platforms. tfpal identifies the platforms
  unknown_h1: h1: hashes which don't match any platform
  other_platform: h1: hashes of platforms which aren't in platforms (OpenTofu)
  no_h1: no h1: hash
  not_checked: the hashes couldn't be got

tf-provider-allowlist-lock.yaml is read if it exists, but never written.
Put only tf-provider-allowlist.yaml in the pull request of the central repository,
and let 'tfpal generate' there generate tf-provider-allowlist-lock.yaml.

Exit codes:
  0: no issue, and tf-provider-allowlist.yaml isn't changed
  3: tf-provider-allowlist.yaml is created or updated, without issues
  1: issues or other errors`,
		Args: cobra.ArbitraryArgs,
		RunE: func(c *cobra.Command, args []string) error {
			if err := cf.validateOutput(); err != nil {
				return err
			}
			param := &migrate.Param{
				AllowlistFile: allowlistFile,
				LockFile:      lockFile,
				Platforms:     platforms,
				TFCommand:     cf.tfCommand,
				Dirs:          args,
			}
			result := runMigrate(c.Context(), param, cf, logger, gf, executor)
			if cf.output == outputJSON {
				if err := writeJSON(env.Stdout, result); err != nil {
					return err
				}
			} else {
				printMigrateResult(env.Stderr, result)
			}
			return exitError(logger, gf, result.HasError(), result.Updated)
		},
	}
	fs := cmd.Flags()
	cf.set(fs, tfCommandUsage)
	fs.StringVar(&allowlistFile, "allowlist-file", "tf-provider-allowlist.yaml", "the path to tf-provider-allowlist.yaml, which is created or updated")
	cobrautil.Envs(fs, "allowlist-file", "TFPAL_ALLOWLIST_FILE")
	fs.StringVar(&lockFile, "lock-file", "tf-provider-allowlist-lock.yaml", "the path to tf-provider-allowlist-lock.yaml, which is read if it exists and never written")
	cobrautil.Envs(fs, "lock-file", "TFPAL_LOCK_FILE")
	fs.StringArrayVar(&platforms, "platform", nil, "the platforms of tf-provider-allowlist.yaml created if it doesn't exist. Can be passed multiple times")
	return cmd
}

func runMigrate(ctx context.Context, param *migrate.Param, cf *commonFlags, logger *slogutil.Logger, gf *globalFlags, executor command.Executor) *migrate.Result {
	if err := validateMigrateInput(cf, logger, gf); err != nil {
		return &migrate.Result{
			AllowlistFile: param.AllowlistFile, MissingPlatforms: []string{},
			Errors: []string{err.Error()}, Directories: []*migrate.DirResult{},
		}
	}
	if len(param.Dirs) == 0 {
		param.Dirs = []string{"."}
	}
	ctrl := &migrate.Controller{Executor: executor, Logger: logger.Logger}
	return ctrl.Run(ctx, param)
}

func validateMigrateInput(cf *commonFlags, logger *slogutil.Logger, gf *globalFlags) error {
	if err := validateTFCommand(cf.tfCommand); err != nil {
		return err
	}
	return setLogLevel(logger, gf)
}

func printMigrateResult(w io.Writer, r *migrate.Result) {
	printErrors(w, "", r.Errors)
	var missingDirs, recreateDirs []string
	for _, d := range r.Directories {
		var lines []string
		lines = append(lines, d.Errors...)
		for _, issue := range d.Issues {
			lines = append(lines, issue.Messages...)
			switch issue.Type {
			case migrate.IssueMissingPlatform:
				missingDirs = appendUnique(missingDirs, d.Dir)
			case migrate.IssueOtherPlatform, migrate.IssueNoH1:
				recreateDirs = appendUnique(recreateDirs, d.Dir)
			}
		}
		printErrors(w, d.LockFile, lines)
	}
	if len(r.MissingPlatforms) > 0 {
		fmt.Fprintf(w, "ERROR missing platforms: %s (%s)\n", strings.Join(r.MissingPlatforms, ", "), strings.Join(missingDirs, ", "))
		fmt.Fprintf(w, `To fix them, either:
- add the platforms to platforms in %s and run tfpal migrate again without --platform to confirm that all versions are available for them
- or recreate .terraform.lock.hcl of the directories by tfpal lock with the central tf-provider-allowlist-lock.yaml after merging %s in the central repository
`, r.AllowlistFile, r.AllowlistFile)
	}
	if len(recreateDirs) > 0 {
		fmt.Fprintf(w, "ERROR recreate .terraform.lock.hcl of the directories by tfpal lock with the central tf-provider-allowlist-lock.yaml after merging %s in the central repository: %s\n",
			r.AllowlistFile, strings.Join(recreateDirs, ", "))
	}
}

func appendUnique(list []string, s string) []string {
	if slices.Contains(list, s) {
		return list
	}
	return append(list, s)
}
