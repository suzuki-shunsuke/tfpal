package lock_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/suzuki-shunsuke/tfpal/pkg/command"
	"github.com/suzuki-shunsuke/tfpal/pkg/controller/lock"
)

const tofuNullAddr = "registry.opentofu.org/hashicorp/null"

const tofuProvidersOutput = `Providers required by configuration:
.
└── provider[registry.opentofu.org/hashicorp/null] ~> 3.2
`

const tofuExpectedLock = `# This file is maintained automatically by "tofu init".
# Manual edits may be lost in future updates.

provider "registry.opentofu.org/hashicorp/null" {
  version     = "3.3.0"
  constraints = "~> 3.2"
  hashes = [
    "h1:330",
    "zh:330",
  ]
}
`

const tofuHeaderOnlyLock = `# This file is maintained automatically by "tofu init".
# Manual edits may be lost in future updates.
`

// tgCall is a call of terragrunt.
type tgCall struct {
	name string
	// args is the arguments after "--".
	args        []string
	downloadDir string
	noAutoInit  bool
	// lock is the content of .terraform.lock.hcl in the working directory when the command was executed.
	lock       string
	lockExists bool
	// pluginPathExists is whether .terraform/plugin_path exists in the download directory.
	pluginPathExists bool
}

// tgExecutor simulates `terragrunt run --tf-forward-stdout --download-dir <dir> [--no-auto-init] -- <args>`.
type tgExecutor struct {
	t     *testing.T
	calls []*tgCall
	// version is the first line of the output of `version`.
	version string
	// versionExitCode is the exit code of `version`.
	versionExitCode int
	// handlers is called with the arguments after "--". The key is the prefix of them.
	handlers map[string]func(c *tgCall, n int) (*command.Result, error)
}

// pluginPath is the path of .terraform/plugin_path in the copy of the module in the download directory.
func pluginPath(downloadDir string) string {
	return filepath.Join(downloadDir, "hash1", "hash2", ".terraform", "plugin_path")
}

func (f *tgExecutor) Exec(_ context.Context, name string, param *command.Param) (*command.Result, error) {
	c := f.parse(name, param)
	f.calls = append(f.calls, c)
	key := strings.Join(c.args, " ")
	if key == "version" {
		return &command.Result{Stdout: f.version + "\non linux_amd64\n", ExitCode: f.versionExitCode}, nil
	}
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
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(strings.Join(c.args, " "), matched) {
			n++
		}
	}
	return f.handlers[matched](c, n)
}

func (f *tgExecutor) parse(name string, param *command.Param) *tgCall {
	f.t.Helper()
	c := &tgCall{name: name}
	args := param.Args
	sep := slices.Index(args, "--")
	if sep < 0 || len(args) < 4 || args[0] != "run" || args[1] != "--tf-forward-stdout" || args[2] != "--download-dir" {
		f.t.Errorf("unexpected arguments of terragrunt: %v", args)
		return c
	}
	c.downloadDir = args[3]
	for _, a := range args[4:sep] {
		if a != "--no-auto-init" {
			f.t.Errorf("unexpected flag of terragrunt: %s", a)
		}
		c.noAutoInit = true
	}
	c.args = args[sep+1:]
	if b, err := os.ReadFile(filepath.Join(param.Dir, ".terraform.lock.hcl")); err == nil {
		c.lockExists = true
		c.lock = string(b)
	}
	if _, err := os.Stat(pluginPath(c.downloadDir)); err == nil {
		c.pluginPathExists = true
	}
	return c
}

// tgInit simulates init with -plugin-dir, which writes .terraform/plugin_path in the download directory.
func tgInit(c *tgCall, _ int) (*command.Result, error) {
	p := pluginPath(c.downloadDir)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return nil, err //nolint:wrapcheck
	}
	if err := os.WriteFile(p, []byte(`["x"]`), 0o600); err != nil {
		return nil, err //nolint:wrapcheck
	}
	return &command.Result{ExitCode: 1, Stderr: "Failed to query available provider packages"}, nil
}

func tgParam(dir string) *lock.Param {
	param := newParam(dir)
	param.TFCommand = "terragrunt"
	return param
}

func assertTGCleaned(t *testing.T, dir, tempDir string) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(dir, ".terraform.lock.hcl.tfpal-backup")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the lock file moved aside must be restored: %v", err)
	}
	entries, err := os.ReadDir(tempDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("the temporary plugin and download directories must be removed: %v", entries)
	}
	// .terragrunt-cache created by tfpal is removed.
	if _, err := os.Stat(filepath.Join(dir, ".terragrunt-cache")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf(".terragrunt-cache created by tfpal must be removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".terraform")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf(".terraform must not be created in the working directory: %v", err)
	}
}

