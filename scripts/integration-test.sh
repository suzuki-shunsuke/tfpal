#!/usr/bin/env bash
# Integration test of tfpal with Terraform, OpenTofu, and Terragrunt against the real registries.
#
# Usage: bash scripts/integration-test.sh
#
# Environment variables:
#   TFPAL: the tfpal command (default: tfpal)
#   TF115: the path to Terraform v1.15.6 (default: installed by aqua with testdata/tf115/aqua.yaml)
#
# terraform, tofu, and terragrunt must be in PATH.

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
  expect_exit 0 "$TFPAL" lock "$central" 2> "$WORK/lock.log"
  cat "$WORK/lock.log" >&2
  # The output of init with the empty plugin directory has errors which are expected, so it is shown only at the debug level.
  if grep -q "Error:" "$WORK/lock.log"; then
    fail "the output of init must not be shown unless the log level is debug"
  fi
  TFPAL_LOG_LEVEL=debug expect_exit 0 "$TFPAL" lock "$central" 2> "$WORK/lock.log"
  cat "$WORK/lock.log" >&2
  grep -q "Error:" "$WORK/lock.log" || fail "the output of init must be shown at the debug level"
  expect_exit 0 "$TFPAL" lock --check - . < "$central"
  expect_exit 0 "$tf" init -input=false -lockfile=readonly
  cp .terraform.lock.hcl "$WORK/lock.hcl"
  echo "::endgroup::"

  echo "::group::$tf: update updates the version which lock keeps"
  sed -i 's/"~> 3.2"/"3.2.3"/' main.tf
  expect_exit 3 "$TFPAL" lock "$central"
  write_root
  # lock keeps 3.2.3, which satisfies "~> 3.2", and only rewrites the constraints.
  expect_exit 3 "$TFPAL" lock "$central"
  grep -q 'version     = "3.2.3"' .terraform.lock.hcl || fail "lock must keep the version in the lock file"
  expect_exit 3 "$TFPAL" update "$central"
  assert_no_plugin_path
  cmp .terraform.lock.hcl "$WORK/lock.hcl" || fail "update must select the latest allowed version"
  expect_exit 0 "$TFPAL" update "$central"
  expect_exit 0 "$tf" init -input=false -lockfile=readonly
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
  # tfpal lock without --check initializes the backend, so it fails.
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

assert_no_terragrunt_cache() {
  if [ -e .terragrunt-cache ] || [ -e .terraform ]; then
    fail "tfpal lock must not use .terragrunt-cache and .terraform in $PWD"
  fi
}

# tg_readonly_init runs the readonly init through Terragrunt as tfaction does.
tg_readonly_init() {
  terragrunt run -- init -input=false -lockfile=readonly
}

