package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/suzuki-shunsuke/cobra-util/cobrautil"
	"github.com/suzuki-shunsuke/go-error-with-exit-code/ecerror"
	"github.com/suzuki-shunsuke/slog-util/slogutil"
	"github.com/suzuki-shunsuke/tfpal/pkg/command"
	"github.com/suzuki-shunsuke/tfpal/pkg/command/commandtest"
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
	// executor replaces fakeExecutor
	executor command.Executor
	// ctx replaces t.Context()
	ctx context.Context //nolint:containedctx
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
	var executor command.Executor = fakeExecutor{}
	if te.executor != nil {
		executor = te.executor
	}
	ctx := te.ctx
	if ctx == nil {
		ctx = t.Context()
	}
	err := newCommand(logger, env, executor).ExecuteContext(ctx)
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
		_, stderr, err := runCommand(t, &testEnv{}, "lock", "--terraform-command", "terraform-ls", lockYAML, dir)
		if exitCode(err) != 1 || !strings.Contains(stderr, "--terraform-command must be terraform, tofu, or terragrunt") {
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

// rangeExecutor answers `providers` with the version constraint "~> 3.2".
type rangeExecutor struct{}

func (rangeExecutor) Exec(_ context.Context, _ string, param *command.Param) (*command.Result, error) {
	if param.Args[0] == "providers" {
		return &command.Result{Stdout: "Providers required by configuration:\n.\n└── provider[registry.terraform.io/hashicorp/null] ~> 3.2\n"}, nil
	}
	return &command.Result{ExitCode: 1}, nil
}

// centralLockTwoVersions allows 3.2.3 and 3.2.4.
const centralLockTwoVersions = centralLock + `      - version: "3.2.4"
        zh:
          - "zh:b"
        h1:
          linux_amd64: "h1:b"
`

func TestUpdate(t *testing.T) { //nolint:funlen,cyclop
	t.Parallel()
	oldLock, newLock := updateLocks()

	t.Run("updates the lock file to the latest allowed version and exits with 3", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		lockYAML := filepath.Join(dir, "central.yaml")
		writeFile(t, lockYAML, centralLockTwoVersions)
		lockFile := filepath.Join(dir, ".terraform.lock.hcl")
		writeFile(t, lockFile, oldLock)
		te := &testEnv{executor: rangeExecutor{}}
		// tfpal lock keeps the version
		if _, _, err := runCommand(t, te, "lock", lockYAML, dir); err != nil {
			t.Fatal(err)
		}
		stdout, _, err := runCommand(t, te, "update", "--output", "json", lockYAML, dir)
		if exitCode(err) != ExitCodeUpdated {
			t.Fatalf("unexpected error: %v", err)
		}
		want := map[string]any{
			"errors": []any{},
			"directories": []any{
				map[string]any{"dir": dir, "lock_file": lockFile, "updated": true, "errors": []any{}},
			},
		}
		got := map[string]any{}
		if err := json.Unmarshal([]byte(stdout), &got); err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Fatal(diff)
		}
		b, rerr := os.ReadFile(lockFile)
		if rerr != nil {
			t.Fatal(rerr)
		}
		if diff := cmp.Diff(newLock, string(b)); diff != "" {
			t.Fatal(diff)
		}
		// up to date
		if _, _, err := runCommand(t, te, "update", lockYAML, dir); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("requires the path to the lock YAML", func(t *testing.T) {
		t.Parallel()
		_, stderr, err := runCommand(t, &testEnv{}, "update")
		if exitCode(err) != 1 || !strings.Contains(stderr, "is required: tfpal update [--include <pattern>]... [--exclude <pattern>]... [--max-update <major|minor|patch>] <allowlist-lock-file> [dir ...]") {
			t.Fatalf("unexpected result: %v %s", err, stderr)
		}
	})

	t.Run("rejects an invalid terraform command", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		lockYAML := filepath.Join(dir, "central.yaml")
		writeFile(t, lockYAML, centralLock)
		_, stderr, err := runCommand(t, &testEnv{}, "update", "--terraform-command", "terraform-ls", lockYAML, dir)
		if exitCode(err) != 1 || !strings.Contains(stderr, "--terraform-command must be terraform, tofu, or terragrunt") {
			t.Fatalf("unexpected result: %v %s", err, stderr)
		}
	})

	t.Run("rejects --check", func(t *testing.T) {
		t.Parallel()
		_, _, err := runCommand(t, &testEnv{}, "update", "--check", "x")
		if err == nil || !strings.Contains(err.Error(), "unknown flag: --check") {
			t.Fatalf("unexpected result: %v", err)
		}
	})
}

