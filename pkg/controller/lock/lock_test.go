package lock_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/suzuki-shunsuke/tfpal/pkg/allowlist"
	"github.com/suzuki-shunsuke/tfpal/pkg/command"
	"github.com/suzuki-shunsuke/tfpal/pkg/controller/lock"
)

const nullAddr = "registry.terraform.io/hashicorp/null"

const providersOutput = `Providers required by configuration:
.
└── provider[registry.terraform.io/hashicorp/null] ~> 3.2
`

const expectedLock = `# This file is maintained automatically by "terraform init".
# Manual edits may be lost in future updates.

provider "registry.terraform.io/hashicorp/null" {
  version     = "3.3.0"
  constraints = "~> 3.2"
  hashes = [
    "h1:330",
    "zh:330",
  ]
}
`

const noProvidersOutput = `
Providers required by configuration:
.

`

const builtinProvidersOutput = `
Providers required by configuration:
.
└── provider[terraform.io/builtin/terraform]

`

const headerOnlyLock = `# This file is maintained automatically by "terraform init".
# Manual edits may be lost in future updates.
`

func testLock() *allowlist.LockFile {
	return &allowlist.LockFile{
		Platforms: []string{"linux_amd64"},
		Providers: []*allowlist.LockedProvider{
			{
				Provider: nullAddr,
				Versions: []*allowlist.LockedVersion{
					{Version: "3.2.3", ZH: []string{"zh:323"}, H1: map[string]string{"linux_amd64": "h1:323"}},
					{Version: "3.3.0", ZH: []string{"zh:330"}, H1: map[string]string{"linux_amd64": "h1:330"}},
				},
			},
		},
	}
}

// call is a call of the fake executor.
type call struct {
	args []string
	// lockExists is whether .terraform.lock.hcl existed when the command was executed.
	lockExists bool
	lock       string
	// quiet is Param.Quiet.
	quiet bool
}

// fakeExecutor returns the results by the subcommand.
// The handler of a subcommand can do anything, e.g. create .terraform/plugin_path as init does.
type fakeExecutor struct {
	t        *testing.T
	calls    []*call
	handlers map[string]func(dir string, args []string, n int) (*command.Result, error)
}

func (f *fakeExecutor) Exec(_ context.Context, _ string, param *command.Param) (*command.Result, error) {
	c := &call{args: param.Args, quiet: param.Quiet}
	if b, err := os.ReadFile(filepath.Join(param.Dir, ".terraform.lock.hcl")); err == nil {
		c.lockExists = true
		c.lock = string(b)
	}
	f.calls = append(f.calls, c)
	key := strings.Join(param.Args, " ")
	// The longest matching prefix wins.
	matched := ""
	for prefix := range f.handlers {
		if strings.HasPrefix(key, prefix) && len(prefix) > len(matched) {
			matched = prefix
		}
	}
	if matched == "" {
		f.t.Errorf("unexpected command: %s", key)
		return nil, errors.New("unexpected command")
	}
	// n is the number of the calls matching the prefix, including this call.
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(strings.Join(c.args, " "), matched) {
			n++
		}
	}
	return f.handlers[matched](param.Dir, param.Args, n)
}

// initCreatingPluginPath simulates init with -plugin-dir, which writes .terraform/plugin_path.
func initCreatingPluginPath(dir string, args []string, _ int) (*command.Result, error) {
	for _, a := range args {
		if strings.HasPrefix(a, "-plugin-dir=") {
			if err := os.MkdirAll(filepath.Join(dir, ".terraform"), 0o755); err != nil {
				return nil, err //nolint:wrapcheck
			}
			if err := os.WriteFile(filepath.Join(dir, ".terraform", "plugin_path"), []byte(`["x"]`), 0o600); err != nil {
				return nil, err //nolint:wrapcheck
			}
			if err := os.WriteFile(filepath.Join(dir, ".terraform", "modules.json"), []byte(`{}`), 0o600); err != nil {
				return nil, err //nolint:wrapcheck
			}
		}
	}
	return &command.Result{ExitCode: 1, Stderr: "Failed to query available provider packages"}, nil
}

// backendInitExecutor simulates Terraform such as v1.15.6, which installs providers before initializing the backend,
// so `providers` fails first and tfpal initializes the backend with the allowed providers.
func backendInitExecutor(t *testing.T) *fakeExecutor {
	t.Helper()
	initJSON := `{"@message":"Finding matching versions for provider: hashicorp/null, version_constraint: \"~> 3.2\""}`
	return &fakeExecutor{t: t, handlers: map[string]func(string, []string, int) (*command.Result, error){
		"init -input=false -json": func(dir string, args []string, n int) (*command.Result, error) {
			r, err := initCreatingPluginPath(dir, args, n)
			if r != nil {
				r.Stdout = initJSON
			}
			return r, err
		},
		"init -input=false -lockfile=readonly": func(string, []string, int) (*command.Result, error) {
			return &command.Result{}, nil
		},
		"init": initCreatingPluginPath,
		"providers": func(_ string, _ []string, n int) (*command.Result, error) {
			if n == 1 {
				return &command.Result{ExitCode: 1, Stderr: "Backend initialization required"}, nil
			}
			return &command.Result{Stdout: providersOutput}, nil
		},
	}}
}

