---
description: "The premises tfpal's protection depends on: where tf-provider-allowlist-lock.yaml comes from, running `terraform init -lockfile=readonly`, protecting workflows, and exit codes not to proceed on. Use when setting up tfpal in CI or reviewing whether a setup can be bypassed."
---

# Security

tfpal protects you only if the following premises hold.

- Pass `tf-provider-allowlist-lock.yaml` got from a trusted location, such as the default branch of the central repository. Don't pass the file in the checkout of a pull request: the pull request could add a provider to it and use the provider in the same pull request. This applies even if the central repository itself has root modules
- If you fetch the file from a ref other than the default branch, use a protected branch or a protected tag. Never the head branch of a pull request or `refs/pull/N/head`
- Always run `terraform init -lockfile=readonly` after `tfpal lock`, in CI, and stop the job if it fails
- Protect the workflow files by review (e.g. CODEOWNERS or a ruleset), and give the credentials of the backend and the cloud only to workflows which a pull request can't change. Otherwise a pull request could remove the `tfpal lock` step or `-lockfile=readonly`
- Don't run `terraform init` if `tfpal lock` exits with 1. Then `.terraform.lock.hcl` is restored and may contain versions or hashes which aren't allowed, and `terraform init -lockfile=readonly` only checks that the providers match `.terraform.lock.hcl`. Fail on any exit code other than 0 and 3
- Don't set `dev_overrides` in the CLI configuration in CI, and don't run `terraform providers lock` in the repositories using tfpal
