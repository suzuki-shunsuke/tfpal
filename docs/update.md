---
description: "`tfpal update`: updating the providers in .terraform.lock.hcl to the latest versions allowed by tf-provider-allowlist-lock.yaml and the version constraints, like `terraform init -upgrade`. How it differs from `tfpal lock`, selecting the providers to update by `--include` and `--exclude`, lock files shared by symbolic links, and running it in CI. Use when a new version is added to the allow list and lock files should use it."
---

# tfpal update

`tfpal update` updates the providers in `.terraform.lock.hcl` of root modules to the latest versions allowed by `tf-provider-allowlist-lock.yaml` and the version constraints.
It is the counterpart of `terraform init -upgrade`, which you can't use with tfpal: `terraform init -lockfile=readonly -upgrade` is an error, and `terraform init -upgrade` without `-lockfile=readonly` gets providers from the registry, bypassing the allow list.

```sh
# Pass the file fetched from a trusted location, e.g. the default branch of the central repository (see Security)
tfpal update "$RUNNER_TEMP/tf-provider-allowlist-lock.yaml" aws/foo aws/bar
```

The arguments, the output, and the exit codes are the same as [tfpal lock](lock.md).
The flags are the same except that `tfpal update` doesn't have `--check` and has `--include` and `--exclude` (see [Selecting the providers to update](#selecting-the-providers-to-update)).

## How it differs from tfpal lock

`tfpal update` does what `tfpal lock` without `--check` does, except how it selects the versions.

- `tfpal lock` keeps the version in the existing `.terraform.lock.hcl` if it is allowed and satisfies the version constraints. So a new version added to the allow list isn't used until you run `tfpal update`
- `tfpal update` selects the latest allowed version which satisfies the version constraints of the configuration (including child modules and test files) and the state, whatever versions the existing `.terraform.lock.hcl` has. With `--include` or `--exclude`, this applies only to the selected providers, and the others are handled like `tfpal lock`

So `tfpal update` never selects a version older than the one in `.terraform.lock.hcl` if that version is still a candidate.
If it isn't (it was removed from the allow list or doesn't satisfy the constraints), both commands select the latest candidate, which can be older.
If no newer version is allowed, `tfpal update` writes the same content as `tfpal lock`. So it exits with 0 under the same conditions as `tfpal lock`, i.e. if `.terraform.lock.hcl` is already up to date.

