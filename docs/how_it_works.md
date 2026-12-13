---
description: "How tfpal restricts Terraform and OpenTofu providers to a central allow list: the flow from tf-provider-allowlist.yaml through `tfpal generate` and `tfpal lock` to `terraform init -lockfile=readonly`. Read first to understand which repository runs which command."
---

# How tfpal works

```mermaid
flowchart LR
  A[tf-provider-allowlist.yaml] -->|tfpal generate| B[tf-provider-allowlist-lock.yaml]
  B -->|fetch from a trusted location| C[tfpal lock]
  C --> D[.terraform.lock.hcl]
  D -->|terraform init -lockfile=readonly| E[providers]
```

1. In the central repository, people write the allowed providers and versions in `tf-provider-allowlist.yaml`, and `tfpal generate` writes their hashes to `tf-provider-allowlist-lock.yaml`. The change is reviewed and merged
1. In a repository using Terraform, CI fetches `tf-provider-allowlist-lock.yaml` from a trusted location (e.g. the default branch of the central repository), and `tfpal lock` generates `.terraform.lock.hcl` from it
1. CI runs `terraform init -lockfile=readonly`, which fails if a provider isn't in `.terraform.lock.hcl` or its hash doesn't match
