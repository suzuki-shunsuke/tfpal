package migrate_test

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/suzuki-shunsuke/tfpal/pkg/command/commandtest"
	"github.com/suzuki-shunsuke/tfpal/pkg/controller/migrate"
)

const (
	null   = "registry.terraform.io/hashicorp/null"
	github = "registry.terraform.io/integrations/github"
)

func sameZH(_, _, _ string) []string {
	return []string{"zh:a", "zh:b"}
}

func lockHCL(blocks ...string) string {
	return "# This file is maintained automatically by \"terraform init\".\n" + strings.Join(blocks, "")
}

func block(provider, version string, hashes ...string) string {
	lines := make([]string, len(hashes))
	for i, h := range hashes {
		lines[i] = fmt.Sprintf("    %q,", h)
	}
	return fmt.Sprintf("\nprovider %q {\n  version = %q\n  hashes = [\n%s\n  ]\n}\n", provider, version, strings.Join(lines, "\n"))
}

func writeFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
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

// makeUnreadable makes the directory unreadable and restores the permission at the end of the test.
// The test is skipped if the directory can't be made unreadable.
func makeUnreadable(t *testing.T, dir string) {
	t.Helper()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("the directory can't be made unreadable")
	}
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Error(err)
		}
	})
}

type env struct {
	root  string
	param *migrate.Param
}

func setup(t *testing.T, locks map[string]string) *env {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "repo"), 0o755); err != nil {
		t.Fatal(err)
	}
	for dir, content := range locks {
		writeFile(t, filepath.Join(root, "repo", dir, ".terraform.lock.hcl"), content)
	}
	return &env{
		root: root,
		param: &migrate.Param{
			AllowlistFile: filepath.Join(root, "tf-provider-allowlist.yaml"),
			LockFile:      filepath.Join(root, "tf-provider-allowlist-lock.yaml"),
			Platforms:     []string{"linux_amd64"},
			TFCommand:     "terraform",
			Dirs:          []string{filepath.Join(root, "repo")},
		},
	}
}

func run(t *testing.T, ctx context.Context, exec *commandtest.FakeTF, param *migrate.Param) *migrate.Result { //nolint:revive
	t.Helper()
	ctrl := &migrate.Controller{Executor: exec, Logger: slog.New(slog.DiscardHandler), TempDir: t.TempDir()}
	return ctrl.Run(ctx, param)
}

// issues returns "<dir> <type> <provider> <version> <hashes> <platforms>" of the result.
func issues(e *env, result *migrate.Result) []string {
	var list []string
	for _, d := range result.Directories {
		dir, _ := filepath.Rel(filepath.Join(e.root, "repo"), d.Dir)
		for _, i := range d.Issues {
			list = append(list, fmt.Sprintf("%s %s %s %s %v %v", dir, i.Type, i.Provider, i.Version, i.Hashes, i.Platforms))
		}
		for _, err := range d.Errors {
			list = append(list, dir+" error "+err)
		}
	}
	return list
}

