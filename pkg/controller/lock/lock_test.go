package lock_test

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
}

// fakeExecutor returns the results by the subcommand.
// The handler of a subcommand can do anything, e.g. create .terraform/plugin_path as init does.
type fakeExecutor struct {
	t        *testing.T
	calls    []*call
	handlers map[string]func(dir string, args []string, n int) (*command.Result, error)
}

func (f *fakeExecutor) Exec(_ context.Context, _ string, param *command.Param) (*command.Result, error) {
	c := &call{args: param.Args}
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
		initJSON := `{"@message":"Finding matching versions for provider: hashicorp/null, version_constraint: \"~> 3.2\""}`
		exec := &fakeExecutor{t: t, handlers: map[string]func(string, []string, int) (*command.Result, error){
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
