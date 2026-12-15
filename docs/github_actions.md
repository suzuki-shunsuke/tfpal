---
description: "GitHub Actions workflows for tfpal: running `tfpal generate` in the central repository, `tfpal lock` in pull requests, and `tfpal lock --check` in apply and drift detection, including handling exit code 3. Use when writing or debugging a workflow running tfpal."
---

# GitHub Actions

## The central repository

Run `tfpal generate` in pull requests changing `tf-provider-allowlist.yaml`, and commit `tf-provider-allowlist-lock.yaml` if it is updated.

```yaml
- run: |
    set +e
    tfpal generate
    code=$?
    set -e
    if [ "$code" -eq 3 ]; then
      # Commit and push tf-provider-allowlist-lock.yaml here, then fail the job.
      exit 1
    fi
    exit "$code"
```

A commit pushed with `GITHUB_TOKEN` doesn't trigger workflows. Push it with a GitHub App token, for example, so that the workflow runs again for the new commit.

## Pull requests of repositories using Terraform

```yaml
- name: Fetch the provider allowlist lock file from the default branch of the central repository
  run: |
    gh api "repos/<owner>/<repo>/contents/tf-provider-allowlist-lock.yaml" \
      -H "Accept: application/vnd.github.raw" > "$RUNNER_TEMP/tf-provider-allowlist-lock.yaml"
  env:
    # github.token can't read other private repositories. Use a token which can read the central repository, e.g. a GitHub App token
    GH_TOKEN: ${{ steps.token.outputs.token }}

- name: Update .terraform.lock.hcl
  id: lock
  working-directory: ${{ env.WORKING_DIR }}
  run: |
    set +e
    tfpal lock "$RUNNER_TEMP/tf-provider-allowlist-lock.yaml"
    code=$?
    set -e
    case "$code" in
      0) ;;
      3) echo "updated=true" >> "$GITHUB_OUTPUT" ;;
      *) exit "$code" ;; # Don't run terraform init
    esac

- name: Commit .terraform.lock.hcl
  if: steps.lock.outputs.updated == 'true'
  run: |
    # Commit and push .terraform.lock.hcl here, then fail the job.
    exit 1

- run: terraform init -input=false -lockfile=readonly
  working-directory: ${{ env.WORKING_DIR }}
```

If you pass multiple directories and some are updated while others fail, `tfpal lock` exits with 1, so the updates aren't committed in that run. They are made again after you fix the errors.

To update `.terraform.lock.hcl` to the latest allowed versions by a workflow, see [tfpal update](update.md#github-actions).

## Apply and drift detection

```yaml
- name: Fetch the provider allowlist lock file from the default branch of the central repository
  run: |
    gh api "repos/<owner>/<repo>/contents/tf-provider-allowlist-lock.yaml" \
      -H "Accept: application/vnd.github.raw" > "$RUNNER_TEMP/tf-provider-allowlist-lock.yaml"
  env:
    GH_TOKEN: ${{ steps.token.outputs.token }}

- run: tfpal lock --check "$RUNNER_TEMP/tf-provider-allowlist-lock.yaml"
  working-directory: ${{ env.WORKING_DIR }}

- run: terraform init -input=false -lockfile=readonly
  working-directory: ${{ env.WORKING_DIR }}
```