func TestRun(t *testing.T) { //nolint:funlen,maintidx,gocognit,cyclop,gocyclo
	t.Parallel()
	t.Run("creates the allowlist file and identifies missing platforms", func(t *testing.T) {
		t.Parallel()
		e := setup(t, map[string]string{
			"a": lockHCL(block(null, "3.2.3", "h1:3.2.3-linux_amd64", "h1:3.2.3-darwin_amd64", "zh:a", "zh:b")),
			"b": lockHCL(block(null, "3.2.3", "h1:3.2.3-linux_amd64", "h1:3.2.3-linux_arm64", "zh:a")),
			"c": lockHCL(block(github, "6.13.0", "h1:6.13.0-linux_amd64", "zh:a")),
			// skipped
			"c/.terraform/x": lockHCL(block(null, "9.9.9", "h1:x")),
			// a copy made by Terragrunt
			"c/.terragrunt-cache/x/y": lockHCL(block(null, "9.9.8", "h1:y")),
		})
		exec := &commandtest.FakeTF{ZH: sameZH}
		result := run(t, t.Context(), exec, e.param)
		if diff := cmp.Diff([]string{
			"a missing_platform " + null + " 3.2.3 [h1:3.2.3-darwin_amd64] [darwin_amd64]",
			"b missing_platform " + null + " 3.2.3 [h1:3.2.3-linux_arm64] [linux_arm64]",
		}, issues(e, result)); diff != "" {
			t.Fatal(diff)
		}
		if !result.Updated || len(result.Errors) != 0 || !result.HasError() {
			t.Fatalf("unexpected result: %+v", result)
		}
		if diff := cmp.Diff([]string{"darwin_amd64", "linux_arm64"}, result.MissingPlatforms); diff != "" {
			t.Fatal(diff)
		}
		if diff := cmp.Diff(`platforms:
  - linux_amd64
providers:
  - provider: registry.terraform.io/hashicorp/null
    versions:
      - "3.2.3"
  - provider: registry.terraform.io/integrations/github
    versions:
      - "6.13.0"
`, readFile(t, e.param.AllowlistFile)); diff != "" {
			t.Fatal(diff)
		}
		if _, err := os.Stat(e.param.LockFile); err == nil {
			t.Fatal("the lock file must not be written")
		}
		// The unknown h1: hashes of all directories are identified, and the search stops when all are identified.
		if diff := cmp.Diff([]string{
			"lock " + null + " 3.2.3 linux_amd64",
			"lock " + github + " 6.13.0 linux_amd64",
			"lock " + null + " 3.2.3 darwin_arm64",
			"lock " + null + " 3.2.3 darwin_amd64",
			"lock " + null + " 3.2.3 windows_amd64",
			"lock " + null + " 3.2.3 linux_arm64",
		}, exec.Calls); diff != "" {
			t.Fatal(diff)
		}
	})

	t.Run("no issue and the allowlist file is up to date", func(t *testing.T) {
		t.Parallel()
		e := setup(t, map[string]string{
			"a": lockHCL(block(null, "3.2.3", "h1:3.2.3-linux_amd64", "zh:a")),
		})
		content := "platforms: [linux_amd64]\nproviders:\n  - provider: " + null + "\n    versions: [\"3.2.3\"]\n"
		writeFile(t, e.param.AllowlistFile, content)
		e.param.Platforms = nil
		result := run(t, t.Context(), &commandtest.FakeTF{ZH: sameZH}, e.param)
		if result.Updated || result.HasError() {
			t.Fatalf("unexpected result: %+v %v", result, issues(e, result))
		}
		if readFile(t, e.param.AllowlistFile) != content {
			t.Fatal("the allowlist file must not be changed")
		}
		if len(result.Directories) != 1 || result.Directories[0].Issues == nil {
			t.Fatalf("unexpected directories: %+v", result.Directories)
		}
	})

	t.Run("--platform with an existing allowlist file", func(t *testing.T) {
		t.Parallel()
		e := setup(t, map[string]string{"a": lockHCL(block(null, "3.2.3", "h1:3.2.3-linux_amd64"))})
		writeFile(t, e.param.AllowlistFile, "platforms: [linux_amd64]\nproviders: []\n")
		result := run(t, t.Context(), &commandtest.FakeTF{ZH: sameZH}, e.param)
		if len(result.Errors) != 1 || !strings.Contains(result.Errors[0], "--platform can't be passed") || result.Updated {
			t.Fatalf("unexpected result: %+v", result)
		}
	})

	t.Run("no allowlist file and no --platform", func(t *testing.T) {
		t.Parallel()
		e := setup(t, map[string]string{"a": lockHCL(block(null, "3.2.3", "h1:3.2.3-linux_amd64"))})
		e.param.Platforms = nil
		result := run(t, t.Context(), &commandtest.FakeTF{ZH: sameZH}, e.param)
		if len(result.Errors) != 1 || !strings.Contains(result.Errors[0], "Pass --platform") {
			t.Fatalf("unexpected result: %+v", result)
		}
	})

	t.Run("no lock file", func(t *testing.T) {
		t.Parallel()
		e := setup(t, nil)
		result := run(t, t.Context(), &commandtest.FakeTF{ZH: sameZH}, e.param)
		if len(result.Errors) != 1 || !strings.Contains(result.Errors[0], "no .terraform.lock.hcl is found") {
			t.Fatalf("unexpected result: %+v", result)
		}
	})

	t.Run("an unreadable directory is an error and the search continues", func(t *testing.T) {
		t.Parallel()
		e := setup(t, map[string]string{
			"a":         lockHCL(block(null, "3.2.3", "h1:3.2.3-linux_amd64", "zh:a", "zh:b")),
			"secret/b":  lockHCL(block(github, "6.13.0", "h1:6.13.0-linux_amd64", "zh:a", "zh:b")),
			"secret2/c": lockHCL(block(github, "6.13.0", "h1:6.13.0-linux_amd64", "zh:a", "zh:b")),
		})
		secret := filepath.Join(e.root, "repo", "secret")
		secret2 := filepath.Join(e.root, "repo", "secret2")
		makeUnreadable(t, secret)
		makeUnreadable(t, secret2)
		result := run(t, t.Context(), &commandtest.FakeTF{ZH: sameZH}, e.param)
		if len(result.Errors) != 2 || !result.HasError() || !result.Updated {
			t.Fatalf("unexpected result: %+v", result)
		}
		for i, dir := range []string{secret, secret2} {
			prefix := "search .terraform.lock.hcl in " + e.param.Dirs[0] + ": "
			if !strings.HasPrefix(result.Errors[i], prefix) || !strings.Contains(result.Errors[i], dir) {
				t.Fatalf("unexpected error: %s", result.Errors[i])
			}
		}
		if len(result.Directories) != 1 || result.Directories[0].Dir != filepath.Join(e.root, "repo", "a") {
			t.Fatalf("unexpected directories: %+v", result.Directories)
		}
		if diff := cmp.Diff(`platforms:
  - linux_amd64
providers:
  - provider: registry.terraform.io/hashicorp/null
    versions:
      - "3.2.3"
`, readFile(t, e.param.AllowlistFile)); diff != "" {
			t.Fatal(diff)
		}
	})

	t.Run("a directory which doesn't exist is an error and the other directories are searched", func(t *testing.T) {
		t.Parallel()
		e := setup(t, map[string]string{"a": lockHCL(block(null, "3.2.3", "h1:3.2.3-linux_amd64", "zh:a", "zh:b"))})
		notFound := filepath.Join(e.root, "not-found")
		e.param.Dirs = []string{notFound, e.param.Dirs[0]}
		result := run(t, t.Context(), &commandtest.FakeTF{ZH: sameZH}, e.param)
		if len(result.Errors) != 1 || !strings.HasPrefix(result.Errors[0], "search .terraform.lock.hcl in "+notFound+": ") {
			t.Fatalf("unexpected result: %+v", result)
		}
		if len(result.Directories) != 1 || !result.Updated {
			t.Fatalf("unexpected result: %+v", result)
		}
	})

	t.Run("the same error of the same directory is reported once", func(t *testing.T) {
		t.Parallel()
		e := setup(t, map[string]string{
			"a":        lockHCL(block(null, "3.2.3", "h1:3.2.3-linux_amd64", "zh:a", "zh:b")),
			"secret/b": lockHCL(block(null, "3.2.3", "h1:3.2.3-linux_amd64", "zh:a", "zh:b")),
		})
		makeUnreadable(t, filepath.Join(e.root, "repo", "secret"))
		e.param.Dirs = []string{e.param.Dirs[0], e.param.Dirs[0]}
		result := run(t, t.Context(), &commandtest.FakeTF{ZH: sameZH}, e.param)
		if len(result.Errors) != 1 || len(result.Directories) != 1 {
			t.Fatalf("unexpected result: %+v", result)
		}
	})

	t.Run("overlapping directories report the error of each directory", func(t *testing.T) {
		t.Parallel()
		e := setup(t, map[string]string{
			"a":     lockHCL(block(null, "3.2.3", "h1:3.2.3-linux_amd64", "zh:a", "zh:b")),
			"x/y/b": lockHCL(block(null, "3.2.3", "h1:3.2.3-linux_amd64", "zh:a", "zh:b")),
		})
		x := filepath.Join(e.root, "repo", "x")
		makeUnreadable(t, filepath.Join(x, "y"))
		e.param.Dirs = []string{e.param.Dirs[0], x}
		result := run(t, t.Context(), &commandtest.FakeTF{ZH: sameZH}, e.param)
		if len(result.Errors) != 2 ||
			!strings.HasPrefix(result.Errors[0], "search .terraform.lock.hcl in "+e.param.Dirs[0]+": ") ||
			!strings.HasPrefix(result.Errors[1], "search .terraform.lock.hcl in "+x+": ") {
			t.Fatalf("unexpected result: %+v", result)
		}
	})

	t.Run("an unreadable directory argument", func(t *testing.T) {
		t.Parallel()
		e := setup(t, map[string]string{
			"a":        lockHCL(block(null, "3.2.3", "h1:3.2.3-linux_amd64", "zh:a", "zh:b")),
			"secret/b": lockHCL(block(null, "3.2.3", "h1:3.2.3-linux_amd64", "zh:a", "zh:b")),
		})
		secret := filepath.Join(e.root, "repo", "secret")
		makeUnreadable(t, secret)
		e.param.Dirs = []string{secret, filepath.Join(e.root, "repo", "a")}
		result := run(t, t.Context(), &commandtest.FakeTF{ZH: sameZH}, e.param)
		if len(result.Errors) != 1 || !strings.HasPrefix(result.Errors[0], "search .terraform.lock.hcl in "+secret+": ") {
			t.Fatalf("unexpected result: %+v", result)
		}
		if len(result.Directories) != 1 || !result.Updated {
			t.Fatalf("unexpected result: %+v", result)
		}
	})

	t.Run("only unreadable directories", func(t *testing.T) {
		t.Parallel()
		e := setup(t, map[string]string{"secret/b": lockHCL(block(null, "3.2.3", "h1:3.2.3-linux_amd64"))})
		secret := filepath.Join(e.root, "repo", "secret")
		makeUnreadable(t, secret)
		result := run(t, t.Context(), &commandtest.FakeTF{ZH: sameZH}, e.param)
		if len(result.Errors) != 2 || !strings.Contains(result.Errors[0], secret) ||
			result.Errors[1] != "no .terraform.lock.hcl is found in "+e.param.Dirs[0] || result.Updated {
			t.Fatalf("unexpected result: %+v", result)
		}
		if _, err := os.Stat(e.param.AllowlistFile); err == nil {
			t.Fatal("the allowlist file must not be created")
		}
	})

	t.Run("the allowlist file can't be updated", func(t *testing.T) {
		t.Parallel()
		e := setup(t, map[string]string{"a": lockHCL(block(null, "3.2.4", "h1:3.2.4-linux_amd64"))})
		content := "platforms: [linux_amd64]\nproviders:\n  - provider: " + null + "\n    versions: [\"3.2.3\"]\n"
		writeFile(t, e.param.AllowlistFile, content)
		e.param.Platforms = nil
		exec := &commandtest.FakeTF{ZH: sameZH}
		result := run(t, t.Context(), exec, e.param)
		if len(result.Errors) != 1 || !strings.Contains(result.Errors[0], "flow style") || result.Updated {
			t.Fatalf("unexpected result: %+v", result)
		}
		if len(result.Directories) != 1 || len(result.Directories[0].Issues) != 0 || len(exec.Calls) != 0 {
			t.Fatalf("unexpected result: %+v %v", result.Directories, exec.Calls)
		}
		if readFile(t, e.param.AllowlistFile) != content {
			t.Fatal("the allowlist file must not be changed")
		}
	})

	t.Run("mismatch, no h1, other hashes, and prerelease", func(t *testing.T) {
		t.Parallel()
		e := setup(t, map[string]string{
			"a": lockHCL(block(null, "3.2.3", "h1:3.2.3-linux_amd64", "h1:replaced", "zh:a", "zh:replaced")),
			"b": lockHCL(block(null, "3.2.3", "zh:a")),
			"c": lockHCL(block(null, "3.2.3", "h1:3.2.3-linux_amd64", "sha256:x")),
			"d": lockHCL(block(github, "6.13.0-beta1", "h1:x")),
		})
		exec := &commandtest.FakeTF{ZH: sameZH}
		result := run(t, t.Context(), exec, e.param)
		if diff := cmp.Diff([]string{
			"a mismatch " + null + " 3.2.3 [zh:replaced] []",
			"b no_h1 " + null + " 3.2.3 [] []",
			"c mismatch " + null + " 3.2.3 [sha256:x] []",
			"d error " + github + " 6.13.0-beta1 can't be added to the provider allowlist file because only versions like 1.2.3 are supported. Prerelease versions aren't supported",
		}, issues(e, result)); diff != "" {
			t.Fatal(diff)
		}
		// The h1: hashes of mismatched versions aren't identified.
		if len(exec.Calls) != 1 {
			t.Fatalf("unexpected calls: %v", exec.Calls)
		}
		msgs := result.Directories[0].Issues[0].Messages
		if len(msgs) != 1 || !strings.Contains(msgs[0], "zh: hashes aren't in the registry: zh:replaced") {
			t.Fatalf("unexpected messages: %v", msgs)
		}
	})

	t.Run("compares with the hashes kept in the lock file", func(t *testing.T) {
		t.Parallel()
		e := setup(t, map[string]string{
			"a": lockHCL(block(null, "3.2.3", "h1:3.2.3-linux_amd64", "zh:new")),
		})
		writeFile(t, e.param.AllowlistFile, "platforms: [linux_amd64]\nproviders:\n  - provider: "+null+"\n    versions:\n      - \"3.2.3\"\n")
		writeFile(t, e.param.LockFile, `platforms:
  - "linux_amd64"
providers:
  - provider: "`+null+`"
    versions:
      - version: "3.2.3"
        zh:
          - "zh:old"
        h1:
          linux_amd64: "h1:3.2.3-linux_amd64"
`)
		e.param.Platforms = nil
		exec := &commandtest.FakeTF{ZH: sameZH}
		result := run(t, t.Context(), exec, e.param)
		if diff := cmp.Diff([]string{"a mismatch " + null + " 3.2.3 [zh:new] []"}, issues(e, result)); diff != "" {
			t.Fatal(diff)
		}
		if len(exec.Calls) != 0 || result.Updated {
			t.Fatalf("unexpected result: %+v %v", result, exec.Calls)
		}
		msg := result.Directories[0].Issues[0].Messages[0]
		if !strings.Contains(msg, "zh: hashes aren't in the hashes of "+e.param.LockFile) {
			t.Fatal(msg)
		}
	})

	t.Run("unknown h1 with failed candidates", func(t *testing.T) {
		t.Parallel()
		e := setup(t, map[string]string{
			"a": lockHCL(block(null, "3.2.3", "h1:3.2.3-linux_amd64", "h1:3.2.3-darwin_amd64", "h1:unknown", "zh:a")),
		})
		exec := &commandtest.FakeTF{ZH: sameZH, Fail: func(_, _, p string) bool { return p == "linux_arm" }}
		result := run(t, t.Context(), exec, e.param)
		if diff := cmp.Diff([]string{
			"a missing_platform " + null + " 3.2.3 [h1:3.2.3-darwin_amd64] [darwin_amd64]",
			"a unknown_h1 " + null + " 3.2.3 [h1:unknown] [linux_arm]",
		}, issues(e, result)); diff != "" {
			t.Fatal(diff)
		}
		// All candidates except platforms are tried
		if len(exec.Calls) != len(migrate.CandidatePlatforms) {
			t.Fatalf("unexpected calls: %v", exec.Calls)
		}
	})

	t.Run("the hashes of a version can't be got", func(t *testing.T) {
		t.Parallel()
		e := setup(t, map[string]string{
			"a": lockHCL(block(null, "3.2.3", "h1:3.2.3-linux_amd64")),
			"b": lockHCL(block(github, "6.13.0", "h1:6.13.0-linux_amd64")),
		})
		exec := &commandtest.FakeTF{ZH: sameZH, Fail: func(p, _, _ string) bool { return p == null }}
		result := run(t, t.Context(), exec, e.param)
		if diff := cmp.Diff([]string{"a not_checked " + null + " 3.2.3 [] []"}, issues(e, result)); diff != "" {
			t.Fatal(diff)
		}
		if len(result.Errors) != 1 || !strings.HasPrefix(result.Errors[0], null+" 3.2.3: failed to get the hashes") {
			t.Fatalf("unexpected errors: %v", result.Errors)
		}
	})

	t.Run("zh: hashes of a candidate platform differ from the kept hashes", func(t *testing.T) {
		t.Parallel()
		e := setup(t, map[string]string{
			"a": lockHCL(block(null, "3.2.3", "h1:3.2.3-linux_amd64", "h1:3.2.3-darwin_amd64", "zh:old")),
		})
		writeFile(t, e.param.AllowlistFile, "platforms: [linux_amd64]\nproviders:\n  - provider: "+null+"\n    versions:\n      - \"3.2.3\"\n")
		writeFile(t, e.param.LockFile, `platforms:
  - "linux_amd64"
providers:
  - provider: "`+null+`"
    versions:
      - version: "3.2.3"
        zh:
          - "zh:old"
        h1:
          linux_amd64: "h1:3.2.3-linux_amd64"
`)
		e.param.Platforms = nil
		result := run(t, t.Context(), &commandtest.FakeTF{ZH: sameZH}, e.param)
		if diff := cmp.Diff([]string{"a not_checked " + null + " 3.2.3 [] []"}, issues(e, result)); diff != "" {
			t.Fatal(diff)
		}
		if len(result.Errors) != 1 || !strings.Contains(result.Errors[0], "Resolve it in the central repository") {
			t.Fatalf("unexpected errors: %v", result.Errors)
		}
	})

	t.Run("OpenTofu", func(t *testing.T) {
		t.Parallel()
		e := setup(t, map[string]string{
			"a": lockHCL(block(null, "3.2.3", "h1:3.2.3-linux_amd64", "h1:3.2.3-darwin_arm64", "h1:3.2.3-windows_amd64", "h1:unknown", "zh:a")),
		})
		e.param.TFCommand = "tofu"
		exec := &commandtest.FakeTF{ZH: sameZH, AllH1: []string{"linux_amd64", "darwin_arm64", "windows_amd64"}}
		result := run(t, t.Context(), exec, e.param)
		if diff := cmp.Diff([]string{
			"a other_platform " + null + " 3.2.3 [h1:3.2.3-darwin_arm64 h1:3.2.3-windows_amd64] []",
			"a unknown_h1 " + null + " 3.2.3 [h1:unknown] []",
		}, issues(e, result)); diff != "" {
			t.Fatal(diff)
		}
		// providers lock and mirror for linux_amd64 to generate the lock file, then providers lock once to get all h1: hashes.
		if diff := cmp.Diff([]string{
			"lock " + null + " 3.2.3 linux_amd64",
			"mirror " + null + " 3.2.3 linux_amd64",
			"lock " + null + " 3.2.3 linux_amd64",
		}, exec.Calls); diff != "" {
			t.Fatal(diff)
		}
		if len(result.MissingPlatforms) != 0 {
			t.Fatal(result.MissingPlatforms)
		}
	})

	t.Run("symbolic link to a lock file", func(t *testing.T) {
		t.Parallel()
		e := setup(t, map[string]string{
			"a": lockHCL(block(null, "3.2.3", "h1:3.2.3-linux_amd64", "h1:3.2.3-darwin_amd64")),
		})
		target := filepath.Join(e.root, "repo", "a", ".terraform.lock.hcl")
		if err := os.MkdirAll(filepath.Join(e.root, "repo", "b"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(e.root, "repo", "b", ".terraform.lock.hcl")); err != nil {
			t.Fatal(err)
		}
		result := run(t, t.Context(), &commandtest.FakeTF{ZH: sameZH}, e.param)
		if diff := cmp.Diff([]string{
			"a missing_platform " + null + " 3.2.3 [h1:3.2.3-darwin_amd64] [darwin_amd64]",
			"b missing_platform " + null + " 3.2.3 [h1:3.2.3-darwin_amd64] [darwin_amd64]",
		}, issues(e, result), cmpopts.SortSlices(func(a, b string) bool { return a < b })); diff != "" {
			t.Fatal(diff)
		}
	})

	t.Run("canceled", func(t *testing.T) {
		t.Parallel()
		e := setup(t, map[string]string{
			"a": lockHCL(block(null, "3.2.3", "h1:3.2.3-linux_amd64", "h1:3.2.3-darwin_amd64")),
		})
		ctx, cancel := context.WithCancel(t.Context())
		exec := &commandtest.FakeTF{ZH: sameZH, Err: func(_, _, p string) error {
			if p == "darwin_arm64" {
				cancel()
				return context.Canceled
			}
			return nil
		}}
		result := run(t, ctx, exec, e.param)
		if len(result.Errors) != 1 || !strings.HasPrefix(result.Errors[0], "canceled") || !result.Updated {
			t.Fatalf("unexpected result: %+v", result)
		}
		if diff := cmp.Diff([]string{"a not_checked " + null + " 3.2.3 [] []"}, issues(e, result)); diff != "" {
			t.Fatal(diff)
		}
	})
}
