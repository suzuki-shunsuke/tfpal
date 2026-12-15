package lock

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/suzuki-shunsuke/tfpal/pkg/allowlist"
	"github.com/suzuki-shunsuke/tfpal/pkg/command"
)

type lister struct {
	ctrl  *Controller
	param *Param
	dir   string
	// lockFile is the path to .terraform.lock.hcl.
	lockFile string
	// exists is true if .terraform.lock.hcl exists.
	exists bool
	// selection is how the versions are selected from the existing .terraform.lock.hcl.
	selection *allowlist.Selection
	pluginDir string
	// downloadDir is the temporary directory passed to Terragrunt's --download-dir.
	// It is an absolute path in .terragrunt-cache of the directory.
	// It is empty unless TFCommand is terragrunt.
	downloadDir string
	// cacheDirCreated is true if tfpal created .terragrunt-cache in the directory for downloadDir.
	cacheDirCreated bool
	// tool is the command which runs the configuration: terraform or tofu.
	// It is TFCommand unless TFCommand is terragrunt, in which case it is detected.
	tool string
	// moved is true if the lock file is moved aside.
	moved bool
	// title describes the errors returned by list.
	title string
}

func (lr *lister) terragrunt() bool {
	return lr.param.TFCommand == TFCommandTerragrunt
}

// exec runs a command of terraform or tofu, writing the output to stderr.
// With Terragrunt, it runs the command through `terragrunt run` in the temporary download directory.
// noAutoInit disables Terragrunt's auto-init, which would install providers without restriction.
// It isn't set for init, so that Terragrunt initializes the units of dependency blocks to read their outputs.
func (lr *lister) exec(ctx context.Context, noAutoInit bool, args ...string) (*command.Result, error) {
	return lr.run(ctx, noAutoInit, false, args...)
}

// execQuiet runs a command like exec, but doesn't write the output unless the debug level is enabled.
// It is used for init run to list providers, whose output usually has errors which are expected,
// such as the failure to install providers from the empty plugin directory.
// The output is reported in the errors if listing fails.
func (lr *lister) execQuiet(ctx context.Context, args ...string) (*command.Result, error) {
	return lr.run(ctx, false, true, args...)
}

func (lr *lister) run(ctx context.Context, noAutoInit, quiet bool, args ...string) (*command.Result, error) {
	if lr.terragrunt() {
		tgArgs := []string{"run", "--tf-forward-stdout", "--download-dir", lr.downloadDir}
		if noAutoInit {
			tgArgs = append(tgArgs, "--no-auto-init")
		}
		args = append(append(tgArgs, "--"), args...)
	}
	return lr.ctrl.Executor.Exec(ctx, lr.param.TFCommand, &command.Param{ //nolint:wrapcheck
		Dir:   lr.dir,
		Args:  args,
		Quiet: quiet,
	})
}

// detectTool detects whether Terragrunt runs Terraform or OpenTofu in the directory from the output of `version`.
// The tool decides the provider addresses and the header of the lock file.
// A wrong detection doesn't allow providers outside the allowlist: the lock file is generated only from the allowlist,
// and `init -lockfile=readonly` verifies the hashes.
func (lr *lister) detectTool(ctx context.Context) error {
	result, err := lr.exec(ctx, true, "version")
	if err != nil {
		return err
	}
	line, _, _ := strings.Cut(strings.TrimSpace(result.Stdout), "\n")
	switch {
	case result.ExitCode != 0:
	case strings.HasPrefix(line, "Terraform v"):
		lr.tool = "terraform"
		return nil
	case strings.HasPrefix(line, "OpenTofu v"):
		lr.tool = "tofu"
		return nil
	}
	return fmt.Errorf("failed to detect whether Terragrunt runs Terraform or OpenTofu from the output of 'terragrunt run -- version'. 'terragrunt run' is required: Terragrunt v0.73.0 or later is required, and v0.74.0 to v0.77.21 require TG_EXPERIMENT=cli-redesign.\nterragrunt output:\n%s", result.Output())
}

