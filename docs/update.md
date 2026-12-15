---
description: "`tfpal update`: updating the providers in .terraform.lock.hcl to the latest versions allowed by tf-provider-allowlist-lock.yaml and the version constraints, like `terraform init -upgrade`. How it differs from `tfpal lock`, selecting the providers to update by `--include` and `--exclude`, limiting the update to minor or patch updates by `--max-update`, lock files shared by symbolic links, and running it in CI. Use when a new version is added to the allow list and lock files should use it."
---

# tfpal update

`tfpal update` updates the providers in `.terraform.lock.hcl` of root modules to the latest versions allowed by `tf-provider-allowlist-lock.yaml` and the version constraints.
It is the counterpart of `terraform init -upgrade`, which you can't use with tfpal: `terraform init -lockfile=readonly -upgrade` is an error, and `terraform init -upgrade` without `-lockfile=readonly` gets providers from the registry, bypassing the allow list.

```sh
# Pass the file fetched from a trusted location, e.g. the default branch of the central repository (see Security)
tfpal update "$RUNNER_TEMP/tf-provider-allowlist-lock.yaml" aws/foo aws/bar
```

The arguments, the output, and the exit codes are the same as [tfpal lock](lock.md).
The flags are the same except that `tfpal update` doesn't have `--check` and has `--include` and `--exclude` (see [Selecting the providers to update](#selecting-the-providers-to-update)) and `--max-update` (see [Limiting the update by --max-update](#limiting-the-update-by---max-update)).

## How it differs from tfpal lock

`tfpal update` does what `tfpal lock` without `--check` does, except how it selects the versions.

- `tfpal lock` keeps the version in the existing `.terraform.lock.hcl` if it is allowed and satisfies the version constraints. So a new version added to the allow list isn't used until you run `tfpal update`
- `tfpal update` selects the latest allowed version which satisfies the version constraints of the configuration (including child modules and test files) and the state, whatever versions the existing `.terraform.lock.hcl` has. With `--include` or `--exclude`, this applies only to the selected providers, and the others are handled like `tfpal lock`. With `--max-update minor` or `patch`, the latest candidate in the range from the version in `.terraform.lock.hcl` is selected