func newController(t *testing.T, exec command.Executor) (*lock.Controller, string) {
	t.Helper()
	tempDir := t.TempDir()
	return &lock.Controller{
		Executor: exec,
		Logger:   slog.New(slog.DiscardHandler),
		TempDir:  tempDir,
	}, tempDir
}

func newParam(dirs ...string) *lock.Param {
	return &lock.Param{
		TFCommand: "terraform",
		Lock:      testLock(),
		LockName:  "central.yaml",
		Dirs:      dirs,
		Getenv:    func(string) string { return "" },
	}
}

func assertCleaned(t *testing.T, dir, tempDir string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(dir, ".terraform", "plugin_path")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf(".terraform/plugin_path must be removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".terraform", "modules.json")); err != nil {
		t.Errorf("the other contents of .terraform must be kept: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, ".terraform.lock.hcl.tfpal-backup")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the lock file moved aside must be restored: %v", err)
	}
	entries, err := os.ReadDir(tempDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("the temporary plugin directory must be removed: %v", entries)
	}
}

func readLock(t *testing.T, dir string) (string, bool) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, ".terraform.lock.hcl"))
	if errors.Is(err, os.ErrNotExist) {
		return "", false
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b), true
}

func writeLock(t *testing.T, dir, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, ".terraform.lock.hcl"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRun_update(t *testing.T) { //nolint:funlen,maintidx,gocognit,cyclop,gocyclo
	t.Parallel()
	t.Run("creates the lock file", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		exec := &fakeExecutor{t: t, handlers: map[string]func(string, []string, int) (*command.Result, error){
			"init": initCreatingPluginPath,
			"providers": func(string, []string, int) (*command.Result, error) {
				return &command.Result{Stdout: providersOutput}, nil
			},
		}}
		ctrl, tempDir := newController(t, exec)
		results := ctrl.Run(t.Context(), newParam(dir))
		want := []*lock.DirResult{{Dir: dir, LockFile: filepath.Join(dir, ".terraform.lock.hcl"), Updated: true, Errors: []string{}}}
		if diff := cmp.Diff(want, results); diff != "" {
			t.Fatal(diff)
		}
		got, _ := readLock(t, dir)
		if diff := cmp.Diff(expectedLock, got); diff != "" {
			t.Fatal(diff)
		}
		assertCleaned(t, dir, tempDir)
		if !strings.HasPrefix(exec.calls[0].args[len(exec.calls[0].args)-1], "-plugin-dir="+tempDir) {
			t.Errorf("init must use the empty plugin directory: %v", exec.calls[0].args)
		}
	})

	t.Run("doesn't create the lock file if no provider is required", func(t *testing.T) {
		t.Parallel()
		for name, output := range map[string]string{
			"no provider":  noProvidersOutput,
			"builtin only": builtinProvidersOutput,
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				dir := t.TempDir()
				exec := &fakeExecutor{t: t, handlers: map[string]func(string, []string, int) (*command.Result, error){
					"init": initCreatingPluginPath,
					"providers": func(string, []string, int) (*command.Result, error) {
						return &command.Result{Stdout: output}, nil
					},
				}}
				ctrl, tempDir := newController(t, exec)
				results := ctrl.Run(t.Context(), newParam(dir))
				want := []*lock.DirResult{{Dir: dir, LockFile: filepath.Join(dir, ".terraform.lock.hcl"), Errors: []string{}}}
				if diff := cmp.Diff(want, results); diff != "" {
					t.Fatal(diff)
				}
				if got, ok := readLock(t, dir); ok {
					t.Fatalf("the lock file must not be created: %q", got)
				}
				assertCleaned(t, dir, tempDir)
			})
		}
	})

	t.Run("doesn't create the lock file if no provider is required after initializing the backend", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		exec := &fakeExecutor{t: t, handlers: map[string]func(string, []string, int) (*command.Result, error){
			"init -input=false -json": initCreatingPluginPath,
			"init -input=false -lockfile=readonly": func(string, []string, int) (*command.Result, error) {
				return &command.Result{}, nil
			},
			"init": initCreatingPluginPath,
			"providers": func(_ string, _ []string, n int) (*command.Result, error) {
				if n == 1 {
					return &command.Result{ExitCode: 1, Stderr: "Backend initialization required"}, nil
				}
				return &command.Result{Stdout: noProvidersOutput}, nil
			},
		}}
		ctrl, tempDir := newController(t, exec)
		results := ctrl.Run(t.Context(), newParam(dir))
		if results[0].Updated || len(results[0].Errors) != 0 {
			t.Fatalf("unexpected result: %+v", results[0])
		}
		readonly := false
		for _, c := range exec.calls {
			if strings.Contains(strings.Join(c.args, " "), "-lockfile=readonly") {
				readonly = true
				if !c.lockExists || c.lock != headerOnlyLock {
					t.Errorf("the readonly init must run with the lock file without providers: %q", c.lock)
				}
			} else if c.lockExists {
				t.Errorf("the lock file must not exist while %v", c.args)
			}
		}
		if !readonly {
			t.Fatal("the backend must be initialized by the readonly init")
		}
		if got, ok := readLock(t, dir); ok {
			t.Fatalf("the lock file must not be left: %q", got)
		}
		assertCleaned(t, dir, tempDir)
	})

	t.Run("doesn't leave the lock file if the readonly init fails or is canceled", func(t *testing.T) {
		t.Parallel()
		for _, canceled := range []bool{false, true} {
			t.Run(fmt.Sprintf("canceled=%t", canceled), func(t *testing.T) {
				t.Parallel()
				dir := t.TempDir()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				exec := &fakeExecutor{t: t, handlers: map[string]func(string, []string, int) (*command.Result, error){
					"init -input=false -json": initCreatingPluginPath,
					"init -input=false -lockfile=readonly": func(string, []string, int) (*command.Result, error) {
						if canceled {
							cancel()
							return nil, context.Canceled
						}
						return nil, errors.New("failed to execute the command")
					},
					"init": initCreatingPluginPath,
					"providers": func(string, []string, int) (*command.Result, error) {
						return &command.Result{ExitCode: 1, Stderr: "Backend initialization required"}, nil
					},
				}}
				ctrl, tempDir := newController(t, exec)
				results := ctrl.Run(ctx, newParam(dir))
				if results[0].Updated || len(results[0].Errors) == 0 {
					t.Fatalf("unexpected result: %+v", results[0])
				}
				if got, ok := readLock(t, dir); ok {
					t.Fatalf("the lock file must not be left: %q", got)
				}
				assertCleaned(t, dir, tempDir)
			})
		}
	})

	t.Run("keeps the existing lock file if no provider is required", func(t *testing.T) {
		t.Parallel()
		for name, tt := range map[string]struct {
			lock    string
			updated bool
		}{
			"without providers": {lock: headerOnlyLock},
			"with providers":    {lock: expectedLock, updated: true},
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				dir := t.TempDir()
				writeLock(t, dir, tt.lock)
				exec := &fakeExecutor{t: t, handlers: map[string]func(string, []string, int) (*command.Result, error){
					"init": initCreatingPluginPath,
					"providers": func(string, []string, int) (*command.Result, error) {
						return &command.Result{Stdout: noProvidersOutput}, nil
					},
				}}
				ctrl, tempDir := newController(t, exec)
				results := ctrl.Run(t.Context(), newParam(dir))
				if results[0].Updated != tt.updated || len(results[0].Errors) != 0 {
					t.Fatalf("unexpected result: %+v", results[0])
				}
				got, ok := readLock(t, dir)
				if !ok {
					t.Fatal("the existing lock file must not be removed")
				}
				if diff := cmp.Diff(headerOnlyLock, got); diff != "" {
					t.Fatal(diff)
				}
				assertCleaned(t, dir, tempDir)
			})
		}
	})

	t.Run("keeps the lock file which is up to date, moving it aside during the listing", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		writeLock(t, dir, expectedLock)
		exec := &fakeExecutor{t: t, handlers: map[string]func(string, []string, int) (*command.Result, error){
			"init": initCreatingPluginPath,
			"providers": func(string, []string, int) (*command.Result, error) {
				return &command.Result{Stdout: providersOutput}, nil
			},
		}}
		ctrl, tempDir := newController(t, exec)
		results := ctrl.Run(t.Context(), newParam(dir))
		if results[0].Updated || len(results[0].Errors) != 0 {
			t.Fatalf("unexpected result: %+v", results[0])
		}
		for _, c := range exec.calls {
			if c.lockExists {
				t.Errorf("the lock file must be moved aside while %v", c.args)
			}
		}
		got, _ := readLock(t, dir)
		if got != expectedLock {
			t.Fatalf("the lock file is changed: %s", got)
		}
		assertCleaned(t, dir, tempDir)
	})

	t.Run("keeps the lock file if it fails before moving it aside", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		writeLock(t, dir, expectedLock)
		ctrl, _ := newController(t, &fakeExecutor{t: t})
		ctrl.TempDir = filepath.Join(t.TempDir(), "not-found")
		results := ctrl.Run(t.Context(), newParam(dir))
		if len(results[0].Errors) == 0 {
			t.Fatal("an error must be returned")
		}
		if got, _ := readLock(t, dir); got != expectedLock {
			t.Fatalf("the lock file must be kept: %q", got)
		}
	})

	t.Run("fails if a backup of the lock file exists", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		writeLock(t, dir, expectedLock)
		if err := os.WriteFile(filepath.Join(dir, ".terraform.lock.hcl.tfpal-backup"), []byte("backup"), 0o600); err != nil {
			t.Fatal(err)
		}
		ctrl, _ := newController(t, &fakeExecutor{t: t})
		results := ctrl.Run(t.Context(), newParam(dir))
		if len(results[0].Errors) != 1 || !strings.Contains(results[0].Errors[0], "tfpal-backup exists") {
			t.Fatalf("unexpected result: %+v", results[0])
		}
		if got, _ := readLock(t, dir); got != expectedLock {
			t.Fatalf("the lock file must be kept: %q", got)
		}
		b, err := os.ReadFile(filepath.Join(dir, ".terraform.lock.hcl.tfpal-backup"))
		if err != nil || string(b) != "backup" {
			t.Fatalf("the backup must be kept: %q %v", b, err)
		}
	})

	t.Run("keeps a symbolic link to the lock file", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		shared := filepath.Join(t.TempDir(), "shared.hcl")
		if err := os.WriteFile(shared, []byte(expectedLock), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(shared, filepath.Join(dir, ".terraform.lock.hcl")); err != nil {
			t.Fatal(err)
		}
		exec := &fakeExecutor{t: t, handlers: map[string]func(string, []string, int) (*command.Result, error){
			"init": initCreatingPluginPath,
			"providers": func(string, []string, int) (*command.Result, error) {
				return &command.Result{Stdout: providersOutput}, nil
			},
		}}
		ctrl, tempDir := newController(t, exec)
		results := ctrl.Run(t.Context(), newParam(dir))
		if results[0].Updated || len(results[0].Errors) != 0 {
			t.Fatalf("unexpected result: %+v", results[0])
		}
		fi, err := os.Lstat(filepath.Join(dir, ".terraform.lock.hcl"))
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode()&os.ModeSymlink == 0 {
			t.Fatal("the symbolic link must be kept")
		}
		assertCleaned(t, dir, tempDir)
	})

	t.Run("keeps the version in the existing lock file", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		writeLock(t, dir, `provider "registry.terraform.io/hashicorp/null" {
  version = "3.2.3"
  hashes = ["h1:unknown"]
}
`)
		exec := &fakeExecutor{t: t, handlers: map[string]func(string, []string, int) (*command.Result, error){
			"init": initCreatingPluginPath,
			"providers": func(string, []string, int) (*command.Result, error) {
				return &command.Result{Stdout: providersOutput}, nil
			},
		}}
		ctrl, _ := newController(t, exec)
		results := ctrl.Run(t.Context(), newParam(dir))
		if !results[0].Updated {
			t.Fatalf("the lock file must be updated: %+v", results[0])
		}
		got, _ := readLock(t, dir)
		if !strings.Contains(got, `version     = "3.2.3"`) || strings.Contains(got, "h1:unknown") {
			t.Fatalf("unexpected lock file: %s", got)
		}
	})

	t.Run("regenerates a lock file which can't be parsed", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		writeLock(t, dir, "<<<<<<< HEAD\n")
		exec := &fakeExecutor{t: t, handlers: map[string]func(string, []string, int) (*command.Result, error){
			"init": initCreatingPluginPath,
			"providers": func(string, []string, int) (*command.Result, error) {
				return &command.Result{Stdout: providersOutput}, nil
			},
		}}
		ctrl, _ := newController(t, exec)
		results := ctrl.Run(t.Context(), newParam(dir))
		if !results[0].Updated || len(results[0].Errors) != 0 {
			t.Fatalf("unexpected result: %+v", results[0])
		}
	})

	t.Run("fails if no allowed version satisfies the constraints, restoring the lock file", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		original := `provider "registry.terraform.io/hashicorp/null" {
  version = "3.1.0"
  hashes = ["h1:x"]
}
`
		writeLock(t, dir, original)
		exec := &fakeExecutor{t: t, handlers: map[string]func(string, []string, int) (*command.Result, error){
			"init": initCreatingPluginPath,
			"providers": func(string, []string, int) (*command.Result, error) {
				return &command.Result{Stdout: strings.Replace(providersOutput, "~> 3.2", "3.1.0", 1)}, nil
			},
		}}
		ctrl, tempDir := newController(t, exec)
		results := ctrl.Run(t.Context(), newParam(dir))
		if results[0].Updated || len(results[0].Errors) != 1 || !strings.Contains(results[0].Errors[0], "no allowed version of "+nullAddr) {
			t.Fatalf("unexpected result: %+v", results[0])
		}
		got, _ := readLock(t, dir)
		if got != original {
			t.Fatalf("the lock file must be restored: %s", got)
		}
		assertCleaned(t, dir, tempDir)
	})

	t.Run("fails if providers fails with OpenTofu, including the outputs", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		writeLock(t, dir, expectedLock)
		exec := &fakeExecutor{t: t, handlers: map[string]func(string, []string, int) (*command.Result, error){
			"init": func(dir string, args []string, n int) (*command.Result, error) {
				r, err := initCreatingPluginPath(dir, args, n)
				if r != nil {
					r.Stderr = "Unreadable module directory"
				}
				return r, err
			},
			"providers": func(string, []string, int) (*command.Result, error) {
				return &command.Result{ExitCode: 1, Stderr: "\x1b[31mModule not installed\x1b[0m"}, nil
			},
		}}
		ctrl, tempDir := newController(t, exec)
		param := newParam(dir)
		param.TFCommand = "tofu"
		results := ctrl.Run(t.Context(), param)
		if len(results[0].Errors) != 1 {
			t.Fatalf("unexpected result: %+v", results[0])
		}
		msg := results[0].Errors[0]
		for _, s := range []string{"failed to list required providers", "Unreadable module directory", "tofu providers output:\nModule not installed"} {
			if !strings.Contains(msg, s) {
				t.Errorf("the error must contain %q: %s", s, msg)
			}
		}
		if len(exec.calls) != 2 {
			t.Errorf("OpenTofu must not run the fallback: %d calls", len(exec.calls))
		}
		got, _ := readLock(t, dir)
		if got != expectedLock {
			t.Fatalf("the lock file must be restored: %s", got)
		}
		assertCleaned(t, dir, tempDir)
	})

	t.Run("initializes the backend with the allowed providers if providers fails with Terraform", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		exec := backendInitExecutor(t)
		ctrl, tempDir := newController(t, exec)
		results := ctrl.Run(t.Context(), newParam(dir))
		if !results[0].Updated || len(results[0].Errors) != 0 {
			t.Fatalf("unexpected result: %+v", results[0])
		}
		commands := make([]string, 0, len(exec.calls))
		for _, c := range exec.calls {
			commands = append(commands, strings.Fields(strings.Join(c.args, " "))[0]+" "+c.args[len(c.args)-1])
			if strings.Contains(strings.Join(c.args, " "), "-lockfile=readonly") {
				if !c.lockExists || c.lock != expectedLock {
					t.Errorf("the readonly init must run with the lock file generated from the init -json output: %q", c.lock)
				}
			} else if c.lockExists {
				t.Errorf("the lock file must not exist while %v", c.args)
			}
			// The output of init usually has errors which are expected, so it isn't shown.
			if isInit := c.args[0] == "init"; c.quiet != isInit {
				t.Errorf("quiet must be %v for %v", isInit, c.args)
			}
		}
		if len(commands) != 5 {
			t.Fatalf("unexpected commands: %v", commands)
		}
		got, _ := readLock(t, dir)
		if got != expectedLock {
			t.Fatalf("unexpected lock file: %s", got)
		}
		assertCleaned(t, dir, tempDir)
	})

	t.Run("restores the lock file if the command is canceled", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		writeLock(t, dir, expectedLock)
		ctx, cancel := context.WithCancel(t.Context())
		exec := &fakeExecutor{t: t, handlers: map[string]func(string, []string, int) (*command.Result, error){
			"init": func(dir string, args []string, n int) (*command.Result, error) {
				if _, err := initCreatingPluginPath(dir, args, n); err != nil {
					return nil, err
				}
				cancel()
				return nil, context.Canceled
			},
		}}
		ctrl, tempDir := newController(t, exec)
		dir2 := t.TempDir()
		results := ctrl.Run(ctx, newParam(dir, dir2))
		if len(results) != 1 || len(results[0].Errors) == 0 {
			t.Fatalf("the remaining directories must not be processed: %+v", results)
		}
		got, _ := readLock(t, dir)
		if got != expectedLock {
			t.Fatalf("the lock file must be restored: %s", got)
		}
		assertCleaned(t, dir, tempDir)
	})

	t.Run("processes the remaining directories after a failure", func(t *testing.T) {
		t.Parallel()
		dir1 := t.TempDir()
		dir2 := t.TempDir()
		exec := &fakeExecutor{t: t, handlers: map[string]func(string, []string, int) (*command.Result, error){
			"init": initCreatingPluginPath,
			"providers": func(dir string, _ []string, _ int) (*command.Result, error) {
				if dir == dir1 {
					return &command.Result{ExitCode: 1}, nil
				}
				return &command.Result{Stdout: providersOutput}, nil
			},
		}}
		ctrl, _ := newController(t, exec)
		param := newParam(dir1, dir2)
		param.TFCommand = "tofu"
		results := ctrl.Run(t.Context(), param)
		if len(results) != 2 || len(results[0].Errors) == 0 || len(results[1].Errors) != 0 || !results[1].Updated {
			t.Fatalf("unexpected results: %+v %+v", results[0], results[1])
		}
		if _, ok := readLock(t, dir1); ok {
			t.Fatal("the lock file which didn't exist must not be created")
		}
	})
}

