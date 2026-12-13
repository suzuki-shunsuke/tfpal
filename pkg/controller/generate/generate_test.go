package generate_test

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/suzuki-shunsuke/tfpal/pkg/command"
	"github.com/suzuki-shunsuke/tfpal/pkg/command/commandtest"
	"github.com/suzuki-shunsuke/tfpal/pkg/controller/generate"
)

func sameZH(_, _, _ string) []string {
	return []string{"zh:b", "zh:a"}
}

const allowlistFile = `platforms: [linux_amd64, darwin_arm64]
providers:
  - provider: registry.terraform.io/hashicorp/null
    versions: ["3.2.3"]
`

const expectedLock = `# This file is generated. Don't edit it.
platforms:
  - "darwin_arm64"
  - "linux_amd64"
providers:
  - provider: "registry.terraform.io/hashicorp/null"
    versions:
      - version: "3.2.3"
        zh:
          - "zh:a"
          - "zh:b"
        h1:
          darwin_arm64: "h1:3.2.3-darwin_arm64"
          linux_amd64: "h1:3.2.3-linux_amd64"
`

func setup(t *testing.T, allowlist string, lock *string) *generate.Param {
	t.Helper()
	dir := t.TempDir()
	param := &generate.Param{
		AllowlistFile: filepath.Join(dir, "tf-provider-allowlist.yaml"),
		LockFile:      filepath.Join(dir, "tf-provider-allowlist-lock.yaml"),
		TFCommand:     "terraform",
	}
	if err := os.WriteFile(param.AllowlistFile, []byte(allowlist), 0o600); err != nil {
		t.Fatal(err)
	}
	if lock != nil {
		if err := os.WriteFile(param.LockFile, []byte(*lock), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return param
}

func newController(t *testing.T, exec command.Executor) *generate.Controller {
	t.Helper()
	return &generate.Controller{
		Executor: exec,
		Logger:   slog.New(slog.DiscardHandler),
		TempDir:  t.TempDir(),
	}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRun(t *testing.T) { //nolint:funlen,gocognit,cyclop
	t.Parallel()
	t.Run("creates the lock file", func(t *testing.T) {
		t.Parallel()
		param := setup(t, allowlistFile, nil)
		exec := &commandtest.FakeTF{ZH: sameZH}
		ctrl := newController(t, exec)
		result := ctrl.Run(t.Context(), param)
		if diff := cmp.Diff(&generate.Result{Updated: true, Errors: []string{}}, result); diff != "" {
			t.Fatal(diff)
		}
		if diff := cmp.Diff(expectedLock, readFile(t, param.LockFile)); diff != "" {
			t.Fatal(diff)
		}
		entries, err := os.ReadDir(ctrl.TempDir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("temporary directories must be removed: %v", entries)
		}
	})

	t.Run("doesn't run terraform if the lock file is up to date", func(t *testing.T) {
		t.Parallel()
		param := setup(t, allowlistFile, new(expectedLock))
		exec := &commandtest.FakeTF{ZH: sameZH}
		result := newController(t, exec).Run(t.Context(), param)
		if result.Updated || len(result.Errors) != 0 || len(exec.Calls) != 0 {
			t.Fatalf("unexpected result: %+v %v", result, exec.Calls)
		}
	})

	t.Run("gets only the hashes of new platforms and removes the old platforms", func(t *testing.T) {
		t.Parallel()
		allowlist := strings.Replace(allowlistFile, "darwin_arm64", "windows_amd64", 1)
		param := setup(t, allowlist, new(expectedLock))
		exec := &commandtest.FakeTF{ZH: func(_, _, _ string) []string { return []string{"zh:a", "zh:b", "zh:c"} }}
		result := newController(t, exec).Run(t.Context(), param)
		if !result.Updated || len(result.Errors) != 0 {
			t.Fatalf("unexpected result: %+v", result)
		}
		if diff := cmp.Diff([]string{"lock registry.terraform.io/hashicorp/null 3.2.3 windows_amd64"}, exec.Calls); diff != "" {
			t.Fatal(diff)
		}
		got := readFile(t, param.LockFile)
		for _, s := range []string{`linux_amd64: "h1:3.2.3-linux_amd64"`, `windows_amd64: "h1:3.2.3-windows_amd64"`, `- "zh:c"`} {
			if !strings.Contains(got, s) {
				t.Errorf("the lock file must contain %s:\n%s", s, got)
			}
		}
		if strings.Contains(got, "darwin_arm64") {
			t.Errorf("the old platform must be removed:\n%s", got)
		}
	})

	t.Run("gets the h1: hash of the platform by providers mirror if providers lock writes the hashes of all platforms", func(t *testing.T) {
		t.Parallel()
		param := setup(t, allowlistFile, nil)
		param.TFCommand = "tofu"
		exec := &commandtest.FakeTF{ZH: sameZH, AllH1: []string{"darwin_arm64", "linux_amd64", "windows_amd64"}}
		result := newController(t, exec).Run(t.Context(), param)
		if !result.Updated || len(result.Errors) != 0 {
			t.Fatalf("unexpected result: %+v", result)
		}
		if diff := cmp.Diff(expectedLock, readFile(t, param.LockFile)); diff != "" {
			t.Fatal(diff)
		}
	})

	t.Run("fails if zh: hashes differ between platforms", func(t *testing.T) {
		t.Parallel()
		param := setup(t, allowlistFile, nil)
		exec := &commandtest.FakeTF{ZH: func(_, _, p string) []string { return []string{"zh:" + p} }}
		result := newController(t, exec).Run(t.Context(), param)
		if len(result.Errors) != 1 || !strings.Contains(result.Errors[0], "differ between platforms") {
			t.Fatalf("unexpected result: %+v", result)
		}
		if _, err := os.Stat(param.LockFile); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("the lock file must not be written")
		}
	})

	t.Run("fails if an existing zh: hash isn't in the registry anymore", func(t *testing.T) {
		t.Parallel()
		allowlist := strings.Replace(allowlistFile, "darwin_arm64", "windows_amd64", 1)
		param := setup(t, allowlist, new(expectedLock))
		exec := &commandtest.FakeTF{ZH: func(_, _, _ string) []string { return []string{"zh:a"} }}
		result := newController(t, exec).Run(t.Context(), param)
		if len(result.Errors) != 1 || !strings.Contains(result.Errors[0], "aren't in the registry anymore: zh:b") {
			t.Fatalf("unexpected result: %+v", result)
		}
		if readFile(t, param.LockFile) != expectedLock {
			t.Fatal("the lock file must not be changed")
		}
	})

	t.Run("fails if providers lock fails", func(t *testing.T) {
		t.Parallel()
		param := setup(t, allowlistFile, nil)
		exec := &commandtest.FakeTF{ZH: sameZH, Fail: func(_, _, p string) bool { return p == "darwin_arm64" }}
		result := newController(t, exec).Run(t.Context(), param)
		if len(result.Errors) != 1 || !strings.Contains(result.Errors[0], "The version may not be available for the platform:\nnot available") {
			t.Fatalf("unexpected result: %+v", result)
		}
	})

	t.Run("fails if the allowlist file is invalid", func(t *testing.T) {
		t.Parallel()
		param := setup(t, "platforms: []\nproviders: []\n", nil)
		result := newController(t, &commandtest.FakeTF{}).Run(t.Context(), param)
		if len(result.Errors) != 1 || !strings.Contains(result.Errors[0], "is invalid") {
			t.Fatalf("unexpected result: %+v", result)
		}
	})
}
