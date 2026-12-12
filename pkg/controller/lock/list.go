package lock

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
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
	// existing is the parsed providers of the existing .terraform.lock.hcl.
	existing  []*allowlist.LockedHCLProvider
	pluginDir string
	// moved is true if the lock file is moved aside.
	moved bool
	// title describes the errors returned by list.
	title string
}

func (lr *lister) exec(ctx context.Context, args ...string) (*command.Result, error) {
	return lr.ctrl.Executor.Exec(ctx, lr.param.TFCommand, &command.Param{ //nolint:wrapcheck
		Dir:  lr.dir,
		Args: args,
	})
}

// removePluginPath removes .terraform/plugin_path so that the following init doesn't use the empty plugin directory.
func (lr *lister) removePluginPath() error {
	if err := os.Remove(filepath.Join(lr.dir, ".terraform", "plugin_path")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove .terraform/plugin_path: %w", err)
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
	// Remove the lock file written by the fallback of Terraform v1.15.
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
	if lr.pluginDir != "" {
		if err := os.RemoveAll(lr.pluginDir); err != nil {
			errs = append(errs, "remove the temporary plugin directory: "+err.Error())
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
func (lr *lister) list(ctx context.Context) (requirements []*allowlist.Requirement, errs []string) {
	defer func() {
		errs = append(errs, lr.cleanup()...)
		if len(errs) > 0 {
			requirements = nil
		}
	}()
	// A backup left by a killed tfpal may be the only copy of the lock file.
	if _, err := os.Lstat(lr.backupFile()); err == nil {
		return nil, []string{lr.backupFile() + " exists. It may be left by tfpal killed while listing providers. Restore it to " + lr.lockFile + " or remove it"}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, []string{fmt.Sprintf("check %s: %s", lr.backupFile(), err)}
	}
	pluginDir, err := os.MkdirTemp(lr.ctrl.TempDir, "tfpal-empty-plugin-dir-")
	if err != nil {
		return nil, []string{"create a temporary plugin directory: " + err.Error()}
	}
	lr.pluginDir = pluginDir
	if lr.exists {
		// The lock file is renamed instead of being removed and written again,
		// so that a symbolic link and the file mode are kept.
		if err := os.Rename(lr.lockFile, lr.backupFile()); err != nil {
			return nil, []string{fmt.Sprintf("move %s aside: %s", lr.lockFile, err)}
		}
		lr.moved = true
	}
	initResult, err := lr.exec(ctx, "init", "-input=false", "-plugin-dir="+pluginDir)
	if err != nil {
		return nil, []string{err.Error()}
	}
	result, errs := lr.providers(ctx, initResult.Output())
	if len(errs) > 0 {
		return nil, errs
	}
	requirements = allowlist.ParseProviders(result.Stdout)
	if lr.param.TFCommand == "tofu" {
		requirements = allowlist.NormalizeForOpenTofu(requirements, lr.param.Getenv("OPENTOFU_STATEFILE_PROVIDER_ADDRESS_TRANSLATION") == "0")
	}
	return requirements, nil
}

// providers runs `providers`.
// If it fails with Terraform, it initializes the backend with the allowed providers and runs `providers` again.
func (lr *lister) providers(ctx context.Context, initOutput string) (*command.Result, []string) {
	result, err := lr.exec(ctx, "providers")
	if err != nil {
		return nil, []string{err.Error()}
	}
	if result.ExitCode != 0 && lr.param.TFCommand == "terraform" {
		if err := lr.removePluginPath(); err != nil {
			return nil, []string{err.Error()}
		}
		output, errs := lr.initBackendWithAllowedProviders(ctx)
		if len(errs) > 0 {
			return nil, errs
		}
		initOutput += output
		result, err = lr.exec(ctx, "providers")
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
	jsonResult, err := lr.exec(ctx, "init", "-input=false", "-json", "-plugin-dir="+lr.pluginDir)
	if err != nil {
		return "", []string{err.Error()}
	}
	if err := lr.removePluginPath(); err != nil {
		return "", []string{err.Error()}
	}
	providers, errs := allowlist.CheckRequirements(allowlist.ParseInitJSON(jsonResult.Stdout), lr.param.Lock, lr.existing)
	if len(errs) > 0 {
		lr.title = allowlistErrorTitle(lr.dir, lr.param.LockName)
		return "", errs
	}
	if err := os.WriteFile(lr.lockFile, []byte(allowlist.RenderLockHCL(lr.param.TFCommand, providers)), filePermission); err != nil { //nolint:gosec // G306: the lock file is committed and has no secret, so it is readable like the other files
		return "", []string{fmt.Sprintf("write %s: %s", lr.lockFile, err)}
	}
	result, err := lr.exec(ctx, "init", "-input=false", "-lockfile=readonly")
	// `providers` fails if the locked providers aren't installed.
	if rmErr := lr.removeLockFile(); rmErr != nil {
		return "", []string{rmErr.Error()}
	}
	if err != nil {
		return "", []string{err.Error()}
	}
	return strings.Join([]string{jsonResult.Output(), result.Output()}, ""), nil
}
