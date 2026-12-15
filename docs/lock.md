---
description: "`tfpal lock` and `tfpal lock --check`: generating and checking .terraform.lock.hcl of root modules, how providers are listed by `terraform init` and `terraform providers`, backend credentials, `TF_CLI_ARGS_init`, and what `--check` does and doesn't check. Use when lock fails or rewrites a lock file."
---

# tfpal lock

`tfpal lock` generates `.terraform.lock.hcl` of root modules from `tf-provider-allowlist-lock.yaml`.

```sh
# Pass the file fetched from a trusted location, e.g. the default branch of the central repository (see Security)
tfpal lock "$RUNNER_TEMP/tf-provider-allowlist-lock.yaml" aws/foo aws/bar
```

The first argument is the path to `tf-provider-allowlist-lock.yaml` (`-` reads stdin). The other arguments are the directories (default: the current directory). tfpal processes them in order and continues after a failure.

By default, tfpal lists the providers required by the configuration (including child modules and test files) and the state, selects the allowed versions which satisfy the version constraints, and writes `.terraform.lock.hcl` if it differs.
If the version in the existing `.terraform.lock.hcl` is a candidate, it is kept. Otherwise the latest candidate is selected.
So a new version added to the allow list isn't used until you run [tfpal update](update.md), which selects the latest candidate whatever the existing `.terraform.lock.hcl` has. `tfpal update --include` and `--exclude` select the providers to update, and `--max-update` limits the update to minor or patch updates.

Like `terraform init`, tfpal doesn't create `.terraform.lock.hcl` if no provider is required (builtin providers such as `terraform.io/builtin/terraform` of `terraform_remote_state` aren't counted). It exits with 0.
If `.terraform.lock.hcl` exists, it is kept and rewritten to contain no provider, as `terraform init` does.
You can remove such a `.terraform.lock.hcl` of a root module without providers: after that, both `tfpal lock` and `tfpal lock --check` pass.

To list the providers, tfpal runs `terraform init` with an empty plugin directory and `terraform providers` in the directory.
`terraform init` downloads modules and initializes the backend, so the credentials of the backend are required.
It doesn't install providers; the failure to install them is expected.
Other failures of `terraform init`, such as the failure to download modules or to initialize the backend, make `terraform providers` fail, and tfpal reports the outputs of both.
With some versions of Terraform such as v1.15.6, which install providers before initializing the backend, tfpal also runs `terraform init -lockfile=readonly` with the allowed providers.

The output of these `init` commands isn't shown, because it has the errors to install providers, which are expected, and would look as if tfpal failed. tfpal logs each command it runs at the info level.
To see the output, run tfpal with `--log-level debug` (`TFPAL_LOG_LEVEL=debug`).
If listing the providers fails, tfpal reports the output of `init` in the error. If tfpal is interrupted, e.g. by SIGINT or SIGTERM, while `init` runs, the error has the output of `init` so far.

Whatever the result is, including SIGINT and SIGTERM, tfpal restores `.terraform.lock.hcl` (or leaves the new content) and removes `.terraform/plugin_path` and the temporary plugin directory. The other contents of `.terraform`, such as modules, remain.

`.terraform.lock.hcl` can be a symbolic link, e.g. to share a lock file among directories.
A symbolic link to a file is kept, and the file at the end of the link is updated.
If no file exists at the end of the link, tfpal fails in the directory without running terraform and changes nothing, with or without `--check`: fix the symbolic link, or remove it and run `tfpal lock` again. `tfpal update` fails in the same way: then run `tfpal update` again.

With `--terraform-command terragrunt`, tfpal runs these commands through `terragrunt run`. See [Terragrunt](terragrunt.md).

To pass arguments to the `init` commands run by tfpal, use the environment variable `TF_CLI_ARGS_init` of Terraform, e.g. `-backend-config`. Don't pass `-upgrade` and `-lockfile`.
`TF_CLI_ARGS_init=-backend=false` works only for configurations without a backend block, such as reusable modules: with a backend block, `terraform providers` fails.

## --check

`tfpal lock --check` checks `.terraform.lock.hcl` only with `tf-provider-allowlist-lock.yaml`, without running terraform. It doesn't need the credentials of the backend and finishes instantly. Use it in apply and drift detection.

It passes if each provider version in `.terraform.lock.hcl` is allowed, each hash is in the allowed hashes of the version, and each provider has at least one `h1:` hash. It doesn't require the exact content (so adding `platforms` doesn't stop apply).

It passes if `.terraform.lock.hcl` doesn't exist, because a root module without providers has no `.terraform.lock.hcl` and `--check` can't tell whether providers are required without running terraform.
If providers are required, the following `terraform init -lockfile=readonly` downloads them and fails with `Provider dependency changes detected`; the downloaded providers aren't run. Create `.terraform.lock.hcl` by `tfpal lock` without `--check` and commit it.

`--check` doesn't check whether the versions satisfy the version constraints and whether `.terraform.lock.hcl` has all required providers. `terraform init -lockfile=readonly` after it detects them.
So always run `terraform init -lockfile=readonly` after `tfpal lock --check`. Without `-lockfile=readonly`, `terraform init` installs providers which aren't in the lock file from the registry, which bypasses the allow list.

Without `--check`, `tfpal lock` generates `.terraform.lock.hcl`. This is the default, not `--check`, so that forgetting the flag doesn't miss what the generation detects. If you forget `--check` in apply, `tfpal lock` rewrites `.terraform.lock.hcl` and exits with 3 unless it is exactly up to date, which stops the job.
