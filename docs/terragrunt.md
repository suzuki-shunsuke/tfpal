---
description: "`tfpal lock --terraform-command terragrunt` and `tfpal update --terraform-command terragrunt`: generating .terraform.lock.hcl of Terragrunt units, how tfpal detects whether Terragrunt runs Terraform or OpenTofu, the readonly init through Terragrunt, `dependency` blocks, and the premises specific to Terragrunt. Use when using tfpal with Terragrunt or when lock or update fails with Terragrunt."
---

# Terragrunt

`tfpal lock` supports [Terragrunt](https://terragrunt.gruntwork.io/) units with `--terraform-command terragrunt`.
[tfpal update](update.md) does too, in the same way as `tfpal lock` described here.
`tfpal generate` and `tfpal migrate` don't: run them with `terraform` or `tofu`.
Terragrunt v0.73.0 or later is required, because tfpal uses `terragrunt run`.
Terragrunt v0.74.0 to v0.77.21 require `TG_EXPERIMENT=cli-redesign` for `terragrunt run`.

```sh
cd units/foo
tfpal lock --terraform-command terragrunt "$RUNNER_TEMP/tf-provider-allowlist-lock.yaml"
# If .terraform.lock.hcl doesn't exist (no provider is required), put a lock file without providers first. See below
terragrunt run -- init -input=false -lockfile=readonly
```

`tfpal lock --check` works with Terragrunt without change, because it doesn't run any command.

## How tfpal lists providers with Terragrunt

tfpal runs the same commands as with Terraform and OpenTofu (see [tfpal lock](lock.md)), but through `terragrunt run` in each directory.

1. tfpal detects whether Terragrunt runs Terraform or OpenTofu in the directory from the first line of `terragrunt run -- version` (`Terraform v...` or `OpenTofu v...`). If it can't, e.g. with Terragrunt older than v0.73.0 or without `TG_EXPERIMENT=cli-redesign` on v0.74.0 to v0.77.21, tfpal fails in the directory
2. tfpal moves `.terraform.lock.hcl` aside and puts a lock file without providers in its place during the listing
3. tfpal runs `init` with an empty plugin directory and `providers` by `terragrunt run --tf-forward-stdout --download-dir <directory>/.terragrunt-cache/tfpal-<random>`. `providers` is run with `--no-auto-init`, so that Terragrunt doesn't run `init` without the empty plugin directory
4. tfpal writes `.terraform.lock.hcl` in the directory in the format of the detected tool: the header `terraform init` or `tofu init`, and the addresses of the registry of the tool. So the allow list must have the provider addresses of the tool Terragrunt runs

tfpal removes the temporary download directory afterwards (and `.terragrunt-cache` if tfpal created it), so it doesn't use or change the other contents of `.terragrunt-cache` in the directory.
The temporary download directory is in the directory, not in the system's temporary directory, so that a tool manager such as aqua finds its configuration (e.g. `aqua.yaml`) when Terragrunt runs terraform there.
Terragrunt older than v1.0.0 doesn't copy a unit without `terraform { source }` to the download directory and runs the commands in the unit itself. Then `.terraform` is created in the unit as with Terraform, and tfpal removes `.terraform/plugin_path` in it.
Because of this, Terragrunt downloads the modules and initializes the backend again in each run, which takes time.
The providers given by `generate` blocks of `terragrunt.hcl` are listed, because Terragrunt generates the files before running the commands.

Set the tool by `TG_TF_PATH` or `terraform_binary` of `terragrunt.hcl` as usual.
Terragrunt older than v0.77.22 outputs the version of OpenTofu from `terragrunt run -- version` even if `terraform_binary` is `terraform`, so use `TG_TF_PATH` with them.
A wrong detection doesn't allow providers outside the allow list: `.terraform.lock.hcl` is generated only from the allow list, so the addresses don't match the configuration and `init -lockfile=readonly` fails.

## The readonly init through Terragrunt

Run `terragrunt run -- init -input=false -lockfile=readonly` after `tfpal lock`, instead of `terraform init -lockfile=readonly`.
With Terragrunt older than v1.1.1, disable the Provider Cache Server for it (`TG_PROVIDER_CACHE=false`). See [Premises specific to Terragrunt](#premises-specific-to-terragrunt).
Terragrunt copies `.terraform.lock.hcl` of the unit into its cache and back.

If the unit has no `.terraform.lock.hcl`, put a lock file without providers before the readonly init and remove it afterwards:

```
# This file is maintained automatically by "terraform init".
# Manual edits may be lost in future updates.
```

(`tofu init` with OpenTofu.)
Otherwise, if the unit uses a module by `terraform { source = "..." }` and the module directory has `.terraform.lock.hcl`, Terragrunt uses the lock file of the module, which tfpal doesn't check, and the readonly init installs the providers in it.
With the lock file without providers, the readonly init fails if any provider is required.
A unit without providers has no `.terraform.lock.hcl` after `tfpal lock`, like a root module of Terraform.

Run the other commands after the readonly init, such as `providers`, `plan`, and `apply`, with `--no-auto-init`.
Don't set `TG_NO_AUTO_INIT=true` for `tfpal lock` and the readonly init: `tfpal lock` fails with `dependency` blocks then, because Terragrunt can't initialize the dependencies to read their outputs.
Terragrunt runs `init` without `-lockfile=readonly` automatically if it thinks the unit isn't initialized.

## dependency blocks

If a unit has `dependency` blocks, Terragrunt runs `init` and `output` in the units of the dependencies to read their outputs.
tfpal doesn't run `init` with `--no-auto-init`, so that Terragrunt can do this.
This `init` isn't restricted by tfpal: it uses `.terraform.lock.hcl` of the dependency, installs providers which aren't in it, and adds them to `.terraform.lock.hcl` of the dependency (or creates it).
So `tfpal lock` and `tfpal update` in a unit can change `.terraform.lock.hcl` of its dependencies. Don't commit those changes: commit only `.terraform.lock.hcl` of the units you ran `tfpal lock` or `tfpal update` in.
Terragrunt does the same in `terragrunt plan` of the unit, regardless of tfpal.
So enable tfpal in the dependencies too, so that their `.terraform.lock.hcl` are generated from the allow list.
`mock_outputs` doesn't avoid this, because Terragrunt still runs `output` in the dependency.

## Premises specific to Terragrunt

In addition to [Security](security.md):

- Protect `terragrunt.hcl` and the files it includes by review, like the workflow files. They can change what Terragrunt runs and what it copies. For example, a `generate` block can overwrite `.terraform.lock.hcl` in the cache, `exclude_from_copy` can keep `.terraform.lock.hcl` from being copied, `terraform_binary` changes the tool, and `extra_arguments` adds arguments to `init`
- Disable the Provider Cache Server of Terragrunt (`TG_PROVIDER_CACHE=false`) for the readonly init unless Terragrunt is v1.1.1 or later. With the cache server, Terragrunt older than v1.1.1 ignores `-lockfile=readonly` and adds the required providers to `.terraform.lock.hcl` before running `init`, so providers which aren't allowed are installed. Terragrunt v1.0.0 and v1.1.0 skip this only if `.terraform.lock.hcl` exists, which the lock file without providers above ensures. From v1.1.1, the readonly init checks the provider packages against the hashes in `.terraform.lock.hcl` with the cache server too. `tfpal lock` itself is safe with it, because the lock file is generated only from the allow list
- The automatic provider cache of OpenTofu is fine, because `init -lockfile=readonly` checks the provider packages against the hashes in `.terraform.lock.hcl`
- `terragrunt run --all` and stacks aren't supported. Run `tfpal lock` for each unit