// removePluginPath removes .terraform/plugin_path so that the following init doesn't use the empty plugin directory.
// With Terragrunt, .terraform is usually in the temporary download directory,
// but Terragrunt older than v1.0.0 runs the commands in the directory itself if terraform { source } isn't set.
func (lr *lister) removePluginPath() error {
	if lr.terragrunt() {
		if err := lr.removePluginPathInDownloadDir(); err != nil {
			return err
		}
	}
	if err := os.Remove(filepath.Join(lr.dir, ".terraform", "plugin_path")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove .terraform/plugin_path: %w", err)
	}
	return nil
}

func (lr *lister) removePluginPathInDownloadDir() error {
	if lr.downloadDir == "" {
		return nil
	}
	root, err := os.OpenRoot(lr.downloadDir)
	if err != nil {
		return fmt.Errorf("open the temporary download directory: %w", err)
	}
	defer root.Close()
	err = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || d.Name() != "plugin_path" || path.Base(path.Dir(p)) != ".terraform" {
			return nil
		}
		return root.Remove(p)
	})
	if err != nil {
		return fmt.Errorf("remove .terraform/plugin_path in the temporary download directory: %w", err)
	}
	return nil
}

// resetLockFile removes the lock file written by tfpal during the listing.
// With Terragrunt, it writes the lock file without providers instead,
// because Terragrunt would otherwise use .terraform.lock.hcl of the module given by terraform { source }.
func (lr *lister) resetLockFile() error {
	if !lr.terragrunt() {
		return lr.removeLockFile()
	}
	if err := os.WriteFile(lr.lockFile, []byte(allowlist.RenderLockHCL(lr.tool, nil)), filePermission); err != nil { //nolint:gosec // G306: see Controller.write
		return fmt.Errorf("write %s: %w", lr.lockFile, err)
	}
	return nil
}

// backupFile is the path where the lock file is moved aside during the listing.
func (lr *lister) backupFile() string {
	return lr.lockFile + ".tfpal-backup"
}

func (lr *lister) removeLockFile() error {
	if err := os.Remove(lr.lockFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", lr.lockFile, err)
	}
	return nil
}

// cleanup restores .terraform.lock.hcl and removes .terraform/plugin_path and the empty plugin directory.
// It is called whatever the result is, including the cancellation by SIGINT and SIGTERM.
func (lr *lister) cleanup() []string {
	var errs []string
	// Otherwise the following init would also use the empty plugin directory.
	if err := lr.removePluginPath(); err != nil {
		errs = append(errs, err.Error())
	}
	errs = append(errs, lr.restoreLockFile()...)
	return append(errs, lr.removeTempDirs()...)
}

// restoreLockFile restores the lock file moved aside.
func (lr *lister) restoreLockFile() []string {
	var errs []string
	// Remove the lock file written by the fallback of Terraform v1.15, or the lock file without providers written for Terragrunt.
	// If the original lock file isn't moved aside, the path is still the original, so it must not be removed.
	if !lr.exists || lr.moved {
		if err := lr.removeLockFile(); err != nil {
			errs = append(errs, err.Error())
		}
	}
	if lr.moved {
		if err := os.Rename(lr.backupFile(), lr.lockFile); err != nil {
			errs = append(errs, fmt.Sprintf("restore %s: %s", lr.lockFile, err))
		}
	}
	return errs
}

func (lr *lister) removeTempDirs() []string {
	var errs []string
	if lr.pluginDir != "" {
		if err := os.RemoveAll(lr.pluginDir); err != nil {
			errs = append(errs, "remove the temporary plugin directory: "+err.Error())
		}
	}
	if lr.downloadDir != "" {
		if err := os.RemoveAll(lr.downloadDir); err != nil {
			errs = append(errs, "remove the temporary download directory: "+err.Error())
		}
	}
	if lr.cacheDirCreated {
		// Something else may be put in it during the run. It doesn't affect the result, so it is kept.
		if err := os.Remove(lr.cacheDir()); err != nil && !errors.Is(err, fs.ErrNotExist) {
			lr.ctrl.Logger.Warn("keep .terragrunt-cache created by tfpal because it can't be removed", "dir", lr.cacheDir(), "error", err)
		}
	}
	return errs
}

