package cli

import (
	"github.com/spf13/cobra"
	"github.com/suzuki-shunsuke/cobra-util/cobrautil"
	"github.com/suzuki-shunsuke/slog-util/slogutil"
	"github.com/suzuki-shunsuke/tfpal/pkg/command"
)

// updateUsage is the usage of tfpal update without "tfpal ".
// It is also shown when the path to tf-provider-allowlist-lock.yaml isn't passed.
const updateUsage = "update [--include <pattern>]... [--exclude <pattern>]... [--max-update <major|minor|patch>] <allowlist-lock-file> [dir ...]"

// updateLong is the long description of tfpal update.
const updateLong = `Update the providers in .terraform.lock.hcl to the latest versions allowed by tf-provider-allowlist-lock.yaml.

This command is like 'terraform init -upgrade' for tfpal.
It works like 'tfpal lock' without --check, except how it selects the versions:
'tfpal lock' keeps the version in the existing .terraform.lock.hcl if it is allowed and satisfies the version constraints,
while 'tfpal update' selects the latest allowed version which satisfies the version constraints,
whatever versions the existing .terraform.lock.hcl has (unless --max-update limits it).
By default, all the providers are updated.

--include and --exclude select the providers to update.
A provider is updated if it matches any --include (or --include isn't given) and doesn't match any --exclude.
The other providers keep the versions in the existing .terraform.lock.hcl like 'tfpal lock'.
A pattern is <namespace>/<type> or <hostname>/<namespace>/<type>, and can have glob characters (*, ?, [...]).
<namespace>/<type> matches providers of registry.terraform.io and registry.opentofu.org.
* doesn't match /, e.g. hashicorp/* matches all providers of the hashicorp namespace.
Each flag can be given multiple times and takes patterns separated by commas.
An empty value is an error.

--max-update limits how far the selected providers move from the versions in the existing .terraform.lock.hcl:
  major: no limit (the default)
  minor: select the latest candidate with the same major version
  patch: select the latest candidate with the same major and minor versions
If the existing version isn't a candidate (it isn't allowed or doesn't satisfy the version constraints),
the latest candidate in the range is selected even if it is older, and a warning is output.
If no candidate is in the range, the latest candidate is selected beyond the range.
A provider without a version in .terraform.lock.hcl gets the latest candidate.
The values are case sensitive, and an empty value is an error.

The first argument is the path to tf-provider-allowlist-lock.yaml. "-" reads it from stdin.
Pass the file got from a reviewed place, such as the default branch of the central repository.
Don't pass the file in the checkout of a pull request, which the pull request can change.
The other arguments are the directories to process. The default is the current directory.

tfpal lists the providers required by the configuration and the state
by running 'terraform init' with an empty plugin directory and 'terraform providers'.
The backend is initialized, so the credentials of the backend are required.
With --terraform-command terragrunt, tfpal runs these commands through 'terragrunt run' (see 'tfpal docs show terragrunt').

Run 'terraform init -lockfile=readonly' after this command.
With Terragrunt, run 'terragrunt run -- init -lockfile=readonly' instead.
Don't run it if this command exits with 1.

See 'tfpal docs show update' for details.

Exit codes:
  0: .terraform.lock.hcl is up to date,
     or no provider is required and .terraform.lock.hcl isn't created
  3: .terraform.lock.hcl is created or updated
  1: other errors`

func newUpdateCommand(logger *slogutil.Logger, env *cobrautil.Env, gf *globalFlags, executor command.Executor) *cobra.Command {
	cf := &commonFlags{}
	var include, exclude []string
	var maxUpdate string
	cmd := &cobra.Command{
		Use:   updateUsage,
		Short: "Update the providers in .terraform.lock.hcl to the latest versions allowed by tf-provider-allowlist-lock.yaml",
		Long:  updateLong,
		Args:  cobra.ArbitraryArgs,
		RunE: func(c *cobra.Command, args []string) error {
			if err := cf.validateOutput(); err != nil {
				return err
			}
			mode := &lockMode{
				upgrade:      true,
				include:      include,
				exclude:      exclude,
				maxUpdate:    maxUpdate,
				maxUpdateSet: c.Flags().Changed("max-update"),
				usage:        "tfpal " + updateUsage,
			}
			return outputLock(env, logger, gf, cf, runLock(c.Context(), args, cf, mode, logger, gf, env, executor))
		},
	}
	fs := cmd.Flags()
	cf.set(fs, "terraform, tofu, or terragrunt")
	fs.StringArrayVar(&include, "include", nil, "update only the providers matching the patterns (separated by commas)")
	fs.StringArrayVar(&exclude, "exclude", nil, "don't update the providers matching the patterns (separated by commas)")
	fs.StringVar(&maxUpdate, "max-update", "", "limit the update from the versions in .terraform.lock.hcl: major (no limit, default), minor, or patch")
	return cmd
}