# run_terragrunt <terraform command>
# It uses the allowlist lock file and the lock file created by run_suite.
run_terragrunt() {
  local tf=$1
  local dir="$WORK/terragrunt-$tf"
  local central="$WORK/$tf/central/tf-provider-allowlist-lock.yaml"
  local want="$WORK/$tf/root/.terraform.lock.hcl"
  export TG_TF_PATH=$tf
  echo "::group::terragrunt ($tf): lock"
  mkdir -p "$dir/unit"
  cd "$dir/unit"
  write_root
  touch terragrunt.hcl
  expect_exit 3 "$TFPAL" lock --terraform-command terragrunt "$central"
  assert_no_terragrunt_cache
  cmp .terraform.lock.hcl "$want" || fail "the lock file must be the same as $tf"
  expect_exit 0 "$TFPAL" lock --terraform-command terragrunt "$central"
  expect_exit 0 "$TFPAL" lock --terraform-command terragrunt --check "$central"
  expect_exit 0 tg_readonly_init
  # A cache made by Terragrunt doesn't affect tfpal.
  expect_exit 0 "$TFPAL" lock --terraform-command terragrunt "$central"
  rm -rf .terragrunt-cache
  echo "::endgroup::"

  echo "::group::terragrunt ($tf): Terragrunt runs $tf under the unit, where a tool manager such as aqua finds its configuration"
  mkdir -p "$dir/guard"
  # The wrapper works only under the unit, like aqua with aqua.yaml in the repository.
  # Compare the physical paths because the temporary directory can be a symbolic link (e.g. /var on macOS).
  printf '#!/usr/bin/env bash\ncase "$(pwd -P)/" in\n  "%s/"*) exec "%s" "$@" ;;\nesac\necho "%s is run outside the unit: $(pwd -P)" >&2\nexit 1\n' \
    "$(cd "$dir/unit" && pwd -P)" "$(command -v "$tf")" "$tf" > "$dir/guard/$tf"
  chmod +x "$dir/guard/$tf"
  rm .terraform.lock.hcl
  TG_TF_PATH="$dir/guard/$tf" expect_exit 3 "$TFPAL" lock --terraform-command terragrunt "$central"
  assert_no_terragrunt_cache
  cmp .terraform.lock.hcl "$want" || fail "the lock file must be the same as $tf"
  echo "::endgroup::"

  echo "::group::terragrunt ($tf): lock fails with a provider which isn't allowed, restoring the lock file"
  write_root '    random = {
      source = "hashicorp/random"
    }'
  expect_exit 1 "$TFPAL" lock --terraform-command terragrunt "$central"
  cmp .terraform.lock.hcl "$want" || fail "the lock file must be restored"
  assert_no_terragrunt_cache
  expect_fail tg_readonly_init
  rm -rf .terragrunt-cache
  write_root
  echo "::endgroup::"

  echo "::group::terragrunt ($tf): the lock file of the module given by terraform { source } isn't used"
  mkdir -p "$dir/source/module" "$dir/source/unit"
  cd "$dir/source/module"
  write_root
  # A lock file which tfpal doesn't check.
  sed -E 's/"(h1|zh):[^"]*"/"\1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="/' "$want" > .terraform.lock.hcl
  cd "$dir/source/unit"
  printf 'terraform {\n  source = "../module"\n}\n' > terragrunt.hcl
  # Without .terraform.lock.hcl in the unit, the readonly init uses the lock file of the module.
  expect_fail tg_readonly_init
  rm -rf .terragrunt-cache .terraform.lock.hcl
  expect_exit 3 "$TFPAL" lock --terraform-command terragrunt "$central"
  assert_no_terragrunt_cache
  cmp .terraform.lock.hcl "$want" || fail "the lock file must be generated from the allowlist"
  expect_exit 0 tg_readonly_init
  echo "::endgroup::"

  echo "::group::terragrunt ($tf): Terragrunt initializes the units of dependency blocks"
  mkdir -p "$dir/dependency/d" "$dir/dependency/c"
  cd "$dir/dependency/d"
  printf 'terraform {\n  backend "local" {\n    path = "%s"\n  }\n}\n\noutput "x" {\n  value = "y"\n}\n' "$dir/dependency/d.tfstate" > main.tf
  touch terragrunt.hcl
  terragrunt run -- apply -input=false -auto-approve
  # Terragrunt has to initialize d in tfpal lock, as in a fresh checkout. The state is outside the cache.
  rm -rf .terragrunt-cache
  cd "$dir/dependency/c"
  write_root
  printf 'variable "x" {\n  type = string\n}\n' > variables.tf
  printf 'dependency "d" {\n  config_path = "../d"\n}\n\ninputs = {\n  x = dependency.d.outputs.x\n}\n' > terragrunt.hcl
  expect_exit 3 "$TFPAL" lock --terraform-command terragrunt "$central"
  assert_no_terragrunt_cache
  cmp .terraform.lock.hcl "$want" || fail "the lock file must have only the providers of the unit"
  expect_exit 0 tg_readonly_init
  echo "::endgroup::"
  unset TG_TF_PATH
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

  echo "::group::Terraform v1.15.6 through Terragrunt: lock takes the fallback path"
  mkdir -p "$WORK/tf115/unit"
  cd "$WORK/tf115/unit"
  write_root '  }
  backend "local" {
    path = "terraform.tfstate"'
  touch terragrunt.hcl
  got=0
  TG_TF_PATH="$WORK/tf115/bin/terraform" "$TFPAL" lock --terraform-command terragrunt "$central" 2> "$WORK/tf115-tg.log" || got=$?
  cat "$WORK/tf115-tg.log" >&2
  [ "$got" -eq 3 ] || fail "tfpal lock with Terraform v1.15.6 through Terragrunt exited with $got, want 3"
  grep -q -- "-lockfile=readonly" "$WORK/tf115-tg.log" || fail "the fallback path must be taken with Terraform v1.15.6 through Terragrunt"
  assert_no_terragrunt_cache
  cmp .terraform.lock.hcl "$WORK/terraform/root/.terraform.lock.hcl" || fail "the lock file must be the same as Terraform v1.17"
  expect_exit 0 env TG_TF_PATH="$WORK/tf115/bin/terraform" terragrunt run -- init -input=false -lockfile=readonly
  echo "::endgroup::"
}

"$TFPAL" version
terraform version
tofu version
run_suite terraform registry.terraform.io
run_suite tofu registry.opentofu.org
terragrunt --version
run_terragrunt terraform
run_terragrunt tofu
run_tf115
echo "The integration test passed"