func TestRun_check(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		lock    *string
		wantErr string
	}{
		{name: "passes a lock file whose hashes are allowed", lock: new(expectedLock)},
		{name: "passes if the lock file doesn't exist"},
		{
			name:    "fails if the version isn't allowed",
			lock:    new(strings.ReplaceAll(expectedLock, "3.3.0", "3.4.0")),
			wantErr: "which isn't allowed",
		},
		{
			name:    "fails if the lock file can't be parsed",
			lock:    new("provider {"),
			wantErr: ".terraform.lock.hcl",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			if tt.lock != nil {
				writeLock(t, dir, *tt.lock)
			}
			// terraform must not be run
			ctrl, _ := newController(t, &fakeExecutor{t: t})
			param := newParam(dir)
			param.Check = true
			param.TFCommand = "invalid"
			results := ctrl.Run(t.Context(), param)
			if tt.wantErr == "" {
				if len(results[0].Errors) != 0 {
					t.Fatalf("unexpected errors: %v", results[0].Errors)
				}
			} else if len(results[0].Errors) == 0 || !strings.Contains(strings.Join(results[0].Errors, "\n"), tt.wantErr) {
				t.Fatalf("got %v, want an error containing %q", results[0].Errors, tt.wantErr)
			}
			if results[0].Updated {
				t.Fatal("--check must not update the lock file")
			}
			if _, err := os.Stat(filepath.Join(dir, ".terraform")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("--check must not touch .terraform")
			}
		})
	}
}

