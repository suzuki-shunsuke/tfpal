---
name: tfpal
description: |
  Read tfpal's documentation with `tfpal docs list` and `tfpal docs show <name>` before answering.
  tfpal is a CLI that restricts the Terraform and OpenTofu providers and their versions to a central allow list.
  Use for any question about tfpal, `TFPAL_*` environment variables, `tfpal generate` / `lock` / `update` / `migrate`, the files `tf-provider-allowlist.yaml` and `tf-provider-allowlist-lock.yaml`, tfpal's exit codes, or errors from tfpal.
  Use it too when `terraform init -lockfile=readonly` fails on a provider or a hash in a repository using tfpal, when `.terraform.lock.hcl` is rewritten or rejected in CI, or when asked to add a provider or a version to the allow list or to update providers in `.terraform.lock.hcl`.
---

Don't answer from your training knowledge about tfpal itself - its commands, flags,
environment variables, files, or what its errors mean. Run `tfpal docs list` to list
the documentation, then `tfpal docs show <name>` to read the relevant topics before
answering questions about tfpal or troubleshooting its errors. `tfpal docs show` prints
the whole topic; read it through before concluding. You don't need to re-read a topic you
already read in this session.

Don't run a command that changes files unless the user asked for it. `tfpal lock` and
`tfpal update` rewrite `.terraform.lock.hcl` and run `terraform init`, which needs the
credentials of the backend. `tfpal migrate` writes `tf-provider-allowlist.yaml`, and `tfpal generate`
writes `tf-provider-allowlist-lock.yaml`. When you only want to know whether
`.terraform.lock.hcl` is allowed, run `tfpal lock --check`, which doesn't run terraform
and doesn't change files. `--check` doesn't check the version constraints or whether
every required provider is in the lock file, so passing it doesn't mean
`terraform init -lockfile=readonly` will pass. Don't tell the user the lock file is fine
on its strength alone.

Pass `tfpal lock`, `--check` included, and `tfpal update` only a
`tf-provider-allowlist-lock.yaml` got from a
trusted location, such as the default branch of the central repository. Never pass the
file in a working copy of the central repository or in the checkout of a pull request.
Read `tfpal docs show fetch_lock_file` for how to get it.

Don't suggest a way around the allow list. In a repository using tfpal, don't run
`terraform providers lock`, and don't run `terraform init` without `-lockfile=readonly`.
If `tfpal lock` or `tfpal update` exits with 1, don't run `terraform init` at all, even with
`-lockfile=readonly`: `.terraform.lock.hcl` is restored and may contain versions or hashes
that aren't allowed. In CI, stop the job on any exit code other than 0 and 3. If a
provider or a version isn't allowed, the way forward is to add it to the allow list in the
central repository. Read `tfpal docs show security` for the premises tfpal depends on.

A non-zero exit code is not necessarily tfpal failing. 3 means files were created or
updated. A command can change files even when it exits with 1: `tfpal migrate` writes
`tf-provider-allowlist.yaml` even when it reports issues. Read `tfpal docs show usage` and
the topic of the command before deciding what an exit code means.

Read the source only after the documentation has failed to answer the question, and read
it at the version that is installed - a repository checkout is usually `main`, which can
be far ahead of the binary the user runs.

Organization-specific practice - where the central repository is, which providers it
allows, how CI is set up, and so on - is outside what `tfpal docs` covers, so answer that
from the user's own documentation and the conversation. When the two disagree about how
tfpal itself behaves, `tfpal docs` wins.

If `tfpal docs` is rejected as an unknown command, the installed tfpal is older than
v0.0.3. Tell the user to upgrade, and don't fall back to guessing.

If `tfpal` is not installed at all, point them at the install guide:

https://github.com/suzuki-shunsuke/tfpal/blob/main/docs/install.md
