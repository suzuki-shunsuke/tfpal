# tfpal

tfpal (Terraform Provider Allow List) restricts the Terraform and OpenTofu providers and their versions to a central allow list.

- A central repository manages the allowed providers and versions (`tf-provider-allowlist.yaml`) and their hashes (`tf-provider-allowlist-lock.yaml`)
- `tfpal lock` generates and checks `.terraform.lock.hcl` of each root module only from the allowed versions and hashes
- `tfpal update` updates the providers in `.terraform.lock.hcl` to the latest allowed versions which satisfy the version constraints. `--include` and `--exclude` select the providers to update, and `--max-update` limits the update to minor or patch updates
- `terraform init -lockfile=readonly` fails if a required provider isn't in `.terraform.lock.hcl` or its hash doesn't match. A missing provider may be downloaded before init fails, but it isn't run as long as the job stops on the failure

So a pull request can't use a provider or a version which the central repository doesn't allow, and can't add it to the allow list in the same pull request.

> [!NOTE]
> Note for coding agents: if tfpal is installed, run `tfpal docs list` to list the documentation and `tfpal docs show <name>` to read it before answering questions about tfpal or troubleshooting its errors.
> The embedded documentation matches the installed version. If tfpal isn't installed, read the documents listed in [Documentation](#documentation).

## Install

See [Install](docs/install.md) for how to install tfpal and how to verify the downloaded release assets.

## Installing the Agent Skill

tfpal ships a single skill. It holds no documentation of its own: it tells the coding agent to read the documentation embedded in the tfpal binary with `tfpal docs list` and `tfpal docs show <name>`, so the agent always reads the documentation of the version it is actually running.

[gh skill install](https://cli.github.com/manual/gh_skill_install):

```sh
gh skill install suzuki-shunsuke/tfpal tfpal
```

## Documentation

The documentation is split by topic under [`docs/`](docs). These documents are embedded in the tfpal binary, so `tfpal docs list` and `tfpal docs show <name>` (tfpal >= v0.0.3) serve exactly what is listed below, matching the version that is installed.

```sh
tfpal docs list # The name and the description of every document, as JSON
tfpal docs show lock # One document
```

- [Install](docs/install.md) - installing tfpal and verifying the downloaded release assets.
- [How it works](docs/how_it_works.md) - the flow from the allow list in the central repository to `terraform init -lockfile=readonly`.
- [Files](docs/files.md) - the format of `tf-provider-allowlist.yaml` and `tf-provider-allowlist-lock.yaml`.
- [Usage](docs/usage.md) - the commands, the common flags and environment variables, and the exit codes.
- [tfpal generate](docs/generate.md) - generating `tf-provider-allowlist-lock.yaml` in the central repository.
- [tfpal lock](docs/lock.md) - generating and checking `.terraform.lock.hcl`, and `--check`.
- [tfpal update](docs/update.md) - updating the providers in `.terraform.lock.hcl` to the latest allowed versions.
- [tfpal migrate](docs/migrate.md) - adding the versions in existing `.terraform.lock.hcl` to the allow list, and the issues it reports.
- [JSON output](docs/json_output.md) - `--output json`.
- [Security](docs/security.md) - the premises tfpal's protection depends on.
- [Fetch tf-provider-allowlist-lock.yaml](docs/fetch_lock_file.md) - getting the file from a trusted location.
- [GitHub Actions](docs/github_actions.md) - workflows of the central repository, pull requests, and apply and drift detection.
- [Introduce into an existing monorepo](docs/monorepo.md) - enabling tfpal for all root modules at once.
- [Reusable modules](docs/reusable_modules.md) - root modules of `terraform test`.
- [Terragrunt](docs/terragrunt.md) - `tfpal lock` and `tfpal update` for Terragrunt units.
- [Differences from tfprovidercheck](docs/tfprovidercheck.md)

## LICENSE

[MIT](LICENSE)
