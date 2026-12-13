---
description: "How tfpal differs from tfprovidercheck, which checks providers after `terraform init` with a configuration in the repository. Use to choose between them."
---

# Differences from tfprovidercheck

[tfprovidercheck](https://github.com/suzuki-shunsuke/tfprovidercheck) checks the providers and versions shown by `terraform version` after `terraform init`, with a configuration in the repository.
tfpal checks them before `terraform init` installs providers, pins their hashes, and takes the allow list from a central repository, so a pull request can't change it.
