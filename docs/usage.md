---
description: "The commands, the common flags and environment variables (`--terraform-command`, `--output`, `--log-level`, `TFPAL_*`), and the exit codes 0, 1, and 3. Use to learn which command to run or what an exit code means."
---

# Usage

```
tfpal generate [flags]
tfpal lock [--check] [flags] <allowlist-lock-file> [dir ...]
tfpal update [--include <pattern>]... [--exclude <pattern>]... [--max-update <major|minor|patch>] [flags] <allowlist-lock-file> [dir ...]
tfpal migrate [flags] [dir ...]
tfpal docs list
tfpal docs show <name>
tfpal version
tfpal completion <shell>
tfpal json-schema
```

Common flags of `generate`, `lock`, `update`, and `migrate`:

- `--terraform-command` (`TFPAL_TERRAFORM_COMMAND`): `terraform` (default) or `tofu`. `tfpal lock` and `tfpal update` also accept `terragrunt` (see [Terragrunt](terragrunt.md)). `tfpal lock --check` doesn't use it
- `--output` (`TFPAL_OUTPUT`): `text` (default) or `json`. `json` outputs the result to stdout as JSON
- `--log-level` (`TFPAL_LOG_LEVEL`): the log level

`tfpal update` also has `--include` and `--exclude`, which select the providers to update (see [tfpal update](update.md#selecting-the-providers-to-update)), and `--max-update`, which limits the update to minor or patch updates (see [tfpal update](update.md#limiting-the-update-by---max-update)). They have no environment variables.

Logs and the output of terraform are written to stderr.
The output of the `init` commands which `tfpal lock` and `tfpal update` run to list providers is written only at the debug level (see [tfpal lock](lock.md)).
A flag takes precedence over the environment variable.

`tfpal docs list` lists the documents embedded in tfpal with their descriptions as JSON, and `tfpal docs show <name>` outputs one of them. They match the installed version of tfpal.

See [tfpal generate](generate.md), [tfpal lock](lock.md), [tfpal update](update.md), and [tfpal migrate](migrate.md) for each command, and [JSON output](json_output.md) for `--output json`.

Exit codes:

- 0: succeeded. No file is changed
- 3: files are created or updated, without other errors
- 1: other errors. 1 takes precedence over 3 if both happen