By default, all the providers which the configuration and the state require are updated. To update only some of them, see [Selecting the providers to update](#selecting-the-providers-to-update).
`tfpal update` doesn't change the version constraints: update them in the configuration to go beyond them.

The rest is the same as `tfpal lock`: how tfpal lists the providers (which needs the credentials of the backend), the lock file without providers, symbolic links, and the cleanup.
Without `--include` and `--exclude`, `tfpal update` doesn't read the versions in the existing `.terraform.lock.hcl`, so a lock file which can't be parsed (e.g. with conflict markers) is regenerated without a warning.
With them, it reads the lock file to keep the versions of the providers which aren't selected. If the lock file can't be parsed, it warns and regenerates the lock file like `tfpal lock`, so all the providers get the latest candidates.
`--terraform-command terragrunt` works as described in [Terragrunt](terragrunt.md).

After `tfpal update`, run `terraform init -lockfile=readonly` (`terragrunt run -- init -input=false -lockfile=readonly` with Terragrunt), and don't run it if `tfpal update` exits with 1, as with `tfpal lock` (see [Security](security.md)).

## Selecting the providers to update

`--include` and `--exclude` select the providers to update.

```sh
# Update only the AWS provider
tfpal update --include hashicorp/aws "$RUNNER_TEMP/tf-provider-allowlist-lock.yaml"
# Update the providers except the AWS provider
tfpal update --exclude hashicorp/aws "$RUNNER_TEMP/tf-provider-allowlist-lock.yaml"
# Update the providers of the hashicorp namespace except the AWS provider
tfpal update --include 'hashicorp/*' --exclude hashicorp/aws "$RUNNER_TEMP/tf-provider-allowlist-lock.yaml"
```

- A provider is selected if it matches any `--include` (or no `--include` is given) and doesn't match any `--exclude`
- A selected provider gets the latest candidate
- A provider which isn't selected is handled like `tfpal lock`: the version in the existing `.terraform.lock.hcl` is kept if it is a candidate. Otherwise the latest candidate is selected
- If no provider is selected, `tfpal update` writes the same content as `tfpal lock`
- Builtin providers such as `terraform.io/builtin/terraform` aren't written to `.terraform.lock.hcl`, so the patterns don't affect them

A pattern is a provider address with glob characters:

- `<namespace>/<type>`, e.g. `hashicorp/aws`, matches the provider of `registry.terraform.io` or `registry.opentofu.org`, the default registries of Terraform and OpenTofu. So the same pattern works with both
- `<hostname>/<namespace>/<type>`, e.g. `registry.terraform.io/hashicorp/aws`, matches the full address. Use this form for providers of other registries
- The glob syntax is the same as Go's [path.Match](https://pkg.go.dev/path#Match): `*` matches any characters except `/`, `?` matches a character except `/`, `[...]` is a character class, and `\` escapes a character. For example, `hashicorp/*` matches the providers of the hashicorp namespace, `*/*/*` matches all providers, and `*/hashicorp/*` matches the providers of the hashicorp namespace of any registry
- Patterns are case sensitive. Terraform and OpenTofu show provider addresses in lower case

Each flag can be given multiple times and takes patterns separated by commas (`--include hashicorp/aws,hashicorp/google`). Spaces around a pattern are ignored. A comma always separates patterns, even in `[...]`.

These are errors, and tfpal exits with 1 before processing any directory:

- An empty value or an empty pattern, e.g. `--include ""` or `--include hashicorp/aws,`. This prevents an empty variable such as `--include "$PROVIDER"` from updating all the providers
- A pattern which doesn't have two or three parts separated by `/`, or has an empty part, e.g. `aws`, `*`, or `hashicorp/`
- A pattern with a syntax error, e.g. `hashicorp/[aws`

After processing the directories, tfpal warns about each pattern which matches no provider required by the directories whose providers were listed, because it may be a typo. The exit code doesn't change.
It doesn't warn if no directory's providers were listed or if tfpal is interrupted by SIGINT or SIGTERM.

## Lock files shared by symbolic links

If directories share `.terraform.lock.hcl` by symbolic links, tfpal processes them in order and each of them writes the lock file, so the last one wins.
Give them the same version constraints.
Otherwise the directories select different versions (and `tfpal lock` writes different `constraints` too), and they overwrite each other: `tfpal update` can exit with 3 every time while the content after the run is the same as before.

With `--include` or `--exclude`, process the directories sharing a lock file in the same run of `tfpal update`, which applies the same patterns to all of them.
Separate runs with different patterns stack on each other's results: each run keeps the versions which the previous run wrote for the providers which it doesn't select.

## GitHub Actions

For example, run `tfpal update` on a schedule or by `workflow_dispatch`, and create a pull request if `.terraform.lock.hcl` changes.
The pull request runs `tfpal lock` and `terraform init -lockfile=readonly` as usual (see [GitHub Actions](github_actions.md)).

```yaml
- name: Fetch the provider allowlist lock file from the default branch of the central repository
  run: |
    gh api "repos/<owner>/<repo>/contents/tf-provider-allowlist-lock.yaml" \
      -H "Accept: application/vnd.github.raw" > "$RUNNER_TEMP/tf-provider-allowlist-lock.yaml"
  env:
    GH_TOKEN: ${{ steps.token.outputs.token }}

- name: Update .terraform.lock.hcl
  working-directory: ${{ env.WORKING_DIR }}
  run: |
    set +e
    tfpal update "$RUNNER_TEMP/tf-provider-allowlist-lock.yaml"
    code=$?
    set -e
    case "$code" in
      0|3) ;;
      *) exit "$code" ;;
    esac

- name: Create a pull request if .terraform.lock.hcl changes
  working-directory: ${{ env.WORKING_DIR }}
  run: |
    # A directory without providers has no .terraform.lock.hcl.
    # tfpal updates the file at the end of a symbolic link, so add that file.
    if [ -e .terraform.lock.hcl ]; then
      git add "$(realpath .terraform.lock.hcl)"
    fi
    if git diff --cached --quiet; then
      exit 0
    fi
    # Commit .terraform.lock.hcl, push it, and create a pull request here.
```

- To create a pull request per provider, run the job per provider with `--include`, e.g. by a matrix, and use a branch per provider
- Decide whether to commit by `git diff`, not by the exit code, because lock files shared by symbolic links with different version constraints can make the exit code 3 without changes
- Add only `.terraform.lock.hcl` of the directories you ran `tfpal update` in. With Terragrunt, `dependency` blocks can change `.terraform.lock.hcl` of the dependencies without the allow list. Don't commit them (see [Terragrunt](terragrunt.md#dependency-blocks))
- A commit pushed with `GITHUB_TOKEN` doesn't trigger workflows. Push it with a GitHub App token, for example, so that the pull request runs `tfpal lock` and `terraform init -lockfile=readonly`
