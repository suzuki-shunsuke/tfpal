package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/suzuki-shunsuke/cobra-util/cobrautil"
	"github.com/suzuki-shunsuke/slog-util/slogutil"
	"github.com/suzuki-shunsuke/tfpal/pkg/allowlist"
	"github.com/suzuki-shunsuke/tfpal/pkg/command"
	"github.com/suzuki-shunsuke/tfpal/pkg/controller/lock"
)

type lockResult struct {
	Errors      []string          `json:"errors"`
	Directories []*lock.DirResult `json:"directories"`
}

func newLockCommand(logger *slogutil.Logger, env *cobrautil.Env, gf *globalFlags, executor command.Executor) *cobra.Command {
	cf := &commonFlags{}
	var check bool
	cmd := &cobra.Command{
		Use:   "lock [--check] <allowlist-lock-file> [dir ...]",
		Short: "Generate or check .terraform.lock.hcl from tf-provider-allowlist-lock.yaml",
		Long: `Generate or check .terraform.lock.hcl from tf-provider-allowlist-lock.yaml.

The first argument is the path to tf-provider-allowlist-lock.yaml. "-" reads it from stdin.
Pass the file got from a reviewed place, such as the default branch of the central repository.
Don't pass the file in the checkout of a pull request, which the pull request can change.
The other arguments are the directories to process. The default is the current directory.

By default, tfpal lists the providers required by the configuration and the state
by running 'terraform init' with an empty plugin directory and 'terraform providers',
selects the allowed versions, and updates .terraform.lock.hcl.
If the version in the existing .terraform.lock.hcl is allowed and satisfies the version constraints, it is kept.
To update the providers to the latest allowed versions, use 'tfpal update'.
The backend is initialized, so the credentials of the backend are required.

With --terraform-command terragrunt, tfpal runs these commands through 'terragrunt run'
with a temporary download directory in .terragrunt-cache, and detects whether Terragrunt runs Terraform or OpenTofu
by 'terragrunt run -- version'. Terragrunt v0.73.0 or later is required
(v0.74.0 to v0.77.21 require TG_EXPERIMENT=cli-redesign).

With --check, tfpal only checks .terraform.lock.hcl with tf-provider-allowlist-lock.yaml without running terraform.

Run 'terraform init -lockfile=readonly' after this command.
With Terragrunt, run 'terragrunt run -- init -lockfile=readonly' instead (see 'tfpal docs show terragrunt').
Don't run it if this command exits with 1.

Exit codes:
  0: .terraform.lock.hcl satisfies the allow list,
     no provider is required and .terraform.lock.hcl isn't created,
     or .terraform.lock.hcl doesn't exist with --check
     ('terraform init -lockfile=readonly' checks whether providers are required)
  3: .terraform.lock.hcl is created or updated
  1: other errors`,
		Args: cobra.ArbitraryArgs,
		RunE: func(c *cobra.Command, args []string) error {
			if err := cf.validateOutput(); err != nil {
				return err
			}
			mode := &lockMode{check: check, usage: "tfpal lock [--check] <allowlist-lock-file> [dir ...]"}
			return outputLock(env, logger, gf, cf, runLock(c.Context(), args, cf, mode, logger, gf, env, executor))
		},
	}
	fs := cmd.Flags()
	cf.set(fs, "terraform, tofu, or terragrunt")
	fs.BoolVar(&check, "check", false, "only check .terraform.lock.hcl without running terraform")
	return cmd
}

// lockMode distinguishes tfpal lock, tfpal lock --check, and tfpal update, which share the implementation.
type lockMode struct {
	check   bool
	upgrade bool
	// include and exclude are the values of --include and --exclude of tfpal update.
	include []string
	exclude []string
	// maxUpdate is the value of --max-update of tfpal update. It is used only if maxUpdateSet is true.
	maxUpdate    string
	maxUpdateSet bool
	// usage is the usage of the command shown when the path to tf-provider-allowlist-lock.yaml isn't passed.
	usage string
}

// outputLock outputs the result of tfpal lock or tfpal update and returns the error representing the exit code.
func outputLock(env *cobrautil.Env, logger *slogutil.Logger, gf *globalFlags, cf *commonFlags, result *lockResult) error {
	hasError, updated := result.status()
	if cf.output == outputJSON {
		if err := writeJSON(env.Stdout, result); err != nil {
			return err
		}
	} else {
		result.print(env.Stderr)
	}
	return exitError(logger, gf, hasError, updated)
}