// updateLocks returns .terraform.lock.hcl before and after tfpal update with centralLockTwoVersions and rangeExecutor.
func updateLocks() (string, string) {
	oldLock := strings.ReplaceAll(okLockHCL, `constraints = "3.2.3"`, `constraints = "~> 3.2"`)
	newLock := strings.NewReplacer(`version     = "3.2.3"`, `version     = "3.2.4"`, `"h1:a"`, `"h1:b"`, `"zh:a"`, `"zh:b"`).Replace(oldLock)
	return oldLock, newLock
}

func TestUpdate_filter(t *testing.T) { //nolint:funlen,cyclop,gocognit
	t.Parallel()
	oldLock, newLock := updateLocks()

	t.Run("--exclude keeps the version", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		lockYAML := filepath.Join(dir, "central.yaml")
		writeFile(t, lockYAML, centralLockTwoVersions)
		lockFile := filepath.Join(dir, ".terraform.lock.hcl")
		writeFile(t, lockFile, oldLock)
		te := &testEnv{executor: rangeExecutor{}}
		_, stderr, err := runCommand(t, te, "update", "--exclude", "foo/bar, hashicorp/null", lockYAML, dir)
		if err != nil {
			t.Fatalf("unexpected error: %v %s", err, stderr)
		}
		if strings.Contains(stderr, "hashicorp/null") || !strings.Contains(stderr, "the pattern matches no provider required by the directories") || !strings.Contains(stderr, "--exclude foo/bar") {
			t.Fatalf("unexpected stderr: %s", stderr)
		}
		b, rerr := os.ReadFile(lockFile)
		if rerr != nil {
			t.Fatal(rerr)
		}
		if diff := cmp.Diff(oldLock, string(b)); diff != "" {
			t.Fatal(diff)
		}
		// --include updates it
		if _, _, err := runCommand(t, te, "update", "--include", "hashicorp/foo", "--include", "registry.terraform.io/hashicorp/null", lockYAML, dir); exitCode(err) != ExitCodeUpdated {
			t.Fatalf("unexpected error: %v", err)
		}
		b, rerr = os.ReadFile(lockFile)
		if rerr != nil {
			t.Fatal(rerr)
		}
		if diff := cmp.Diff(newLock, string(b)); diff != "" {
			t.Fatal(diff)
		}
	})

	t.Run("rejects invalid patterns before processing directories", func(t *testing.T) {
		t.Parallel()
		tests := []struct {
			name string
			args []string
			want string
		}{
			{name: "an empty value", args: []string{"--include", ""}, want: `--include has an empty pattern: ""`},
			{name: "an empty value with another value", args: []string{"--exclude", "hashicorp/null", "--exclude", ""}, want: `--exclude has an empty pattern: ""`},
			{name: "an empty pattern after a comma", args: []string{"--include", "hashicorp/null,"}, want: `--include has an empty pattern: "hashicorp/null,"`},
			{name: "a pattern with one part", args: []string{"--include", "null"}, want: `--include "null" must be <namespace>/<type> or <hostname>/<namespace>/<type>`},
			{name: "a bad pattern", args: []string{"--exclude", "hashicorp/[null"}, want: `--exclude "hashicorp/[null" is an invalid pattern`},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()
				dir := t.TempDir()
				lockYAML := filepath.Join(dir, "central.yaml")
				writeFile(t, lockYAML, centralLockTwoVersions)
				args := append(append([]string{"update", "--output", "json"}, tt.args...), lockYAML, dir)
				stdout, _, err := runCommand(t, &testEnv{executor: rangeExecutor{}}, args...)
				if exitCode(err) != 1 {
					t.Fatalf("unexpected error: %v", err)
				}
				got := map[string]any{}
				if err := json.Unmarshal([]byte(stdout), &got); err != nil {
					t.Fatal(err)
				}
				errs, _ := got["errors"].([]any)
				if len(errs) != 1 || !strings.Contains(errs[0].(string), tt.want) || cmp.Diff([]any{}, got["directories"]) != "" { //nolint:forcetypeassert
					t.Fatalf("unexpected output: %s", stdout)
				}
				if _, err := os.Stat(filepath.Join(dir, ".terraform.lock.hcl")); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("no directory must be processed: %v", err)
				}
			})
		}
	})

	t.Run("doesn't warn about unmatched patterns if it is interrupted", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		lockYAML := filepath.Join(dir, "central.yaml")
		writeFile(t, lockYAML, centralLockTwoVersions)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		te := &testEnv{executor: cancelingExecutor{cancel: cancel}, ctx: ctx}
		_, stderr, err := runCommand(t, te, "update", "--include", "hashicorp/foo", lockYAML, dir)
		if exitCode(err) != 1 || !strings.Contains(stderr, "canceled") || strings.Contains(stderr, "matches no provider") {
			t.Fatalf("unexpected result: %v %s", err, stderr)
		}
	})

	t.Run("doesn't warn about unmatched patterns if no directory is listed", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		lockYAML := filepath.Join(dir, "central.yaml")
		writeFile(t, lockYAML, centralLockTwoVersions)
		// The providers aren't listed because the commands fail.
		te := &testEnv{executor: failingExecutor{}}
		_, stderr, err := runCommand(t, te, "update", "--include", "hashicorp/foo", lockYAML, dir)
		if exitCode(err) != 1 || strings.Contains(stderr, "matches no provider") {
			t.Fatalf("unexpected result: %v %s", err, stderr)
		}
	})
}