// list lists the providers required by the configuration (including child modules and test files)
// and the state without installing any provider.
// It initializes modules and the backend with an empty plugin directory,
// so init fails to install providers, which is expected.
// The exit code of init isn't used: the other failures of init, such as the failure to get modules
// or to initialize the backend, make the following `providers` fail.
// The lock file is moved aside during this because `providers` fails if the locked providers aren't installed.
// If `providers` fails with Terraform, which happens with some versions of Terraform such as v1.15.6,
// it initializes the backend with the allowed providers and runs `providers` again.
//
// With Terragrunt, the commands are run through `terragrunt run` with a temporary download directory,
// so that the cache of Terragrunt in the directory isn't used and changed.
// A lock file without providers is put in the directory during the listing,
// because Terragrunt would otherwise use .terraform.lock.hcl of the module given by terraform { source }.
func (lr *lister) list(ctx context.Context) (requirements []*allowlist.Requirement, errs []string) {
	defer func() {
		errs = append(errs, lr.cleanup()...)
		if len(errs) > 0 {
			requirements = nil
		}
	}()
	if errs := lr.prepare(ctx); len(errs) > 0 {
		return nil, errs
	}
	initResult, err := lr.execQuiet(ctx, "init", "-input=false", "-plugin-dir="+lr.pluginDir)
	if err != nil {
		return nil, []string{err.Error()}
	}
	result, errs := lr.providers(ctx, initResult.Output())
	if len(errs) > 0 {
		return nil, errs
	}
	requirements = allowlist.ParseProviders(result.Stdout)
	if lr.tool == "tofu" {
		requirements = allowlist.NormalizeForOpenTofu(requirements, lr.param.Getenv("OPENTOFU_STATEFILE_PROVIDER_ADDRESS_TRANSLATION") == "0")
	}
	return requirements, nil
}

// prepareTerragrunt creates the temporary download directory and detects the tool.
func (lr *lister) prepareTerragrunt(ctx context.Context) error {
	cacheDir := lr.cacheDir()
	if err := os.Mkdir(cacheDir, 0o755); err == nil { //nolint:mnd
		lr.cacheDirCreated = true
	} else if !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("create %s: %w", cacheDir, err)
	}
	downloadDir, err := os.MkdirTemp(cacheDir, "tfpal-")
	if err != nil {
		return fmt.Errorf("create a temporary download directory: %w", err)
	}
	// Terragrunt resolves a relative path from the directory.
	downloadDir, err = filepath.Abs(downloadDir)
	if err != nil {
		return fmt.Errorf("get the absolute path of the temporary download directory: %w", err)
	}
	lr.downloadDir = downloadDir
	return lr.detectTool(ctx)
}

// cacheDir is the default download directory of Terragrunt in the directory.
// The temporary download directory is created in it instead of the system's temporary directory,
// so that a tool manager such as aqua finds its configuration from the directory where Terragrunt runs terraform,
// as it does from the directory itself.
// .terragrunt-cache is usually ignored by git, and isn't copied by Terragrunt and searched by tfpal migrate.
func (lr *lister) cacheDir() string {
	return filepath.Join(lr.dir, ".terragrunt-cache")
}