// TestRun_brokenSymlink tests .terraform.lock.hcl which is a symbolic link but no file exists at the end of the link.
// It must be an error, and nothing must be changed.
func TestRun_brokenSymlink(t *testing.T) { //nolint:funlen
	t.Parallel()
	tests := []*brokenSymlinkTest{
		{
			name: "the link target doesn't exist",
			setup: func(t *testing.T, dir string) string {
				t.Helper()
				return symlink(t, filepath.Join(t.TempDir(), "shared.hcl"), dir)
			},
		},
		{
			name: "the parent directory of the link target doesn't exist",
			setup: func(t *testing.T, dir string) string {
				t.Helper()
				return symlink(t, filepath.Join(t.TempDir(), "missing", "shared.hcl"), dir)
			},
		},
		{
			name: "the link target is a broken symbolic link",
			setup: func(t *testing.T, dir string) string {
				t.Helper()
				middle := filepath.Join(t.TempDir(), "middle.hcl")
				if err := os.Symlink(filepath.Join(t.TempDir(), "shared.hcl"), middle); err != nil {
					t.Fatal(err)
				}
				return symlink(t, middle, dir)
			},
		},
		{
			name: "the link target is relative",
			setup: func(t *testing.T, dir string) string {
				t.Helper()
				return symlink(t, "../shared/.terraform.lock.hcl", dir)
			},
		},
		{
			name: "a backup of the lock file exists",
			setup: func(t *testing.T, dir string) string {
				t.Helper()
				return symlink(t, filepath.Join(t.TempDir(), "shared.hcl"), dir)
			},
			backup: true,
		},
		{
			name: "the symbolic links are a loop",
			setup: func(t *testing.T, dir string) string {
				t.Helper()
				loop := filepath.Join(t.TempDir(), "loop.hcl")
				if err := os.Symlink(loop, loop); err != nil {
					t.Fatal(err)
				}
				return symlink(t, loop, dir)
			},
			wantErr: "read ",
		},
		{
			name: "the link target is a directory",
			setup: func(t *testing.T, dir string) string {
				t.Helper()
				return symlink(t, t.TempDir(), dir)
			},
			wantErr: "read ",
		},
	}
	for _, tt := range tests {
		for _, mode := range []string{"lock", "check", "update"} {
			t.Run(fmt.Sprintf("%s %s", tt.name, mode), func(t *testing.T) {
				t.Parallel()
				tt.run(t, mode)
			})
		}
	}
}

