package cli

import (
	"github.com/spf13/cobra"
	"github.com/suzuki-shunsuke/cobra-util/cobrautil"
	"github.com/suzuki-shunsuke/slog-util/slogutil"
	"github.com/suzuki-shunsuke/tfpal/pkg/command"
)

// updateUsage is the usage of tfpal update without "tfpal ".
// It is also shown when the path to tf-provider-allowlist-lock.yaml isn't passed.
const updateUsage = "update [--include <pattern>]... [--exclude <pattern>]... <allowlist-lock-file> [dir ...]"

func newUpdateCommand(logger *slogutil.Logger, env *cobrautil.Env, gf *globalFlags, executor command.Executor) *cobra.Command {
	cf := &commonFlags{}
	var include, exclude []string
	cmd := &cobra.Command{
		Use:   updateUsage,
		Short: "Update the providers in .terraform.lock.hcl to the latest versions allowed by tf-provider-allowlist-lock.yaml",
		Long: `Update the providers in .terraform.lock.hcl to the latest versions allowed by tf-provider-allowlist-lock.yaml.

This command is like 'terraform init -upgrade' for tfpal.
It works like 'tfpal lock' without --check, except how it selects the versions:
'tfpal lock' keeps the version in the existing .terraform.lock.hcl if it is allowed and satisfies the version constraints,
while 'tfpal update' selects the latest allowed version which satisfies the version constraints,
whatever versions the existing .terraform.lock.hcl has.
By default, all the providers are updated.

--include and --exclude select the providers to update.
A provider is updated if it matches any --include (or --include isn't given) and doesn't match any --exclude.
The other providers keep the versions in the existing .terraform.lock.hcl like 'tfpal lock'.
A pattern is <namespace>/<type> or <hostname>/<namespace>/<type>, and can have glob characters (*, ?, [...]).
<namespace>/<type> matches providers of registry.terraform.io and registry.opentofu.org.
* doesn't match /, e.g. hashicorp/* matches all providers of the hashicorp namespace.
Each flag can be given multiple times and takes patterns separated by commas.
An empty value is an error.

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
  1: other errors`,
		Args: cobra.ArbitraryArgs,
		RunE: func(c *cobra.Command, args []string) error {
			if err := cf.validateOutput(); err != nil {
				return err
			}
			mode := &lockMode{upgrade: true, include: include, exclude: exclude, usage: "tfpal " + updateUsage}
			return outputLock(env, logger, gf, cf, runLock(c.Context(), args, cf, mode, logger, gf, env, executor))
		},
	}
	fs := cmd.Flags()
	cf.set(fs, "terraform, tofu, or terragrunt")
	fs.StringArrayVar(&include, "include", nil, "update only the providers matching the patterns (separated by commas)")
	fs.StringArrayVar(&exclude, "exclude", nil, "don't update the providers matching the patterns (separated by commas)")
	return cmd
}