func TestUpdate_maxUpdate(t *testing.T) { //nolint:funlen,gocognit,cyclop
	t.Parallel()
	oldLock, newLock := updateLocks()

	t.Run("warns if the base version isn't a candidate", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		lockYAML := filepath.Join(dir, "central.yaml")
		writeFile(t, lockYAML, centralLockTwoVersions)
		lockFile := filepath.Join(dir, ".terraform.lock.hcl")
		// 3.1.0 isn't allowed
		writeFile(t, lockFile, strings.ReplaceAll(oldLock, `version     = "3.2.3"`, `version     = "3.1.0"`))
		te := &testEnv{executor: rangeExecutor{}}
		_, stderr, err := runCommand(t, te, "update", "--max-update", "minor", lockYAML, dir)
		if exitCode(err) != ExitCodeUpdated {
			t.Fatalf("unexpected error: %v %s", err, stderr)
		}
		if !strings.Contains(stderr, "3.1.0") || !strings.Contains(stderr, "isn't a candidate because it isn't allowed by the provider allowlist") || !strings.Contains(stderr, "--max-update minor") {
			t.Fatalf("unexpected stderr: %s", stderr)
		}
		b, rerr := os.ReadFile(lockFile)
		if rerr != nil {
			t.Fatal(rerr)
		}
		if diff := cmp.Diff(newLock, string(b)); diff != "" {
			t.Fatal(diff)
		}
	})

	t.Run("doesn't read the base version without --max-update", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		lockYAML := filepath.Join(dir, "central.yaml")
		writeFile(t, lockYAML, centralLockTwoVersions)
		writeFile(t, filepath.Join(dir, ".terraform.lock.hcl"), strings.ReplaceAll(oldLock, `version     = "3.2.3"`, `version     = "3.1.0"`))
		_, stderr, err := runCommand(t, &testEnv{executor: rangeExecutor{}}, "update", "--max-update", "major", lockYAML, dir)
		if exitCode(err) != ExitCodeUpdated || strings.Contains(stderr, "isn't a candidate") {
			t.Fatalf("unexpected result: %v %s", err, stderr)
		}
	})

	t.Run("rejects invalid values before processing directories", func(t *testing.T) {
		t.Parallel()
		for _, v := range []string{"", "Minor", "foo"} {
			t.Run(v, func(t *testing.T) {
				t.Parallel()
				dir := t.TempDir()
				lockYAML := filepath.Join(dir, "central.yaml")
				writeFile(t, lockYAML, centralLockTwoVersions)
				stdout, _, err := runCommand(t, &testEnv{executor: rangeExecutor{}}, "update", "--output", "json", "--max-update", v, lockYAML, dir)
				if exitCode(err) != 1 {
					t.Fatalf("unexpected error: %v", err)
				}
				got := map[string]any{}
				if err := json.Unmarshal([]byte(stdout), &got); err != nil {
					t.Fatal(err)
				}
				errs, _ := got["errors"].([]any)
				want := fmt.Sprintf("--max-update must be major, minor, or patch, but got %q", v)
				if len(errs) != 1 || errs[0] != want || cmp.Diff([]any{}, got["directories"]) != "" {
					t.Fatalf("unexpected output: %s", stdout)
				}
				if _, err := os.Stat(filepath.Join(dir, ".terraform.lock.hcl")); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("no directory must be processed: %v", err)
				}
			})
		}
	})
}