func lockParam(args []string, cf *commonFlags, mode *lockMode, logger *slogutil.Logger, gf *globalFlags, env *cobrautil.Env) (*lock.Param, error) {
	if len(args) == 0 {
		return nil, errors.New("the path to tf-provider-allowlist-lock.yaml is required: " + mode.usage)
	}
	if !mode.check {
		if err := validateLockTFCommand(cf.tfCommand); err != nil {
			return nil, err
		}
	}
	if err := setLogLevel(logger, gf); err != nil {
		return nil, err
	}
	lockName := args[0]
	var content []byte
	var err error
	if lockName == "-" {
		lockName = "stdin"
		content, err = io.ReadAll(env.Stdin)
	} else {
		content, err = os.ReadFile(lockName)
	}
	if err != nil {
		return nil, fmt.Errorf("read the provider allowlist lock file %s: %w", lockName, err)
	}
	lockFile, err := allowlist.ParseLockFile(content, lockName)
	if err != nil {
		return nil, err //nolint:wrapcheck
	}
	filter, maxUpdate, err := mode.updateOptions()
	if err != nil {
		return nil, err
	}
	dirs := args[1:]
	if len(dirs) == 0 {
		dirs = []string{"."}
	}
	return &lock.Param{
		TFCommand: cf.tfCommand,
		Check:     mode.check,
		Upgrade:   mode.upgrade,
		Filter:    filter,
		MaxUpdate: maxUpdate,
		Lock:      lockFile,
		LockName:  lockName,
		Dirs:      dirs,
		Getenv:    env.Getenv,
	}, nil
}

// updateOptions returns the options of tfpal update: --include, --exclude, and --max-update.
func (m *lockMode) updateOptions() (*lock.ProviderFilter, allowlist.UpdateLevel, error) {
	filter, err := m.filter()
	if err != nil {
		return nil, allowlist.UpdateMajor, err
	}
	maxUpdate, err := m.updateLevel()
	if err != nil {
		return nil, allowlist.UpdateMajor, err
	}
	return filter, maxUpdate, nil
}

// filter returns the filter of --include and --exclude. It returns nil if neither is given.
func (m *lockMode) filter() (*lock.ProviderFilter, error) {
	if len(m.include) == 0 && len(m.exclude) == 0 {
		return nil, nil //nolint:nilnil
	}
	include, err := splitPatterns("--include", m.include)
	if err != nil {
		return nil, err
	}
	exclude, err := splitPatterns("--exclude", m.exclude)
	if err != nil {
		return nil, err
	}
	return lock.NewProviderFilter(include, exclude) //nolint:wrapcheck
}

// updateLevel returns the value of --max-update. It returns UpdateMajor, which doesn't limit the update, if it isn't given.
// An empty value is an error, so that an empty variable such as --max-update "$LEVEL" doesn't remove the limit.
func (m *lockMode) updateLevel() (allowlist.UpdateLevel, error) {
	if !m.maxUpdateSet {
		return allowlist.UpdateMajor, nil
	}
	return allowlist.ParseUpdateLevel(m.maxUpdate) //nolint:wrapcheck
}

// splitPatterns splits the values of a flag by commas and trims the spaces around each pattern.
// An empty value and an empty pattern are errors,
// so that an empty variable such as --include "$PROVIDER" doesn't update all providers.
func splitPatterns(flag string, values []string) ([]string, error) {
	var patterns []string
	for _, v := range values {
		for p := range strings.SplitSeq(v, ",") {
			p = strings.TrimSpace(p)
			if p == "" {
				return nil, fmt.Errorf("%s has an empty pattern: %q", flag, v)
			}
			patterns = append(patterns, p)
		}
	}
	return patterns, nil
}

func validateLockTFCommand(tfCommand string) error {
	if tfCommand != "terraform" && tfCommand != "tofu" && tfCommand != lock.TFCommandTerragrunt {
		return fmt.Errorf("--terraform-command must be terraform, tofu, or terragrunt, but got %s", tfCommand)
	}
	return nil
}

func runLock(ctx context.Context, args []string, cf *commonFlags, mode *lockMode, logger *slogutil.Logger, gf *globalFlags, env *cobrautil.Env, executor command.Executor) *lockResult {
	result := &lockResult{Errors: []string{}, Directories: []*lock.DirResult{}}
	param, err := lockParam(args, cf, mode, logger, gf, env)
	if err != nil {
		result.Errors = append(result.Errors, err.Error())
		return result
	}
	ctrl := &lock.Controller{Executor: executor, Logger: logger.Logger}
	result.Directories = ctrl.Run(ctx, param)
	if ctx.Err() != nil {
		result.Errors = append(result.Errors, "canceled: "+ctx.Err().Error())
		return result
	}
	if param.Upgrade && param.Filter != nil {
		// A pattern which matches no provider is likely a typo.
		// It isn't an error, because the providers depend on the directories.
		for _, p := range param.Filter.Unmatched() {
			logger.Warn("the pattern matches no provider required by the directories", "pattern", p)
		}
	}
	return result
}

// status returns whether there are errors and whether files are updated.
func (r *lockResult) status() (bool, bool) {
	hasError := len(r.Errors) > 0
	updated := false
	for _, d := range r.Directories {
		if len(d.Errors) > 0 {
			hasError = true
		}
		if d.Updated {
			updated = true
		}
	}
	return hasError, updated
}

func (r *lockResult) print(w io.Writer) {
	printErrors(w, "", r.Errors)
	for _, d := range r.Directories {
		title := d.Title
		if title == "" {
			title = d.Dir
		}
		printErrors(w, title, d.Errors)
	}
}
