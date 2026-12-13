---
description: "Using tfpal for reusable modules tested by `terraform test`: committing .terraform.lock.hcl of test root modules and `TF_CLI_ARGS_init=-backend=false`."
---

# Reusable modules

Commit `.terraform.lock.hcl` of the directories where `terraform test` runs (don't ignore it by `.gitignore`), and pass each test root module to `tfpal lock`.
`TF_CLI_ARGS_init=-backend=false` works there because they have no backend block.
