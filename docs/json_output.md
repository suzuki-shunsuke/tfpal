---
description: "The JSON output of `--output json` for generate, lock, update, and migrate: the fields, which ones are always output, and how to tell success from failure. Use when parsing tfpal's output in a script."
---

# JSON output

`tfpal generate --output json`:

```json
{
  "lock_file": "tf-provider-allowlist-lock.yaml",
  "updated": true,
  "errors": []
}
```

`tfpal lock --output json`:

```json
{
  "errors": [],
  "directories": [
    {
      "dir": "aws/foo",
      "lock_file": "aws/foo/.terraform.lock.hcl",
      "updated": true,
      "errors": []
    }
  ]
}
```

- `errors` and `directories` are always output. The top level `errors` has errors which don't belong to a directory: errors before processing directories, such as an invalid lock YAML, and the cancellation by a signal
- A directory succeeded if its `errors` is empty
- tfpal outputs one JSON after parsing flags. If flags can't be parsed, or tfpal panics, JSON may not be output. Treat no JSON as a failure
- Adding fields is a compatible change

`tfpal update --output json` outputs the same JSON as `tfpal lock`.

`tfpal migrate --output json`:

```json
{
  "allowlist_file": "tf-provider-allowlist.yaml",
  "updated": true,
  "missing_platforms": ["darwin_amd64"],
  "errors": [],
  "directories": [
    {
      "dir": "aws/foo",
      "lock_file": "aws/foo/.terraform.lock.hcl",
      "issues": [
        {
          "type": "missing_platform",
          "provider": "registry.terraform.io/integrations/github",
          "version": "6.13.0",
          "hashes": ["h1:..."],
          "platforms": ["darwin_amd64"]
        }
      ],
      "errors": []
    }
  ]
}
```

- `directories` has all directories where `.terraform.lock.hcl` is found. `issues`, `hashes`, and `platforms` are always output
- `hashes` is the hashes of the issue. `platforms` is the platforms to add for `missing_platform`, and the candidate platforms which tfpal failed to get for `unknown_h1`
- `missing_platforms` is all platforms of `missing_platform`
- The top level `errors` has errors which don't belong to a directory, such as the failure to get the hashes of a provider version
- A directory has no problem if its `issues` and `errors` are empty
- The other rules are the same as `tfpal lock`
