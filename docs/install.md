---
description: Install the tfpal CLI and verify downloaded release assets. Use when installing tfpal via Homebrew, Scoop, aqua, go install, or GitHub Releases, or verifying assets with gh / Cosign / packslip.
---

# Install

tfpal is written in Go. So you only have to install a binary in your `PATH`.

There are some ways to install tfpal.

1. [Homebrew](#homebrew)
1. [Scoop](#scoop)
1. [aqua](#aqua)
1. [GitHub Releases](#github-releases)
1. [Build an executable binary from source code yourself using Go](#build-an-executable-binary-from-source-code-yourself-using-go)

## Homebrew

You can install tfpal using [Homebrew](https://brew.sh/).

```sh
brew install --cask suzuki-shunsuke/tfpal/tfpal
```

## Scoop

You can install tfpal using [Scoop](https://scoop.sh/).

```sh
scoop bucket add suzuki-shunsuke https://github.com/suzuki-shunsuke/scoop-bucket
scoop install tfpal
```

## aqua

[aqua-registry >= v4.603.0 is required](https://github.com/aquaproj/aqua-registry/releases/tag/v4.603.0).

You can install tfpal using [aqua](https://aquaproj.github.io/).

```sh
aqua g -i suzuki-shunsuke/tfpal
```

## Build an executable binary from source code yourself using Go

```sh
go install github.com/suzuki-shunsuke/tfpal/cmd/tfpal@latest
```

## GitHub Releases

You can download an asset from [GitHub Releases](https://github.com/suzuki-shunsuke/tfpal/releases).
Please unarchive it and install a pre built binary into `$PATH`.

### Verify downloaded assets from GitHub Releases

You can verify downloaded assets using some tools.

1. [GitHub CLI](https://cli.github.com/)
1. [Cosign](https://github.com/sigstore/cosign)
1. [Packslip](https://packslip.dev/)

### 1. GitHub CLI

You can install GitHub CLI by aqua.

```sh
aqua g -i cli/cli
```

```sh
version=v0.0.3
asset=tfpal_darwin_arm64.tar.gz
gh release download -R suzuki-shunsuke/tfpal "$version" -p "$asset"
gh attestation verify "$asset" \
  -R suzuki-shunsuke/tfpal \
  --signer-workflow suzuki-shunsuke/go-release-workflow/.github/workflows/release.yaml
```

### 2. Cosign

You can install Cosign by aqua.

```sh
aqua g -i sigstore/cosign
```

Cosign v2.4.2 or later is required.
The name of the checksum file includes the version without the prefix `v`.

```sh
version=v0.0.3
checksum_file="tfpal_${version#v}_checksums.txt"
asset=tfpal_darwin_arm64.tar.gz
gh release download "$version" \
  -R suzuki-shunsuke/tfpal \
  -p "$asset" \
  -p "$checksum_file" \
  -p "${checksum_file}.sigstore.json"
cosign verify-blob \
  "$checksum_file" \
  --bundle "${checksum_file}.sigstore.json" \
  --certificate-identity-regexp 'https://github\.com/suzuki-shunsuke/go-release-workflow/\.github/workflows/release\.yaml@.*' \
  --certificate-oidc-issuer "https://token.actions.githubusercontent.com"
cat "$checksum_file" | sha256sum -c --ignore-missing -
```

### 3. Packslip

You can install packslip by aqua.

```sh
aqua g -i jdx/packslip
```

```sh
version=v0.0.3
asset=tfpal_darwin_arm64.tar.gz
gh release download -R suzuki-shunsuke/tfpal "$version" -p "$asset" -p packslip.sigstore.json
packslip verify packslip.sigstore.json \
    --pin ps1_mwrehkph4nlptsq2rjhguwtsku \
    --identity-prefix https://github.com/suzuki-shunsuke/go-release-workflow/.github/workflows/release.yaml@ \
    --artifact "$asset"
```

- `--pin` requires the release to be signed from the repository `suzuki-shunsuke/tfpal`, identified by its repository ID rather than its name
- `--identity-prefix` requires the release to be signed by the release workflow of [suzuki-shunsuke/go-release-workflow](https://github.com/suzuki-shunsuke/go-release-workflow)

On success, packslip prints a line starting with `ok:`.
Please make sure it shows the project and version you meant, e.g. `github.com/suzuki-shunsuke/tfpal 0.0.3`.