// cancelingExecutor answers like rangeExecutor and cancels the context after listing the providers.
type cancelingExecutor struct {
	cancel context.CancelFunc
}

func (e cancelingExecutor) Exec(ctx context.Context, tf string, param *command.Param) (*command.Result, error) {
	r, err := rangeExecutor{}.Exec(ctx, tf, param)
	if param.Args[0] == "providers" {
		e.cancel()
	}
	return r, err
}

// failingExecutor fails every command.
type failingExecutor struct{}

func (failingExecutor) Exec(context.Context, string, *command.Param) (*command.Result, error) {
	return nil, errors.New("failed")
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

func TestMigrate(t *testing.T) { //nolint:funlen,gocognit,cyclop
	t.Parallel()
	lockHCL := func(hashes ...string) string {
		return "provider \"registry.terraform.io/hashicorp/null\" {\n  version = \"3.2.3\"\n  hashes = [\n    \"" +
			strings.Join(hashes, "\",\n    \"") + "\",\n  ]\n}\n"
	}
	setup := func(t *testing.T) (string, string) {
		t.Helper()
		dir := t.TempDir()
		for name, content := range map[string]string{
			"a": lockHCL("h1:3.2.3-linux_amd64", "h1:3.2.3-darwin_amd64", "zh:a"),
			"b": lockHCL("h1:3.2.3-linux_amd64", "zh:replaced"),
			"c": lockHCL("zh:a"),
			"d": lockHCL("h1:3.2.3-linux_amd64", "zh:a"),
		} {
			if err := os.MkdirAll(filepath.Join(dir, "repo", name), 0o755); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(dir, "repo", name, ".terraform.lock.hcl"), content)
		}
		return dir, filepath.Join(dir, "repo")
	}
	exec := func() *commandtest.FakeTF {
		return &commandtest.FakeTF{ZH: func(_, _, _ string) []string { return []string{"zh:a"} }}
	}

	t.Run("text", func(t *testing.T) {
		t.Parallel()
		dir, repo := setup(t)
		allowlistFile := filepath.Join(dir, "allowlist.yaml")
		_, stderr, err := runCommand(t, &testEnv{executor: exec()},
			"migrate", "--allowlist-file", allowlistFile, "--lock-file", filepath.Join(dir, "lock.yaml"), "--platform", "linux_amd64", repo)
		if exitCode(err) != 1 {
			t.Fatalf("unexpected error: %v", err)
		}
		a := filepath.Join(repo, "a")
		b := filepath.Join(repo, "b")
		c := filepath.Join(repo, "c")
		for _, s := range []string{
			"ERROR " + filepath.Join(a, ".terraform.lock.hcl") + ":\n- registry.terraform.io/hashicorp/null 3.2.3: h1: hashes of the platforms which aren't in platforms: darwin_amd64\n",
			"ERROR " + filepath.Join(b, ".terraform.lock.hcl") + ":\n- registry.terraform.io/hashicorp/null 3.2.3: zh: hashes aren't in the registry: zh:replaced.",
			"ERROR " + filepath.Join(c, ".terraform.lock.hcl") + ":\n- registry.terraform.io/hashicorp/null 3.2.3: no h1: hash\n",
			"ERROR missing platforms: darwin_amd64 (" + a + ")\nTo fix them, either:\n- add the platforms to platforms in " + allowlistFile + " and run tfpal migrate again without --platform",
			"ERROR recreate .terraform.lock.hcl of the directories by tfpal lock with the central tf-provider-allowlist-lock.yaml after merging " + allowlistFile + " in the central repository: " + c + "\n",
		} {
			if !strings.Contains(stderr, s) {
				t.Errorf("stderr doesn't contain %q:\n%s", s, stderr)
			}
		}
		if strings.Contains(stderr, filepath.Join(repo, "d")) {
			t.Errorf("a directory without issues is output:\n%s", stderr)
		}
	})

	t.Run("json", func(t *testing.T) {
		t.Parallel()
		dir, repo := setup(t)
		writeFile(t, filepath.Join(dir, "allowlist.yaml"), "platforms: [linux_amd64]\nproviders: []\n")
		stdout, _, err := runCommand(t, &testEnv{executor: exec(), envs: map[string]string{"TFPAL_ALLOWLIST_FILE": filepath.Join(dir, "allowlist.yaml")}},
			"migrate", "--output", "json", "--lock-file", filepath.Join(dir, "lock.yaml"), repo)
		if exitCode(err) != 1 {
			t.Fatalf("unexpected error: %v", err)
		}
		got := map[string]any{}
		if err := json.Unmarshal([]byte(stdout), &got); err != nil {
			t.Fatal(err)
		}
		if got["updated"] != true || cmp.Diff([]any{"darwin_amd64"}, got["missing_platforms"]) != "" || cmp.Diff([]any{}, got["errors"]) != "" {
			t.Fatalf("unexpected result: %s", stdout)
		}
		dirs, _ := got["directories"].([]any)
		if len(dirs) != 4 {
			t.Fatalf("unexpected directories: %s", stdout)
		}
		for _, d := range dirs {
			m, _ := d.(map[string]any)
			if m["dir"] != filepath.Join(repo, "a") {
				continue
			}
			want := []any{map[string]any{
				"type": "missing_platform", "provider": "registry.terraform.io/hashicorp/null", "version": "3.2.3",
				"hashes": []any{"h1:3.2.3-darwin_amd64"}, "platforms": []any{"darwin_amd64"},
			}}
			if diff := cmp.Diff(want, m["issues"]); diff != "" {
				t.Fatal(diff)
			}
		}
	})

	t.Run("exits with 3 if the allowlist file is created without issues", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, ".terraform.lock.hcl"), lockHCL("h1:3.2.3-linux_amd64", "zh:a"))
		_, _, err := runCommand(t, &testEnv{executor: exec()},
			"migrate", "--allowlist-file", filepath.Join(dir, "allowlist.yaml"), "--lock-file", filepath.Join(dir, "lock.yaml"), "--platform", "linux_amd64", dir)
		if exitCode(err) != ExitCodeUpdated {
			t.Fatalf("unexpected error: %v", err)
		}
		_, _, err = runCommand(t, &testEnv{executor: exec()},
			"migrate", "--allowlist-file", filepath.Join(dir, "allowlist.yaml"), "--lock-file", filepath.Join(dir, "lock.yaml"), dir)
		if err != nil {
			t.Fatal(err)
		}
	})
}
