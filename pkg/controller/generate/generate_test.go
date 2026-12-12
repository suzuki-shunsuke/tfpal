package generate_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/suzuki-shunsuke/tfpal/pkg/command"
	"github.com/suzuki-shunsuke/tfpal/pkg/controller/generate"
)

// fakeExecutor simulates `providers lock` and `providers mirror` in the directory given by -chdir.
type fakeExecutor struct {
	t *testing.T
	// zh returns the zh: hashes written by `providers lock`.
	zh func(platform string) []string
	// allH1 writes the h1: hashes of all platforms as OpenTofu does.
	allH1 bool
	// fail makes `providers lock` fail for the platform.
	fail  string
	calls []string
}

func (f *fakeExecutor) Exec(_ context.Context, _ string, param *command.Param) (*command.Result, error) { //nolint:cyclop,funlen
	var dir, platform, sub string
	for _, a := range param.Args {
		switch {
		case strings.HasPrefix(a, "-chdir="):
			dir = strings.TrimPrefix(a, "-chdir=")
		case strings.HasPrefix(a, "-platform="):
			platform = strings.TrimPrefix(a, "-platform=")
		case a == "lock" || a == "mirror":
			sub = a
		}
	}
	mainTF, err := os.ReadFile(filepath.Join(dir, "main.tf"))
	if err != nil {
		return nil, err //nolint:wrapcheck
	}
	var provider, version string
	for line := range strings.SplitSeq(string(mainTF), "\n") {
		line = strings.TrimSpace(line)
		if v, ok := strings.CutPrefix(line, "source  = "); ok {
			provider = strings.Trim(v, `"`)
		}
		if v, ok := strings.CutPrefix(line, "version = "); ok {
			version = strings.Trim(v, `"`)
		}
	}
	f.calls = append(f.calls, fmt.Sprintf("%s %s %s %s", sub, provider, version, platform))
	if platform == f.fail {
		return &command.Result{ExitCode: 1, Stderr: "not available"}, nil
	}
	h1 := fmt.Sprintf("h1:%s-%s", version, platform)
	if sub == "mirror" {
		mirrorDir := param.Args[len(param.Args)-1]
		p := filepath.Join(mirrorDir, filepath.FromSlash(provider))
		if err := os.MkdirAll(p, 0o755); err != nil {
			return nil, err //nolint:wrapcheck
		}
		index := fmt.Sprintf(`{"archives":{%q:{"hashes":[%q,"zh:x"]}}}`, platform, h1)
		if err := os.WriteFile(filepath.Join(p, version+".json"), []byte(index), 0o600); err != nil {
			return nil, err //nolint:wrapcheck
		}
		return &command.Result{}, nil
	}
	hashes := make([]string, 0, 4)
	hashes = append(hashes, h1)
	if f.allH1 {
		hashes = []string{
			fmt.Sprintf("h1:%s-darwin_arm64", version),
			fmt.Sprintf("h1:%s-linux_amd64", version),
			fmt.Sprintf("h1:%s-windows_amd64", version),
		}
	}
	hashes = append(hashes, f.zh(platform)...)
	lines := make([]string, len(hashes))
	for i, h := range hashes {
		lines[i] = fmt.Sprintf("    %q,", h)
	}
	content := fmt.Sprintf("provider %q {\n  version = %q\n  hashes = [\n%s\n  ]\n}\n", provider, version, strings.Join(lines, "\n"))
	if err := os.WriteFile(filepath.Join(dir, ".terraform.lock.hcl"), []byte(content), 0o600); err != nil {
		return nil, err //nolint:wrapcheck
	}
	return &command.Result{}, nil
}

func sameZH(string) []string {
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
		exec := &fakeExecutor{t: t, zh: sameZH}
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
		exec := &fakeExecutor{t: t, zh: sameZH}
		result := newController(t, exec).Run(t.Context(), param)
		if result.Updated || len(result.Errors) != 0 || len(exec.calls) != 0 {
			t.Fatalf("unexpected result: %+v %v", result, exec.calls)
		}
	})

	t.Run("gets only the hashes of new platforms and removes the old platforms", func(t *testing.T) {
		t.Parallel()
		allowlist := strings.Replace(allowlistFile, "darwin_arm64", "windows_amd64", 1)
		param := setup(t, allowlist, new(expectedLock))
		exec := &fakeExecutor{t: t, zh: func(string) []string { return []string{"zh:a", "zh:b", "zh:c"} }}
		result := newController(t, exec).Run(t.Context(), param)
		if !result.Updated || len(result.Errors) != 0 {
			t.Fatalf("unexpected result: %+v", result)
		}
		if diff := cmp.Diff([]string{"lock registry.terraform.io/hashicorp/null 3.2.3 windows_amd64"}, exec.calls); diff != "" {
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
		exec := &fakeExecutor{t: t, zh: sameZH, allH1: true}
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
		exec := &fakeExecutor{t: t, zh: func(p string) []string { return []string{"zh:" + p} }}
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
		exec := &fakeExecutor{t: t, zh: func(string) []string { return []string{"zh:a"} }}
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
		exec := &fakeExecutor{t: t, zh: sameZH, fail: "darwin_arm64"}
		result := newController(t, exec).Run(t.Context(), param)
		if len(result.Errors) != 1 || !strings.Contains(result.Errors[0], "The version may not be available for the platform:\nnot available") {
			t.Fatalf("unexpected result: %+v", result)
		}
	})

	t.Run("fails if the allowlist file is invalid", func(t *testing.T) {
		t.Parallel()
		param := setup(t, "platforms: []\nproviders: []\n", nil)
		result := newController(t, &fakeExecutor{t: t}).Run(t.Context(), param)
		if len(result.Errors) != 1 || !strings.Contains(result.Errors[0], "is invalid") {
			t.Fatalf("unexpected result: %+v", result)
		}
	})
}
