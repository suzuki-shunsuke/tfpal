---
description: "Introducing tfpal into an existing monorepo with `tfpal migrate`: the steps to make existing .terraform.lock.hcl fit in the allow list before enabling `tfpal lock --check`. Use when apply or drift detection would fail after enabling tfpal."
---

# Introduce into an existing monorepo

Once tfpal is enabled, `tfpal lock --check` in apply and drift detection fails for a root module whose existing `.terraform.lock.hcl` contains versions or hashes which aren't in `tf-provider-allowlist-lock.yaml`, until a pull request of the root module updates the lock file.
To enable tfpal for all root modules at once, make the existing lock files fit in the allow list first:

1. Run `tfpal migrate` in the monorepo. To add to the allow list of the central repository, put its `tf-provider-allowlist.yaml` and `tf-provider-allowlist-lock.yaml` on the default branch in the working directory, or pass them by `--allowlist-file` and `--lock-file`
1. If `missing_platform` is reported, add the platforms to `platforms` in `tf-provider-allowlist.yaml`, and run `tfpal migrate` again without `--platform`. It confirms that all versions are available for the platforms: otherwise `tfpal generate` in the central repository fails. If you don't add the platforms, recreate the lock files in step 4
1. Put only `tf-provider-allowlist.yaml` in a pull request of the central repository, and merge it. Don't put `tf-provider-allowlist-lock.yaml` generated on your machine: `tfpal generate` in the central repository generates it
1. Recreate `.terraform.lock.hcl` of the reported root modules (`missing_platform` you didn't fix, `other_platform`, `no_h1`) by `tfpal lock` with the central `tf-provider-allowlist-lock.yaml` after the merge. `tfpal lock` initializes the backend, so the credentials of the backend are required
1. Confirm all root modules by `tfpal lock --check`, and enable tfpal. `--check` passes a root module without `.terraform.lock.hcl`, and `tfpal migrate` doesn't report it. A root module without providers needs no `.terraform.lock.hcl`, but for a root module which uses providers and has no `.terraform.lock.hcl`, run `tfpal lock` without `--check` and commit the lock file. Otherwise `terraform init -lockfile=readonly` in apply and drift detection fails

`mismatch` means the package in the registry may have been replaced or removed after the lock file was created. Investigate it before trusting the current package.
