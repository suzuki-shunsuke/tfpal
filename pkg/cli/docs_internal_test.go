package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/suzuki-shunsuke/cobra-util/cobrautil"
	"github.com/suzuki-shunsuke/go-error-with-exit-code/ecerror"
	"github.com/suzuki-shunsuke/slog-error/slogerr"
	"github.com/suzuki-shunsuke/slog-util/slogutil"
)

const hintText = "tfpal docs list"

func TestDocs(t *testing.T) { //nolint:cyclop
	t.Parallel()
	t.Run("lists the embedded documents", func(t *testing.T) {
		t.Parallel()
		stdout, _, err := runCommand(t, &testEnv{}, "docs", "list")
		if err != nil {
			t.Fatal(err)
		}
		result := struct {
			Results []struct {
				Name string `json:"name"`
			} `json:"results"`
		}{}
		if err := json.Unmarshal([]byte(stdout), &result); err != nil {
			t.Fatal(err)
		}
		found := false
		for _, r := range result.Results {
			if r.Name == "lock" {
				found = true
			}
		}
		if !found {
			t.Fatalf("lock isn't listed: %s", stdout)
		}
	})

	t.Run("shows a document", func(t *testing.T) {
		t.Parallel()
		stdout, _, err := runCommand(t, &testEnv{}, "docs", "show", "lock")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(stdout, "---\ndescription:") || !strings.Contains(stdout, "# tfpal lock") {
			t.Fatalf("unexpected output: %s", stdout)
		}
	})

	t.Run("fails on an unknown document with the available names", func(t *testing.T) {
		t.Parallel()
		_, _, err := runCommand(t, &testEnv{}, "docs", "show", "foo")
		if exitCode(err) != 1 || !strings.Contains(err.Error(), "Available documents:") {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("the help points at the docs command", func(t *testing.T) {
		t.Parallel()
		stdout, _, err := runCommand(t, &testEnv{}, "--help")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(stdout, "Note for coding agents: run `tfpal docs list`") {
			t.Fatalf("unexpected help: %s", stdout)
		}
	})
}

func TestHintDocs(t *testing.T) { //nolint:funlen,gocognit,cyclop
	t.Parallel()
	t.Run("logs the hint with the version", func(t *testing.T) {
		t.Parallel()
		for _, arg := range []string{"version", "-v", "--version"} {
			stdout, stderr, err := runCommand(t, &testEnv{}, arg)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(stdout, "test") || strings.Contains(stdout, hintText) {
				t.Fatalf("%s: unexpected stdout: %q", arg, stdout)
			}
			if !strings.Contains(stderr, hintText) {
				t.Fatalf("%s: no hint: %q", arg, stderr)
			}
		}
	})

	t.Run("the version doesn't log the hint with TFPAL_LOG_LEVEL=warn", func(t *testing.T) {
		t.Parallel()
		_, stderr, err := runCommand(t, &testEnv{envs: map[string]string{"TFPAL_LOG_LEVEL": "warn"}}, "version")
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(stderr, hintText) {
			t.Fatalf("unexpected hint: %q", stderr)
		}
	})

	t.Run("logs the hint once after the errors", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		lockYAML := filepath.Join(dir, "central.yaml")
		writeFile(t, lockYAML, centralLock)
		// Lock files which can't be parsed make both directories fail.
		for _, d := range []string{"a", "b"} {
			if err := os.Mkdir(filepath.Join(dir, d), 0o700); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(dir, d, ".terraform.lock.hcl"), "provider {")
		}
		_, stderr, err := runCommand(t, &testEnv{}, "lock", "--check", lockYAML, filepath.Join(dir, "a"), filepath.Join(dir, "b"))
		if exitCode(err) != 1 {
			t.Fatalf("unexpected error: %v", err)
		}
		if strings.Count(stderr, hintText) != 1 || strings.Index(stderr, "ERROR") > strings.Index(stderr, hintText) {
			t.Fatalf("unexpected stderr: %q", stderr)
		}
	})

	t.Run("generate and migrate log the hint on errors", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		for _, args := range [][]string{
			{"generate", "--allowlist-file", filepath.Join(dir, "not-found.yaml"), "--lock-file", filepath.Join(dir, "lock.yaml")},
			// --platform is required to create the allowlist file
			{"migrate", "--allowlist-file", filepath.Join(dir, "not-found.yaml"), "--lock-file", filepath.Join(dir, "lock.yaml"), dir},
		} {
			_, stderr, err := runCommand(t, &testEnv{}, args...)
			if exitCode(err) != 1 {
				t.Fatalf("%v: unexpected error: %v", args, err)
			}
			if strings.Count(stderr, hintText) != 1 {
				t.Fatalf("%v: unexpected stderr: %q", args, stderr)
			}
		}
	})

	t.Run("doesn't change the JSON output", func(t *testing.T) {
		t.Parallel()
		stdout, stderr, err := runCommand(t, &testEnv{}, "lock", "--output", "json")
		if exitCode(err) != 1 {
			t.Fatalf("unexpected error: %v", err)
		}
		if strings.Contains(stdout, hintText) || !strings.Contains(stderr, hintText) {
			t.Fatalf("unexpected output: %q %q", stdout, stderr)
		}
		result := &lockResult{}
		if err := json.Unmarshal([]byte(stdout), result); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("an input error doesn't log the hint with --log-level warn", func(t *testing.T) {
		t.Parallel()
		for _, args := range [][]string{
			{"lock", "--log-level", "warn"},
			{"generate", "--log-level", "warn", "foo"},
			{"migrate", "--log-level", "warn", "--terraform-command", "terragrunt"},
		} {
			_, stderr, err := runCommand(t, &testEnv{}, args...)
			if exitCode(err) != 1 {
				t.Fatalf("%v: unexpected error: %v", args, err)
			}
			if !strings.Contains(stderr, "ERROR") || strings.Contains(stderr, hintText) {
				t.Fatalf("%v: unexpected stderr: %q", args, stderr)
			}
		}
	})

	t.Run("doesn't log the hint without errors", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		lockYAML := filepath.Join(dir, "central.yaml")
		writeFile(t, lockYAML, centralLock)
		// 3: updated
		_, stderr, err := runCommand(t, &testEnv{}, "lock", lockYAML, dir)
		if exitCode(err) != ExitCodeUpdated || strings.Contains(stderr, hintText) {
			t.Fatalf("unexpected result: %v %q", err, stderr)
		}
		// 0: up to date
		_, stderr, err = runCommand(t, &testEnv{}, "lock", lockYAML, dir)
		if err != nil || strings.Contains(stderr, hintText) {
			t.Fatalf("unexpected result: %v %q", err, stderr)
		}
	})
}

func TestWithHelp(t *testing.T) { //nolint:funlen,cyclop
	t.Parallel()
	t.Run("Run adds the help to an error", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		stderr, err := os.Create(filepath.Join(dir, "stderr"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { stderr.Close() })
		env := &cobrautil.Env{
			Program: "tfpal",
			Version: "test",
			Stdin:   stderr,
			Stdout:  stderr,
			Stderr:  stderr,
			Getenv:  func(string) string { return "" },
			Args:    []string{"tfpal", "--foo"},
		}
		logger := slogutil.New(&slogutil.InputNew{Name: "tfpal", Version: "test", Out: stderr})
		err = Run(t.Context(), logger, env)
		if exitCode(err) != 1 {
			t.Fatalf("unexpected error: %v", err)
		}
		if log := logError(err); !strings.Contains(log, "unknown flag: --foo") || !strings.Contains(log, hintText) {
			t.Fatalf("no help: %s", log)
		}
	})

	t.Run("nil", func(t *testing.T) {
		t.Parallel()
		if err := withHelp(nil); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("adds the help to an error", func(t *testing.T) {
		t.Parallel()
		err := withHelp(errors.New("unknown flag: --foo"))
		if exitCode(err) != 1 {
			t.Fatalf("unexpected exit code: %d", exitCode(err))
		}
		if log := logError(err); !strings.Contains(log, "help=") || !strings.Contains(log, hintText) {
			t.Fatalf("no help: %s", log)
		}
	})

	t.Run("keeps the exit code", func(t *testing.T) {
		t.Parallel()
		err := withHelp(ecerror.Wrap(errors.New("foo"), 3))
		if exitCode(err) != 3 {
			t.Fatalf("unexpected exit code: %d", exitCode(err))
		}
		if log := logError(err); !strings.Contains(log, "help=") {
			t.Fatalf("no help: %s", log)
		}
	})

	t.Run("returns a silent error as it is", func(t *testing.T) {
		t.Parallel()
		err := ecerror.Wrap(cobrautil.ErrSilent, ExitCodeUpdated)
		if got := withHelp(err); got != err { //nolint:errorlint
			t.Fatalf("the error is changed: %v", got)
		}
	})
}

// logError logs err as cobrautil.Main does, which is where the attributes appear.
func logError(err error) string {
	buf := &bytes.Buffer{}
	slogerr.WithError(slog.New(slog.NewTextHandler(buf, nil)), err).Error("tfpal failed")
	return buf.String()
}