// prepare creates the temporary directories, detects the tool with Terragrunt, and moves the lock file aside.
// The caller must call cleanup whatever the result is.
func (lr *lister) prepare(ctx context.Context) []string {
	// A backup left by a killed tfpal may be the only copy of the lock file.
	if _, err := os.Lstat(lr.backupFile()); err == nil {
		return []string{lr.backupFile() + " exists. It may be left by tfpal killed while listing providers. Restore it to " + lr.lockFile + " or remove it"}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return []string{fmt.Sprintf("check %s: %s", lr.backupFile(), err)}
	}
	pluginDir, err := os.MkdirTemp(lr.ctrl.TempDir, "tfpal-empty-plugin-dir-")
	if err != nil {
		return []string{"create a temporary plugin directory: " + err.Error()}
	}
	lr.pluginDir = pluginDir
	if lr.terragrunt() {
		if err := lr.prepareTerragrunt(ctx); err != nil {
			return []string{err.Error()}
		}
	}
	if lr.exists {
		// The lock file is renamed instead of being removed and written again,
		// so that a symbolic link and the file mode are kept.
		if err := os.Rename(lr.lockFile, lr.backupFile()); err != nil {
			return []string{fmt.Sprintf("move %s aside: %s", lr.lockFile, err)}
		}
		lr.moved = true
	}
	if lr.terragrunt() {
		if err := lr.resetLockFile(); err != nil {
			return []string{err.Error()}
		}
	}
	return nil
}

// providers runs `providers`.
// If it fails with Terraform, it initializes the backend with the allowed providers and runs `providers` again.
func (lr *lister) providers(ctx context.Context, initOutput string) (*command.Result, []string) {
	result, err := lr.exec(ctx, true, "providers")
	if err != nil {
		return nil, []string{err.Error()}
	}
	if result.ExitCode != 0 && lr.tool == "terraform" {
		if err := lr.removePluginPath(); err != nil {
			return nil, []string{err.Error()}
		}
		output, errs := lr.initBackendWithAllowedProviders(ctx)
		if len(errs) > 0 {
			return nil, errs
		}
		initOutput += output
		result, err = lr.exec(ctx, true, "providers")
		if err != nil {
			return nil, []string{err.Error()}
		}
	}
	if result.ExitCode != 0 {
		return nil, []string{fmt.Sprintf("failed to list required providers.\n%s init output:\n%s\n%s providers output:\n%s",
			lr.param.TFCommand, initOutput, lr.param.TFCommand, result.Output())}
	}
	return result, nil
}

// initBackendWithAllowedProviders initializes the backend for `terraform providers` with some versions of Terraform.
// Some versions of Terraform, such as v1.15.6, install the providers required by the configuration before initializing the backend,
// so init with the empty plugin directory doesn't initialize the backend.
// This gets the providers required by the configuration from the output of `init -json`,
// generates .terraform.lock.hcl from the central lock file,
// and runs `init -lockfile=readonly` to install them and initialize the backend.
// Providers only in the state are downloaded by this init because they aren't in the lock file,
// but they aren't run. The init fails then, which is expected.
// It returns the output of the init commands.
func (lr *lister) initBackendWithAllowedProviders(ctx context.Context) (string, []string) {
	jsonResult, err := lr.execQuiet(ctx, "init", "-input=false", "-json", "-plugin-dir="+lr.pluginDir)
	if err != nil {
		return "", []string{err.Error()}
	}
	if err := lr.removePluginPath(); err != nil {
		return "", []string{err.Error()}
	}
	// The reports of --max-update are discarded here. generate warns about them once.
	providers, _, errs := allowlist.SelectVersions(allowlist.ParseInitJSON(jsonResult.Stdout), lr.param.Lock, lr.selection)
	if len(errs) > 0 {
		lr.title = allowlistErrorTitle(lr.dir, lr.param.LockName)
		return "", errs
	}
	if err := os.WriteFile(lr.lockFile, []byte(allowlist.RenderLockHCL(lr.tool, providers)), filePermission); err != nil { //nolint:gosec // G306: the lock file is committed and has no secret, so it is readable like the other files
		return "", []string{fmt.Sprintf("write %s: %s", lr.lockFile, err)}
	}
	result, err := lr.execQuiet(ctx, "init", "-input=false", "-lockfile=readonly")
	// `providers` fails if the locked providers aren't installed.
	if rmErr := lr.resetLockFile(); rmErr != nil {
		return "", []string{rmErr.Error()}
	}
	if err != nil {
		return "", []string{err.Error()}
	}
	return strings.Join([]string{jsonResult.Output(), result.Output()}, ""), nil
}
