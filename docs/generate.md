---
description: "`tfpal generate` in the central repository: generating tf-provider-allowlist-lock.yaml, `--allowlist-file` and `--lock-file`, and how hashes are got by `terraform providers lock` and kept. Use when generate fails or a hash changed in the registry."
---

# tfpal generate

`tfpal generate` generates `tf-provider-allowlist-lock.yaml` from `tf-provider-allowlist.yaml` in the central repository.

```sh
tfpal generate
```

- `--allowlist-file` (`TFPAL_ALLOWLIST_FILE`): default `tf-provider-allowlist.yaml`
- `--lock-file` (`TFPAL_LOCK_FILE`): default `tf-provider-allowlist-lock.yaml`

tfpal gets the hashes by `terraform providers lock` per platform in a temporary directory, running the command in the current directory so that its version is resolved there (e.g. by aqua).
The hashes of versions and platforms already in the lock file are kept, so a package replaced in the registry after the version was added is detected as an error.
