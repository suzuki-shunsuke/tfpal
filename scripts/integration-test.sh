#!/usr/bin/env bash
# Integration test of tfpal with Terraform and OpenTofu against the real registries.
#
# Usage: bash scripts/integration-test.sh
#
# Environment variables:
#   TFPAL: the tfpal command (default: tfpal)
#   TF115: the path to Terraform v1.15.6 (default: installed by aqua with testdata/tf115/aqua.yaml)
#
# terraform and tofu must be in PATH.

set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
TFPAL=${TFPAL:-tfpal}
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT

PLATFORM="$(go env GOOS)_$(go env GOARCH)"

# The test runs terraform and tofu in temporary directories outside the repository,
# where aqua doesn't find aqua/aqua.yaml.
export AQUA_GLOBAL_CONFIG="$ROOT/aqua/aqua.yaml${AQUA_GLOBAL_CONFIG:+:$AQUA_GLOBAL_CONFIG}"

fail() {
  echo "::error::$*" >&2
  exit 1
}

# expect_exit <code> <command...> runs the command and checks the exit code.
expect_exit() {
  local want=$1
  shift
  local got=0
  echo "+ $*" >&2
  "$@" || got=$?
  if [ "$got" -ne "$want" ]; then
    fail "$* exited with $got, want $want"
  fi
}

# expect_fail <command...> runs the command and checks it fails.
expect_fail() {
  echo "+ $* (expected to fail)" >&2
  if "$@"; then
    fail "$* must fail"
  fi
}

assert_no_plugin_path() {
  if [ -e .terraform/plugin_path ]; then
    fail ".terraform/plugin_path must be removed in $PWD"
  fi
}

write_root() {
  local extra=${1:-}
  mkdir -p mod
  cat > main.tf <<EOF
terraform {
  required_providers {
    null = {
      source  = "hashicorp/null"
      version = "~> 3.2"
    }
$extra
  }
}

module "m" {
  source = "./mod"
}
EOF
  cat > mod/main.tf <<'EOF'
terraform {
  required_providers {
    time = {
      source  = "hashicorp/time"
      version = ">= 0.12"
    }
  }
}
EOF
}

# run_suite <terraform command> <registry host>
run_suite() {
  local tf=$1
  local host=$2
  local dir="$WORK/$tf"
  export TFPAL_TERRAFORM_COMMAND=$tf
  echo "::group::$tf: generate"
  mkdir -p "$dir/central" "$dir/root"
  cd "$dir/central"
  cat > tf-provider-allowlist.yaml <<EOF
platforms:
  - linux_amd64
  - $PLATFORM
providers:
  - provider: $host/hashicorp/null
    versions: ["3.2.3", "3.2.4"]
  - provider: $host/hashicorp/time
    versions: ["0.12.1"]
EOF
  if [ "$PLATFORM" = linux_amd64 ]; then
    sed -i '/^  - linux_amd64$/{n;d}' tf-provider-allowlist.yaml
  fi
  expect_exit 3 "$TFPAL" generate
  expect_exit 0 "$TFPAL" generate
  local central="$dir/central/tf-provider-allowlist-lock.yaml"
  echo "::endgroup::"

  echo "::group::$tf: lock"
  cd "$dir/root"
  write_root
  expect_exit 3 "$TFPAL" lock "$central"
  assert_no_plugin_path
  grep -q 'version     = "3.2.4"' .terraform.lock.hcl || fail "the latest allowed version must be selected"
  expect_exit 0 "$TFPAL" lock "$central"
  expect_exit 0 "$TFPAL" lock --check - . < "$central"
  expect_exit 0 "$tf" init -input=false -lockfile=readonly
  cp .terraform.lock.hcl "$WORK/lock.hcl"
  echo "::endgroup::"

  echo "::group::$tf: --check passes a lock file whose version doesn't satisfy the constraints, and the readonly init fails"
  sed -i 's/"~> 3.2"/"3.2.3"/' main.tf
  expect_exit 0 "$TFPAL" lock --check "$central"
  expect_fail "$tf" init -input=false -lockfile=readonly
  write_root
  echo "::endgroup::"

  echo "::group::$tf: --check passes a lock file without a required provider, and the readonly init fails"
  write_root '    random = {
      source = "hashicorp/random"
    }'
  expect_exit 0 "$TFPAL" lock --check "$central"
  expect_fail "$tf" init -input=false -lockfile=readonly
  echo "::endgroup::"

  echo "::group::$tf: lock fails with a provider which isn't allowed, restoring the lock file"
  expect_exit 1 "$TFPAL" lock "$central"
  cmp .terraform.lock.hcl "$WORK/lock.hcl" || fail "the lock file must be restored"
  assert_no_plugin_path
  # The lock file doesn't contain the provider which isn't allowed, so the readonly init fails as intended.
  expect_fail "$tf" init -input=false -lockfile=readonly
  write_root
  expect_exit 0 "$TFPAL" lock "$central"
  expect_exit 0 "$tf" init -input=false -lockfile=readonly
  echo "::endgroup::"

  echo "::group::$tf: --check doesn't touch .terraform and works with an unreachable backend"
  mkdir -p "$dir/backend"
  cd "$dir/backend"
  write_root '  }
  backend "http" {
    address = "http://127.0.0.1:9/state"'
  cp "$WORK/lock.hcl" .terraform.lock.hcl
  expect_exit 0 "$TFPAL" lock --check "$central"
  cmp .terraform.lock.hcl "$WORK/lock.hcl" || fail "--check must not change the lock file"
  if [ -e .terraform ]; then
    fail "--check must not create .terraform"
  fi
  # The update mode initializes the backend, so it fails.
  expect_exit 1 "$TFPAL" lock "$central"
  cmp .terraform.lock.hcl "$WORK/lock.hcl" || fail "the lock file must be restored"
  assert_no_plugin_path
  echo "::endgroup::"

  echo "::group::$tf: lock doesn't create a lock file without providers, like init"
  mkdir -p "$dir/no-provider"
  cd "$dir/no-provider"
  # terraform_remote_state is in the builtin provider, which isn't locked.
  cat > main.tf <<'EOF'
data "terraform_remote_state" "x" {
  backend = "local"
  config = {
    path = "other.tfstate"
  }
}
EOF
  expect_exit 0 "$TFPAL" lock "$central"
  if [ -e .terraform.lock.hcl ]; then
    fail "the lock file must not be created without providers"
  fi
  assert_no_plugin_path
  expect_exit 0 "$TFPAL" lock --check "$central"
  expect_exit 0 "$tf" init -input=false -lockfile=readonly
  if [ -e .terraform.lock.hcl ]; then
    fail "$tf init must not create the lock file without providers"
  fi
  echo "::endgroup::"

  echo "::group::$tf: --check passes a root module without a lock file, and the readonly init fails if providers are required"
  mkdir -p "$dir/no-lock"
  cd "$dir/no-lock"
  write_root
  expect_exit 0 "$TFPAL" lock --check "$central"
  expect_fail "$tf" init -input=false -lockfile=readonly
  echo "::endgroup::"
  run_migrate "$tf" "$host" "$dir"
  unset TFPAL_TERRAFORM_COMMAND
}