type brokenSymlinkTest struct {
	name string
	// setup creates the symbolic link .terraform.lock.hcl in dir, and returns the content of the link.
	setup func(t *testing.T, dir string) string
	// backup creates .terraform.lock.hcl.tfpal-backup.
	backup bool
	// wantErr is the prefix of the error. If it is empty, the error of the broken symbolic link is expected.
	wantErr string
}

// run runs the test. mode is lock, check (tfpal lock --check), or update (tfpal update).
func (tt *brokenSymlinkTest) run(t *testing.T, mode string) {
	t.Helper()
	dir := t.TempDir()
	target := tt.setup(t, dir)
	backupFile := filepath.Join(dir, ".terraform.lock.hcl.tfpal-backup")
	if tt.backup {
		if err := os.WriteFile(backupFile, []byte("backup"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// terraform must not be run
	exec := &fakeExecutor{t: t}
	ctrl, tempDir := newController(t, exec)
	param := newParam(dir)
	param.Check = mode == "check"
	param.Upgrade = mode == "update"
	results := ctrl.Run(t.Context(), param)
	lockFile := filepath.Join(dir, ".terraform.lock.hcl")
	command := "tfpal lock"
	if param.Upgrade {
		command = "tfpal update"
	}
	tt.assertErrors(t, results[0], lockFile, target, command)
	if results[0].Updated {
		t.Fatal("the lock file must not be updated")
	}
	if len(exec.calls) != 0 {
		t.Fatalf("terraform must not be run: %d calls", len(exec.calls))
	}
	tt.assertUnchanged(t, dir, target)
	entries, err := os.ReadDir(tempDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("the temporary plugin directory must not be created: %v", entries)
	}
}

// assertErrors asserts the errors. command is the tfpal command which the error tells to run again.
func (tt *brokenSymlinkTest) assertErrors(t *testing.T, result *lock.DirResult, lockFile, target, command string) {
	t.Helper()
	if tt.wantErr != "" {
		if len(result.Errors) != 1 || !strings.HasPrefix(result.Errors[0], tt.wantErr) {
			t.Fatalf("got %v, want an error starting with %q", result.Errors, tt.wantErr)
		}
		return
	}
	wantErrs := []string{lockFile + " is a symbolic link to " + target +
		", but no file exists at the end of the link. Fix the symbolic link, or remove it and run " + command + " again"}
	if diff := cmp.Diff(wantErrs, result.Errors); diff != "" {
		t.Fatalf("unexpected errors (-want +got):\n%s", diff)
	}
}

// assertUnchanged asserts that nothing is created, changed, or removed.
func (tt *brokenSymlinkTest) assertUnchanged(t *testing.T, dir, target string) {
	t.Helper()
	lockFile := filepath.Join(dir, ".terraform.lock.hcl")
	backupFile := filepath.Join(dir, ".terraform.lock.hcl.tfpal-backup")
	if got, err := os.Readlink(lockFile); err != nil || got != target {
		t.Fatalf("the symbolic link must be kept: %q %v", got, err)
	}
	if tt.wantErr == "" {
		if _, err := os.Stat(lockFile); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("the link target must not be created: %v", err)
		}
	}
	if _, err := os.Lstat(filepath.Join(dir, ".terraform")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf(".terraform must not be created: %v", err)
	}
	if tt.backup {
		if b, err := os.ReadFile(backupFile); err != nil || string(b) != "backup" {
			t.Fatalf("the backup must be kept: %q %v", b, err)
		}
	} else if _, err := os.Lstat(backupFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the backup must not be created: %v", err)
	}
}

// symlink creates the symbolic link .terraform.lock.hcl to target in dir, and returns target.
func symlink(t *testing.T, target, dir string) string {
	t.Helper()
	if err := os.Symlink(target, filepath.Join(dir, ".terraform.lock.hcl")); err != nil {
		t.Fatal(err)
	}
	return target
}

// TestRun_upgrade tests tfpal update, which selects the latest allowed versions
// regardless of the versions in the existing lock file.
func TestRun_upgrade(t *testing.T) { //nolint:funlen
	t.Parallel()
	const oldLock = `provider "registry.terraform.io/hashicorp/null" {
  version = "3.2.3"
  hashes = ["h1:323"]
}
`
	providersHandlers := func(t *testing.T) *fakeExecutor {
		t.Helper()
		return &fakeExecutor{t: t, handlers: map[string]func(string, []string, int) (*command.Result, error){
			"init": initCreatingPluginPath,
			"providers": func(string, []string, int) (*command.Result, error) {
				return &command.Result{Stdout: providersOutput}, nil
			},
		}}
	}
	tests := []struct {
		name        string
		current     string
		wantUpdated bool
	}{
		{
			name:        "updates the version in the existing lock file to the latest allowed version",
			current:     oldLock,
			wantUpdated: true,
		},
		{
			name:    "keeps the lock file which has the latest allowed version",
			current: expectedLock,
		},
		{
			name:        "regenerates a lock file which can't be parsed",
			current:     "<<<<<<< HEAD\n",
			wantUpdated: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			writeLock(t, dir, tt.current)
			ctrl, tempDir := newController(t, providersHandlers(t))
			param := newParam(dir)
			param.Upgrade = true
			results := ctrl.Run(t.Context(), param)
			if len(results[0].Errors) != 0 || results[0].Updated != tt.wantUpdated {
				t.Fatalf("unexpected result: %+v", results[0])
			}
			got, _ := readLock(t, dir)
			if got != expectedLock {
				t.Fatalf("unexpected lock file: %s", got)
			}
			assertCleaned(t, dir, tempDir)
		})
	}

	t.Run("tfpal lock keeps the version which tfpal update updates", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		writeLock(t, dir, oldLock)
		ctrl, _ := newController(t, providersHandlers(t))
		results := ctrl.Run(t.Context(), newParam(dir))
		if len(results[0].Errors) != 0 {
			t.Fatalf("unexpected result: %+v", results[0])
		}
		got, _ := readLock(t, dir)
		if !strings.Contains(got, `version     = "3.2.3"`) {
			t.Fatalf("unexpected lock file: %s", got)
		}
	})

	t.Run("selects the latest allowed version when initializing the backend with the allowed providers", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		writeLock(t, dir, oldLock)
		exec := backendInitExecutor(t)
		ctrl, tempDir := newController(t, exec)
		param := newParam(dir)
		param.Upgrade = true
		results := ctrl.Run(t.Context(), param)
		if !results[0].Updated || len(results[0].Errors) != 0 {
			t.Fatalf("unexpected result: %+v", results[0])
		}
		assertReadonlyInitLock(t, exec, expectedLock)
		got, _ := readLock(t, dir)
		if got != expectedLock {
			t.Fatalf("unexpected lock file: %s", got)
		}
		assertCleaned(t, dir, tempDir)
	})
}

