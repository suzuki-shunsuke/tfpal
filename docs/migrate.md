---
description: "`tfpal migrate`: adding the provider versions in existing .terraform.lock.hcl to tf-provider-allowlist.yaml, `--platform`, and the reported issues mismatch, missing_platform, unknown_h1, other_platform, no_h1, and not_checked. Use when migrate reports an issue."
---

# tfpal migrate

`tfpal migrate` helps introduce tfpal into an existing monorepo (see [Introduce into an existing monorepo](monorepo.md)).

```sh
tfpal migrate --platform linux_amd64 --platform darwin_arm64
```

tfpal searches `.terraform.lock.hcl` in the directories (default: the current directory) recursively, skipping `.terraform` and `.git`, and does the following.

1. Adds the provider versions in them to `tf-provider-allowlist.yaml`. The existing lines, including comments, aren't changed
1. Generates `tf-provider-allowlist-lock.yaml` in memory in the same way as `tfpal generate`. It isn't written to a file
1. Compares each `.terraform.lock.hcl` with it, and reports what `tfpal lock --check` would reject

- `--allowlist-file` (`TFPAL_ALLOWLIST_FILE`): default `tf-provider-allowlist.yaml`. Created if it doesn't exist
- `--lock-file` (`TFPAL_LOCK_FILE`): default `tf-provider-allowlist-lock.yaml`. Read if it exists, and the hashes in it are kept in the same way as `tfpal generate`. Never written
- `--platform`: the platforms of `tf-provider-allowlist.yaml` created by tfpal. Required if the file doesn't exist, and can't be passed if it exists. Edit `platforms` in the file instead

The issues reported per provider version of each `.terraform.lock.hcl`:

| Type | Meaning |
|------|---------|
| `mismatch` | A `zh:` hash (or a hash which is neither `h1:` nor `zh:`) isn't in the allowlist lock file. The package may have been replaced or removed in the registry after the lock file was created |
| `missing_platform` | An `h1:` hash of a platform which isn't in `platforms`. tfpal identifies the platform by getting the `h1:` hashes of other platforms from the registry |
| `unknown_h1` | An `h1:` hash which doesn't match any platform tfpal tried. The candidate platforms which tfpal failed to get are reported too |
| `other_platform` | OpenTofu only. An `h1:` hash of a platform which isn't in `platforms`. OpenTofu records the `h1:` hashes of all platforms, so tfpal doesn't identify the platforms |
| `no_h1` | No `h1:` hash |
| `not_checked` | The hashes of the version couldn't be got from the registry |

Exit codes:

- 0: no issue, and `tf-provider-allowlist.yaml` isn't changed
- 3: `tf-provider-allowlist.yaml` is created or updated, without issues
- 1: issues or other errors. `tf-provider-allowlist.yaml` is written in this case too