# run_migrate <terraform command> <registry host> <work dir>
run_migrate() {
  local tf=$1
  local host=$2
  local dir="$3/migrate"
  echo "::group::$tf: migrate"
  mkdir -p "$dir/repo/a" "$dir/repo/b"
  cd "$dir/repo/a"
  cat > main.tf <<EOF
terraform {
  required_providers {
    null = {
      source  = "$host/hashicorp/null"
      version = "3.2.3"
    }
  }
}
EOF
  cp main.tf ../b/main.tf
  "$tf" providers lock -platform=linux_amd64 -platform=windows_amd64
  cd ../b
  "$tf" providers lock -platform=linux_amd64
  cd "$dir"
  expect_exit 1 "$TFPAL" migrate --output json --platform linux_amd64 repo > "$dir/result.json"
  cat "$dir/result.json" >&2
  grep -q '"updated": true' "$dir/result.json" || fail "the allowlist file must be created"
  grep -q "provider: $host/hashicorp/null" tf-provider-allowlist.yaml || fail "the provider must be added to the allowlist file"
  if [ "$tf" = terraform ]; then
    grep -q '"type": "missing_platform"' "$dir/result.json" || fail "missing_platform must be reported"
    grep -q '"windows_amd64"' "$dir/result.json" || fail "windows_amd64 must be identified"
    # Add the identified platform and run migrate again without --platform
    {
      printf 'platforms:\n  - linux_amd64\n  - windows_amd64\n'
      sed -n '/^providers:/,$p' tf-provider-allowlist.yaml
    } > platforms.yaml
    mv platforms.yaml tf-provider-allowlist.yaml
    expect_exit 0 "$TFPAL" migrate repo
  else
    # OpenTofu writes the h1: hashes of all platforms.
    grep -q '"type": "other_platform"' "$dir/result.json" || fail "other_platform must be reported"
    if grep -q '"type": "missing_platform"' "$dir/result.json"; then
      fail "missing_platform must not be reported with OpenTofu"
    fi
  fi
  if [ -e tf-provider-allowlist-lock.yaml ]; then
    fail "migrate must not write the allowlist lock file"
  fi
  echo "::endgroup::"
}

run_tf115() {
  echo "::group::Terraform v1.15.6: lock takes the fallback path"
  local tf115=${TF115:-}
  if [ -z "$tf115" ]; then
    tf115=$(cd "$ROOT/testdata/tf115" && aqua exec -- terraform version >&2 && aqua which terraform)
  fi
  mkdir -p "$WORK/tf115/bin" "$WORK/tf115/root"
  ln -s "$tf115" "$WORK/tf115/bin/terraform"
  cd "$WORK/tf115/root"
  # Terraform v1.15.6 doesn't initialize the backend if it fails to install providers,
  # so `terraform providers` fails with a backend block.
  write_root '  }
  backend "local" {
    path = "terraform.tfstate"'
  local central="$WORK/terraform/central/tf-provider-allowlist-lock.yaml"
  local got=0
  PATH="$WORK/tf115/bin:$PATH" "$TFPAL" lock "$central" 2> "$WORK/tf115.log" || got=$?
  cat "$WORK/tf115.log" >&2
  [ "$got" -eq 3 ] || fail "tfpal lock with Terraform v1.15.6 exited with $got, want 3"
  grep -q -- "-lockfile=readonly" "$WORK/tf115.log" || fail "the fallback path must be taken with Terraform v1.15.6"
  assert_no_plugin_path
  cmp .terraform.lock.hcl "$WORK/terraform/root/.terraform.lock.hcl" || fail "the lock file must be the same as Terraform v1.17"
  expect_exit 0 env PATH="$WORK/tf115/bin:$PATH" terraform init -input=false -lockfile=readonly
  echo "::endgroup::"
}

"$TFPAL" version
terraform version
tofu version
run_suite terraform registry.terraform.io
run_suite tofu registry.opentofu.org
run_tf115
echo "The integration test passed"