// assertReadonlyInitLock asserts that the readonly init runs with the lock file want.
func assertReadonlyInitLock(t *testing.T, exec *fakeExecutor, want string) {
	t.Helper()
	readonly := false
	for _, c := range exec.calls {
		if strings.Contains(strings.Join(c.args, " "), "-lockfile=readonly") {
			readonly = true
			if c.lock != want {
				t.Errorf("the readonly init must run with the lock file %q, but got %q", want, c.lock)
			}
		}
	}
	if !readonly {
		t.Fatal("the readonly init must run")
	}
}

// TestRun_upgradeFilter tests tfpal update with --include and --exclude.
func TestRun_upgradeFilter(t *testing.T) { //nolint:funlen,gocognit,cyclop
	t.Parallel()
	const randomAddr = "registry.terraform.io/hashicorp/random"
	const twoProvidersOutput = `Providers required by configuration:
.
├── provider[registry.terraform.io/hashicorp/null] ~> 3.2
└── provider[registry.terraform.io/hashicorp/random] ~> 3.6
`
	const oldLock = `provider "registry.terraform.io/hashicorp/null" {
  version = "3.2.3"
  hashes = ["h1:323"]
}

provider "registry.terraform.io/hashicorp/random" {
  version = "3.6.0"
  hashes = ["h1:360"]
}
`
	centralLock := func() *allowlist.LockFile {
		l := testLock()
		l.Providers = append(l.Providers, &allowlist.LockedProvider{
			Provider: randomAddr,
			Versions: []*allowlist.LockedVersion{
				{Version: "3.6.0", ZH: []string{"zh:360"}, H1: map[string]string{"linux_amd64": "h1:360"}},
				{Version: "3.7.0", ZH: []string{"zh:370"}, H1: map[string]string{"linux_amd64": "h1:370"}},
			},
		})
		return l
	}
	executor := func(t *testing.T) *fakeExecutor {
		t.Helper()
		return &fakeExecutor{t: t, handlers: map[string]func(string, []string, int) (*command.Result, error){
			"init": initCreatingPluginPath,
			"providers": func(string, []string, int) (*command.Result, error) {
				return &command.Result{Stdout: twoProvidersOutput}, nil
			},
		}}
	}
	versions := func(t *testing.T, content string) map[string]string {
		t.Helper()
		providers, err := allowlist.ParseLockHCL([]byte(content), ".terraform.lock.hcl")
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]string{}
		for _, p := range providers {
			m[p.Provider] = p.Version
		}
		return m
	}
	tests := []struct {
		name        string
		current     string
		include     []string
		exclude     []string
		want        map[string]string
		wantUpdated bool
		wantWarning bool
	}{
		{
			name:        "include updates only the matching providers",
			current:     oldLock,
			include:     []string{"hashicorp/null"},
			want:        map[string]string{nullAddr: "3.3.0", randomAddr: "3.6.0"},
			wantUpdated: true,
		},
		{
			name:        "exclude keeps the matching providers",
			current:     oldLock,
			exclude:     []string{"hashicorp/null"},
			want:        map[string]string{nullAddr: "3.2.3", randomAddr: "3.7.0"},
			wantUpdated: true,
		},
		{
			name:        "exclude wins over include",
			current:     oldLock,
			include:     []string{"hashicorp/*"},
			exclude:     []string{"hashicorp/null"},
			want:        map[string]string{nullAddr: "3.2.3", randomAddr: "3.7.0"},
			wantUpdated: true,
		},
		{
			name:    "no provider is selected, so the result is the same as tfpal lock",
			current: oldLock,
			include: []string{"hashicorp/aws"},
			want:    map[string]string{nullAddr: "3.2.3", randomAddr: "3.6.0"},
			// constraints are added
			wantUpdated: true,
		},
		{
			name:        "a provider which isn't selected and isn't in the lock file selects the latest",
			current:     `provider "registry.terraform.io/hashicorp/null" {` + "\n  version = \"3.2.3\"\n  hashes = [\"h1:323\"]\n}\n",
			include:     []string{"hashicorp/null"},
			want:        map[string]string{nullAddr: "3.3.0", randomAddr: "3.7.0"},
			wantUpdated: true,
		},
		{
			name:        "a lock file which can't be parsed is regenerated with the latest versions",
			current:     "<<<<<<< HEAD\n",
			exclude:     []string{"hashicorp/null"},
			want:        map[string]string{nullAddr: "3.3.0", randomAddr: "3.7.0"},
			wantUpdated: true,
			wantWarning: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			writeLock(t, dir, tt.current)
			ctrl, tempDir := newController(t, executor(t))
			logs := &bytes.Buffer{}
			ctrl.Logger = slog.New(slog.NewTextHandler(logs, nil))
			param := newParam(dir)
			param.Lock = centralLock()
			param.Upgrade = true
			f, err := lock.NewProviderFilter(tt.include, tt.exclude)
			if err != nil {
				t.Fatal(err)
			}
			param.Filter = f
			results := ctrl.Run(t.Context(), param)
			if len(results[0].Errors) != 0 || results[0].Updated != tt.wantUpdated {
				t.Fatalf("unexpected result: %+v", results[0])
			}
			got, _ := readLock(t, dir)
			if diff := cmp.Diff(tt.want, versions(t, got)); diff != "" {
				t.Fatal(diff)
			}
			if warned := strings.Contains(logs.String(), "can't be parsed"); warned != tt.wantWarning {
				t.Fatalf("the warning about the lock file which can't be parsed: got %t, want %t: %s", warned, tt.wantWarning, logs.String())
			}
			assertCleaned(t, dir, tempDir)
		})
	}

	t.Run("records the required providers", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		writeLock(t, dir, oldLock+`
provider "registry.terraform.io/hashicorp/aws" {
  version = "6.0.0"
  hashes = ["h1:600"]
}
`)
		ctrl, _ := newController(t, executor(t))
		param := newParam(dir)
		param.Lock = centralLock()
		param.Upgrade = true
		// aws is only in the lock file, so it doesn't count
		f, err := lock.NewProviderFilter([]string{"hashicorp/random", "hashicorp/aws"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		param.Filter = f
		ctrl.Run(t.Context(), param)
		if diff := cmp.Diff([]string{"--include hashicorp/aws"}, f.Unmatched()); diff != "" {
			t.Fatal(diff)
		}
	})

	t.Run("keeps the versions of the providers which aren't selected when initializing the backend with the allowed providers", func(t *testing.T) {
		t.Parallel()
		const old = `provider "registry.terraform.io/hashicorp/null" {
  version = "3.2.3"
  hashes = ["h1:323"]
}
`
		dir := t.TempDir()
		writeLock(t, dir, old)
		exec := backendInitExecutor(t)
		ctrl, _ := newController(t, exec)
		param := newParam(dir)
		param.Upgrade = true
		f, err := lock.NewProviderFilter(nil, []string{"hashicorp/null"})
		if err != nil {
			t.Fatal(err)
		}
		param.Filter = f
		results := ctrl.Run(t.Context(), param)
		if len(results[0].Errors) != 0 {
			t.Fatalf("unexpected result: %+v", results[0])
		}
		for _, c := range exec.calls {
			if strings.Contains(strings.Join(c.args, " "), "-lockfile=readonly") && !strings.Contains(c.lock, `version     = "3.2.3"`) {
				t.Fatalf("the readonly init must run with the kept version: %s", c.lock)
			}
		}
		got, _ := readLock(t, dir)
		if diff := cmp.Diff(map[string]string{nullAddr: "3.2.3"}, versions(t, got)); diff != "" {
			t.Fatal(diff)
		}
	})
}