So `tfpal update` never selects a version older than the one in `.terraform.lock.hcl` if that version is still a candidate.
If it isn't (it was removed from the allow list or doesn't satisfy the constraints), both commands select the latest candidate, which can be older.
With `--max-update minor` or `patch`, `tfpal update` selects the latest candidate in the range instead (see [Limiting the update by --max-update](#limiting-the-update-by---max-update)), so it can select a version different from `tfpal lock`.
If the versions in `.terraform.lock.hcl` are candidates and no newer version is allowed (in the range of `--max-update`), `tfpal update` writes the same content as `tfpal lock`. So it exits with 0 under the same conditions as `tfpal lock`, i.e. if `.terraform.lock.hcl` is already up to date.

By default, all the providers which the configuration and the state require are updated. To update only some of them, see [Selecting the providers to update](#selecting-the-providers-to-update).
`tfpal update` doesn't change the version constraints: update them in the configuration to go beyond them.

The rest is the same as `tfpal lock`: how tfpal lists the providers (which needs the credentials of the backend), the lock file without providers, symbolic links, and the cleanup.
Without `--include`, `--exclude`, and `--max-update minor` or `patch`, `tfpal update` doesn't read the versions in the existing `.terraform.lock.hcl`, so a lock file which can't be parsed (e.g. with conflict markers) is regenerated without a warning.
With them, it reads the lock file to keep the versions of the providers which aren't selected and to get the base versions of `--max-update`. If the lock file can't be parsed, it warns and regenerates the lock file like `tfpal lock`, so all the providers get the latest candidates.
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
- A selected provider gets the latest candidate (in the range of [--max-update](#limiting-the-update-by---max-update) if it is given)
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

## Limiting the update by --max-update

`--max-update` limits how far the selected providers move from the versions in the existing `.terraform.lock.hcl`.

```sh
# Don't update major versions
tfpal update --max-update minor "$RUNNER_TEMP/tf-provider-allowlist-lock.yaml"
# Update only patch versions
tfpal update --max-update patch "$RUNNER_TEMP/tf-provider-allowlist-lock.yaml"
```

- `major` (the default): no limit
- `minor`: the latest candidate with the same major version as the version in `.terraform.lock.hcl`
- `patch`: the latest candidate with the same major and minor versions as the version in `.terraform.lock.hcl`

The values are case sensitive. Other values, including an empty value, are errors, and tfpal exits with 1 before processing any directory. This prevents an empty variable such as `--max-update "$LEVEL"` from removing the limit.
There is no environment variable.

The version in `.terraform.lock.hcl` is the base version:

- If the base version is a candidate, it is in the range itself, so `tfpal update` never selects an older version. If no newer candidate is in the range, the base version is kept
- If the base version isn't a candidate (it was removed from the allow list or doesn't satisfy the version constraints), the latest candidate in the range is selected even if it is older than the base version
- If no candidate is in the range, the latest candidate is selected beyond the range, as `tfpal lock` does. This happens, for example, if you change the version constraint to `~> 6.0` while `.terraform.lock.hcl` has `5.99.0`
- A provider without the base version (no `.terraform.lock.hcl`, the provider isn't in it, or it can't be parsed) gets the latest candidate
- Versions are compared by the numbers as they are. `0.x` versions aren't special: `0.1.0` to `0.2.0` is a minor update

For example, if the allow list has `5.99.0`, `5.99.1`, `5.100.0`, `6.0.0`, and `6.1.0` and all of them satisfy the version constraints:

| `.terraform.lock.hcl` | `major` | `minor` | `patch` |
|---|---|---|---|
| `5.99.0` | `6.1.0` | `5.100.0` | `5.99.1` |
| `5.100.0` | `6.1.0` | `5.100.0` | `5.100.0` |
| `5.99.2` (not allowed) | `6.1.0` | `5.100.0` | `5.99.1` |
| `5.98.0` (not allowed) | `6.1.0` | `5.100.0` | `6.1.0` |
| none | `6.1.0` | `6.1.0` | `6.1.0` |

If the base version of a selected provider isn't a candidate, tfpal warns about it with the reason and the selected version, and says whether the selected version is beyond the range, because the result isn't a simple update from the base version. The exit code doesn't change.
It doesn't warn about the providers which `--include` and `--exclude` don't select, nor about a directory which fails.

`--max-update` applies to the providers which `--include` and `--exclude` select.
To use different limits for different providers, run `tfpal update` for each group of providers. A later run keeps the versions which the earlier run wrote for the providers which it doesn't select.

```sh
# Update the AWS provider up to minor versions, and the other providers up to major versions
tfpal update --include hashicorp/aws --max-update minor "$RUNNER_TEMP/tf-provider-allowlist-lock.yaml"
tfpal update --exclude hashicorp/aws "$RUNNER_TEMP/tf-provider-allowlist-lock.yaml"
```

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
- To merge minor and patch updates regularly and review major updates separately, run the job with `--max-update minor`, and run it without `--max-update` in another job or less often
- Decide whether to commit by `git diff`, not by the exit code, because lock files shared by symbolic links with different version constraints can make the exit code 3 without changes
- Add only `.terraform.lock.hcl` of the directories you ran `tfpal update` in. With Terragrunt, `dependency` blocks can change `.terraform.lock.hcl` of the dependencies without the allow list. Don't commit them (see [Terragrunt](terragrunt.md#dependency-blocks))
- A commit pushed with `GITHUB_TOKEN` doesn't trigger workflows. Push it with a GitHub App token, for example, so that the pull request runs `tfpal lock` and `terraform init -lockfile=readonly`
