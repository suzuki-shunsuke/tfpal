---
description: "How to fetch tf-provider-allowlist-lock.yaml from the default branch of the central repository with GitHub CLI, in CI and on developers' machines. Use when tfpal lock needs the allow list lock file."
---

# Fetch tf-provider-allowlist-lock.yaml

tfpal doesn't fetch the file. Get it from a trusted location (see [Security](security.md)). For example, get it from the default branch of the central repository by GitHub CLI:

```sh
gh api "repos/<owner>/<repo>/contents/tf-provider-allowlist-lock.yaml" \
  -H "Accept: application/vnd.github.raw" > "$RUNNER_TEMP/tf-provider-allowlist-lock.yaml"
```

Without the `ref` query parameter, the default branch is used.
If the central repository is private, the token needs the `contents:read` permission of it.

On developers' machines:

```sh
gh api "repos/<owner>/<repo>/contents/tf-provider-allowlist-lock.yaml" \
  -H "Accept: application/vnd.github.raw" | tfpal lock - .
```

Don't pass the file in your working copy of the central repository.
Include the platform of your machine in `platforms`, and don't run `terraform providers lock`.
