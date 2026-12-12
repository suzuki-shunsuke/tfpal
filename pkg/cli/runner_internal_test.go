package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/suzuki-shunsuke/cobra-util/cobrautil"
	"github.com/suzuki-shunsuke/go-error-with-exit-code/ecerror"
	"github.com/suzuki-shunsuke/slog-util/slogutil"
	"github.com/suzuki-shunsuke/tfpal/pkg/command"
)

const centralLock = `# This file is generated. Don't edit it.
platforms:
  - "linux_amd64"
providers:
  - provider: "registry.terraform.io/hashicorp/null"
    versions:
      - version: "3.2.3"
        zh:
          - "zh:a"
        h1:
          linux_amd64: "h1:a"
`

const okLockHCL = `# This file is maintained automatically by "terraform init".
# Manual edits may be lost in future updates.

provider "registry.terraform.io/hashicorp/null" {
  version     = "3.2.3"
  constraints = "3.2.3"
  hashes = [
    "h1:a",
    "zh:a",
  ]
}
`

// fakeExecutor answers init and `providers` for tfpal lock.
type fakeExecutor struct{}

func (fakeExecutor) Exec(_ context.Context, _ string, param *command.Param) (*command.Result, error) {
	if param.Args[0] == "providers" {
		return &command.Result{Stdout: "Providers required by configuration:\n.\n└── provider[registry.terraform.io/hashicorp/null] 3.2.3\n"}, nil
	}
	return &command.Result{ExitCode: 1}, nil
}

type testEnv struct {
	stdin string
	envs  map[string]string
}

func runCommand(t *testing.T, te *testEnv, args ...string) (string, string, error) {
	t.Helper()
	dir := t.TempDir()
	open := func(name string) *os.File {
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		return f
	}
	stdin := open("stdin")
	if _, err := stdin.WriteString(te.stdin); err != nil {
		t.Fatal(err)
	}
	if _, err := stdin.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	stdout := open("stdout")
	stderr := open("stderr")
	env := &cobrautil.Env{
		Program: "tfpal",
		Version: "test",
		Stdin:   stdin,
		Stdout:  stdout,
		Stderr:  stderr,
		Getenv:  func(k string) string { return te.envs[k] },
		Args:    append([]string{"tfpal"}, args...),
	}
	logger := slogutil.New(&slogutil.InputNew{Name: "tfpal", Version: "test", Out: stderr})
	err := newCommand(logger, env, fakeExecutor{}).ExecuteContext(t.Context())
	read := func(name string) string {
		b, rerr := os.ReadFile(filepath.Join(dir, name))
		if rerr != nil {
			t.Fatal(rerr)
		}
		return string(b)
	}
	return read("stdout"), read("stderr"), err
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	return ecerror.GetExitCode(err)
}

func writeFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLock(t *testing.T) { //nolint:funlen,gocognit,cyclop
	t.Parallel()
	t.Run("outputs an input error as JSON", func(t *testing.T) {
		t.Parallel()
		stdout, _, err := runCommand(t, &testEnv{}, "lock", "--output", "json")
		if exitCode(err) != 1 || !errors.Is(err, cobrautil.ErrSilent) {
			t.Fatalf("unexpected error: %v", err)
		}
		result := &lockResult{}
		if err := json.Unmarshal([]byte(stdout), result); err != nil {
			t.Fatal(err)
		}
		if len(result.Errors) != 1 || !strings.Contains(result.Errors[0], "is required") || result.Directories == nil {
			t.Fatalf("unexpected result: %s", stdout)
		}
	})

	t.Run("reads the lock YAML from stdin and checks the lock file", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, ".terraform.lock.hcl"), okLockHCL)
		// --check doesn't validate --terraform-command
		stdout, _, err := runCommand(t, &testEnv{stdin: centralLock, envs: map[string]string{"TFPAL_OUTPUT": "json", "TFPAL_TERRAFORM_COMMAND": "foo"}},
			"lock", "--check", "-", dir)
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]any{
			"errors": []any{},
			"directories": []any{
				map[string]any{"dir": dir, "lock_file": filepath.Join(dir, ".terraform.lock.hcl"), "updated": false, "errors": []any{}},
			},
		}
		got := map[string]any{}
		if err := json.Unmarshal([]byte(stdout), &got); err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Fatal(diff)
		}
	})

	t.Run("fails if the lock file doesn't satisfy the allow list", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		lockYAML := filepath.Join(dir, "central.yaml")
		writeFile(t, lockYAML, centralLock)
		writeFile(t, filepath.Join(dir, ".terraform.lock.hcl"), strings.ReplaceAll(okLockHCL, "3.2.3", "3.2.2"))
		stdout, stderr, err := runCommand(t, &testEnv{}, "lock", "--check", lockYAML, dir)
		if exitCode(err) != 1 {
			t.Fatalf("unexpected error: %v", err)
		}
		if stdout != "" || !strings.Contains(stderr, "which isn't allowed") {
			t.Fatalf("unexpected output: %q %q", stdout, stderr)
		}
	})

	t.Run("exits with 3 if the lock file is updated", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		lockYAML := filepath.Join(dir, "central.yaml")
		writeFile(t, lockYAML, centralLock)
		_, _, err := runCommand(t, &testEnv{}, "lock", lockYAML, dir)
		if exitCode(err) != ExitCodeUpdated {
			t.Fatalf("unexpected error: %v", err)
		}
		b, rerr := os.ReadFile(filepath.Join(dir, ".terraform.lock.hcl"))
		if rerr != nil {
			t.Fatal(rerr)
		}
		if diff := cmp.Diff(okLockHCL, string(b)); diff != "" {
			t.Fatal(diff)
		}
		// up to date
		_, _, err = runCommand(t, &testEnv{}, "lock", lockYAML, dir)
		if err != nil {
			t.Fatal(err)
		}
	})

	t.Run("exits with 1 if some directories are updated and others fail", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		lockYAML := filepath.Join(dir, "central.yaml")
		writeFile(t, lockYAML, centralLock)
		_, _, err := runCommand(t, &testEnv{}, "lock", lockYAML, dir, filepath.Join(dir, "not-found"))
		if exitCode(err) != 1 {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("rejects an invalid terraform command", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		lockYAML := filepath.Join(dir, "central.yaml")
		writeFile(t, lockYAML, centralLock)
		_, stderr, err := runCommand(t, &testEnv{}, "lock", "--terraform-command", "terragrunt", lockYAML, dir)
		if exitCode(err) != 1 || !strings.Contains(stderr, "--terraform-command must be terraform or tofu") {
			t.Fatalf("unexpected result: %v %s", err, stderr)
		}
	})

	t.Run("rejects an invalid output format without JSON", func(t *testing.T) {
		t.Parallel()
		stdout, _, err := runCommand(t, &testEnv{}, "lock", "--output", "yaml", "x")
		if err == nil || !strings.Contains(err.Error(), "--output must be text or json") || stdout != "" {
			t.Fatalf("unexpected result: %v %q", err, stdout)
		}
	})
}

func TestGenerate(t *testing.T) {
	t.Parallel()
	t.Run("outputs errors as JSON", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		stdout, _, err := runCommand(t, &testEnv{envs: map[string]string{"TFPAL_LOCK_FILE": "lock.yaml"}},
			"generate", "--output", "json", "--allowlist-file", filepath.Join(dir, "not-found.yaml"))
		if exitCode(err) != 1 {
			t.Fatalf("unexpected error: %v", err)
		}
		result := &generateResult{}
		if err := json.Unmarshal([]byte(stdout), result); err != nil {
			t.Fatal(err)
		}
		if result.LockFile != "lock.yaml" || result.Updated || len(result.Errors) != 1 || !strings.Contains(result.Errors[0], "not-found.yaml") {
			t.Fatalf("unexpected result: %s", stdout)
		}
	})

	t.Run("rejects positional arguments", func(t *testing.T) {
		t.Parallel()
		_, stderr, err := runCommand(t, &testEnv{}, "generate", "foo")
		if exitCode(err) != 1 || !strings.Contains(stderr, "takes no positional argument") {
			t.Fatalf("unexpected result: %v %s", err, stderr)
		}
	})
}