// assertTGCommands checks the commands and the flags of Terragrunt.
// The temporary download directory must be in .terragrunt-cache of dir,
// so that aqua finds its configuration from the directory where Terragrunt runs terraform.
func assertTGCommands(t *testing.T, calls []*tgCall, dir string, want []string) {
	t.Helper()
	got := make([]string, len(calls))
	for i, c := range calls {
		got[i] = strings.Join(c.args, " ")
		if c.name != "terragrunt" {
			t.Errorf("the command must be terragrunt: %s", c.name)
		}
		if filepath.Dir(c.downloadDir) != filepath.Join(dir, ".terragrunt-cache") || !filepath.IsAbs(c.downloadDir) || c.downloadDir != calls[0].downloadDir {
			t.Errorf("the temporary download directory must be used: %s", c.downloadDir)
		}
		// init doesn't disable the auto-init, so that Terragrunt initializes the units of dependency blocks.
		if wantNoAutoInit := c.args[0] != "init"; c.noAutoInit != wantNoAutoInit {
			t.Errorf("--no-auto-init of %s must be %t", got[i], wantNoAutoInit)
		}
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Error(diff)
	}
}

func TestRun_terragrunt(t *testing.T) { //nolint:funlen,maintidx,gocognit,cyclop,gocyclo
	t.Parallel()
	t.Run("creates the lock file of Terraform", func(t *testing.T) {
		t.Parallel()
		for name, existing := range map[string]string{
			"without a lock file":     "",
			"with an old lock file":   strings.Replace(expectedLock, "3.3.0", "3.2.3", 1),
			"with a header only lock": headerOnlyLock,
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				dir := t.TempDir()
				if existing != "" {
					writeLock(t, dir, existing)
				}
				exec := &tgExecutor{t: t, version: "Terraform v1.17.3", handlers: map[string]func(*tgCall, int) (*command.Result, error){
					"init": tgInit,
					"providers": func(*tgCall, int) (*command.Result, error) {
						return &command.Result{Stdout: providersOutput}, nil
					},
				}}
				ctrl, tempDir := newController(t, exec)
				results := ctrl.Run(t.Context(), tgParam(dir))
				want := []*lock.DirResult{{Dir: dir, LockFile: filepath.Join(dir, ".terraform.lock.hcl"), Updated: true, Errors: []string{}}}
				if existing != "" {
					// The selected version in the existing lock file is kept.
					want[0].Updated = existing != expectedLock
				}
				if diff := cmp.Diff(want, results); diff != "" {
					t.Fatal(diff)
				}
				got, _ := readLock(t, dir)
				wantLock := expectedLock
				if strings.Contains(existing, "3.2.3") {
					wantLock = strings.NewReplacer(`"3.3.0"`, `"3.2.3"`, "h1:330", "h1:323", "zh:330", "zh:323").Replace(expectedLock)
				}
				if diff := cmp.Diff(wantLock, got); diff != "" {
					t.Fatal(diff)
				}
				assertTGCleaned(t, dir, tempDir)
				assertTGCommands(t, exec.calls, dir, []string{"version", "init -input=false -plugin-dir=" + exec.calls[1].args[2][len("-plugin-dir="):], "providers"})
				if !strings.HasPrefix(exec.calls[1].args[2], "-plugin-dir="+tempDir) {
					t.Errorf("init must use the empty plugin directory: %v", exec.calls[1].args)
				}
				for _, c := range exec.calls[1:] {
					// Otherwise Terragrunt would use the lock file of the module given by terraform { source }.
					if !c.lockExists || c.lock != headerOnlyLock {
						t.Errorf("the lock file without providers must be in the directory while %v: %q", c.args, c.lock)
					}
				}
			})
		}
	})

	t.Run("removes .terraform/plugin_path in the directory with Terragrunt running in place", func(t *testing.T) {
		t.Parallel()
		// Terragrunt older than v1.0.0 runs the commands in the directory itself without terraform { source }.
		dir := t.TempDir()
		exec := &tgExecutor{t: t, version: "Terraform v1.17.3", handlers: map[string]func(*tgCall, int) (*command.Result, error){
			"init": func(_ *tgCall, n int) (*command.Result, error) {
				return initCreatingPluginPath(dir, []string{"-plugin-dir=x"}, n)
			},
			"providers": func(*tgCall, int) (*command.Result, error) {
				return &command.Result{Stdout: providersOutput}, nil
			},
		}}
		ctrl, tempDir := newController(t, exec)
		results := ctrl.Run(t.Context(), tgParam(dir))
		if !results[0].Updated || len(results[0].Errors) != 0 {
			t.Fatalf("unexpected result: %+v", results[0])
		}
		assertCleaned(t, dir, tempDir)
	})

	t.Run("keeps .terragrunt-cache of the user", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		cached := filepath.Join(dir, ".terragrunt-cache", "hash1", "main.tf")
		if err := os.MkdirAll(filepath.Dir(cached), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(cached, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		exec := &tgExecutor{t: t, version: "Terraform v1.17.3", handlers: map[string]func(*tgCall, int) (*command.Result, error){
			"init": tgInit,
			"providers": func(*tgCall, int) (*command.Result, error) {
				return &command.Result{Stdout: providersOutput}, nil
			},
		}}
		ctrl, _ := newController(t, exec)
		results := ctrl.Run(t.Context(), tgParam(dir))
		if !results[0].Updated || len(results[0].Errors) != 0 {
			t.Fatalf("unexpected result: %+v", results[0])
		}
		entries, err := os.ReadDir(filepath.Join(dir, ".terragrunt-cache"))
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 || entries[0].Name() != "hash1" {
			t.Errorf("only the temporary download directory must be removed from .terragrunt-cache: %v", entries)
		}
	})

	t.Run("creates the lock file of OpenTofu", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		exec := &tgExecutor{t: t, version: "OpenTofu v1.13.11", handlers: map[string]func(*tgCall, int) (*command.Result, error){
			"init": tgInit,
			"providers": func(*tgCall, int) (*command.Result, error) {
				return &command.Result{Stdout: tofuProvidersOutput}, nil
			},
		}}
		ctrl, tempDir := newController(t, exec)
		param := tgParam(dir)
		param.Lock.Providers[0].Provider = tofuNullAddr
		results := ctrl.Run(t.Context(), param)
		if !results[0].Updated || len(results[0].Errors) != 0 {
			t.Fatalf("unexpected result: %+v", results[0])
		}
		got, _ := readLock(t, dir)
		if diff := cmp.Diff(tofuExpectedLock, got); diff != "" {
			t.Fatal(diff)
		}
		for _, c := range exec.calls[1:] {
			if c.lock != tofuHeaderOnlyLock {
				t.Errorf("the lock file of OpenTofu without providers must be in the directory while %v: %q", c.args, c.lock)
			}
		}
		assertTGCleaned(t, dir, tempDir)
	})

	t.Run("normalizes the providers in the state with OpenTofu", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		exec := &tgExecutor{t: t, version: "OpenTofu v1.13.11", handlers: map[string]func(*tgCall, int) (*command.Result, error){
			"init": tgInit,
			"providers": func(*tgCall, int) (*command.Result, error) {
				return &command.Result{Stdout: tofuProvidersOutput + `
Providers required by state:

    provider[registry.terraform.io/hashicorp/null]
`}, nil
			},
		}}
		ctrl, _ := newController(t, exec)
		param := tgParam(dir)
		param.Lock.Providers[0].Provider = tofuNullAddr
		results := ctrl.Run(t.Context(), param)
		if !results[0].Updated || len(results[0].Errors) != 0 {
			t.Fatalf("unexpected result: %+v", results[0])
		}
	})

	t.Run("fails if the tool can't be detected", func(t *testing.T) {
		t.Parallel()
		for name, tt := range map[string]struct {
			version  string
			exitCode int
		}{
			"Terragrunt without run": {version: `Terraform has no command named "run".`, exitCode: 1},
			"unknown output":         {version: "foo v1.0.0"},
			"failure":                {version: "Terraform v1.17.3", exitCode: 1},
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				dir := t.TempDir()
				writeLock(t, dir, expectedLock)
				exec := &tgExecutor{t: t, version: tt.version, versionExitCode: tt.exitCode}
				ctrl, tempDir := newController(t, exec)
				results := ctrl.Run(t.Context(), tgParam(dir))
				if results[0].Updated || len(results[0].Errors) != 1 {
					t.Fatalf("unexpected result: %+v", results[0])
				}
				for _, s := range []string{"Terragrunt v0.73.0 or later is required", "TG_EXPERIMENT=cli-redesign", tt.version} {
					if !strings.Contains(results[0].Errors[0], s) {
						t.Errorf("the error must contain %q: %s", s, results[0].Errors[0])
					}
				}
				if len(exec.calls) != 1 {
					t.Errorf("only version must be run: %d calls", len(exec.calls))
				}
				if got, _ := readLock(t, dir); got != expectedLock {
					t.Fatalf("the lock file must be kept: %q", got)
				}
				assertTGCleaned(t, dir, tempDir)
			})
		}
	})

	t.Run("restores the lock file if listing fails", func(t *testing.T) {
		t.Parallel()
		for name, existing := range map[string]string{
			"without a lock file": "",
			"with a lock file":    expectedLock,
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				dir := t.TempDir()
				if existing != "" {
					writeLock(t, dir, existing)
				}
				exec := &tgExecutor{t: t, version: "OpenTofu v1.13.11", handlers: map[string]func(*tgCall, int) (*command.Result, error){
					"init": tgInit,
					"providers": func(*tgCall, int) (*command.Result, error) {
						return &command.Result{ExitCode: 1, Stderr: "Module not installed"}, nil
					},
				}}
				ctrl, tempDir := newController(t, exec)
				results := ctrl.Run(t.Context(), tgParam(dir))
				if results[0].Updated || len(results[0].Errors) != 1 {
					t.Fatalf("unexpected result: %+v", results[0])
				}
				for _, s := range []string{"failed to list required providers", "terragrunt providers output:\nModule not installed"} {
					if !strings.Contains(results[0].Errors[0], s) {
						t.Errorf("the error must contain %q: %s", s, results[0].Errors[0])
					}
				}
				// The fallback is only for Terraform.
				if len(exec.calls) != 3 {
					t.Errorf("unexpected calls: %d", len(exec.calls))
				}
				got, ok := readLock(t, dir)
				if got != existing || ok != (existing != "") {
					t.Fatalf("the lock file must be restored: %q", got)
				}
				assertTGCleaned(t, dir, tempDir)
			})
		}
	})

	t.Run("initializes the backend with the allowed providers if providers fails with Terraform", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		exec := &tgExecutor{t: t, version: "Terraform v1.15.6", handlers: map[string]func(*tgCall, int) (*command.Result, error){
			"init -input=false -json": func(c *tgCall, n int) (*command.Result, error) {
				if _, err := tgInit(c, n); err != nil {
					return nil, err
				}
				return &command.Result{ExitCode: 1, Stdout: `{"@message":"Finding matching versions for provider: hashicorp/null, version_constraint: \"~> 3.2\""}` + "\n"}, nil
			},
			"init -input=false -lockfile=readonly": func(*tgCall, int) (*command.Result, error) {
				return &command.Result{}, nil
			},
			"init": tgInit,
			"providers": func(_ *tgCall, n int) (*command.Result, error) {
				if n == 1 {
					return &command.Result{ExitCode: 1, Stderr: "Backend initialization required"}, nil
				}
				return &command.Result{Stdout: providersOutput}, nil
			},
		}}
		ctrl, tempDir := newController(t, exec)
		results := ctrl.Run(t.Context(), tgParam(dir))
		if !results[0].Updated || len(results[0].Errors) != 0 {
			t.Fatalf("unexpected result: %+v", results[0])
		}
		got, _ := readLock(t, dir)
		if diff := cmp.Diff(expectedLock, got); diff != "" {
			t.Fatal(diff)
		}
		cmds := make([]string, len(exec.calls))
		for i, c := range exec.calls {
			cmds[i] = c.args[0] + ":" + c.args[len(c.args)-1]
			switch {
			case slices.Contains(c.args, "-lockfile=readonly"):
				if c.pluginPathExists {
					t.Error("the readonly init must not use the empty plugin directory")
				}
				if !strings.Contains(c.lock, nullAddr) {
					t.Errorf("the readonly init must run with the allowed providers: %q", c.lock)
				}
			case c.args[0] != "version" && c.lock != headerOnlyLock:
				t.Errorf("the lock file without providers must be in the directory while %v: %q", c.args, c.lock)
			}
		}
		if len(cmds) != 6 || cmds[4] != "init:-lockfile=readonly" || cmds[5] != "providers:providers" {
			t.Errorf("unexpected commands: %v", cmds)
		}
		assertTGCleaned(t, dir, tempDir)
	})
}

func TestRun_terragruntCheck(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeLock(t, dir, expectedLock)
	exec := &tgExecutor{t: t}
	ctrl, _ := newController(t, exec)
	param := tgParam(dir)
	param.Check = true
	results := ctrl.Run(t.Context(), param)
	if len(results[0].Errors) != 0 || len(exec.calls) != 0 {
		t.Fatalf("--check must not run terragrunt: %+v %d", results[0], len(exec.calls))
	}
}
