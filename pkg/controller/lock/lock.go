// Package lock generates and checks .terraform.lock.hcl from the central provider allowlist lock file.
// It is a port of the provider allowlist part of tfaction's terraform-init action,
// except the final `init -lockfile=readonly`, which the caller runs.
package lock

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/suzuki-shunsuke/tfpal/pkg/allowlist"
	"github.com/suzuki-shunsuke/tfpal/pkg/command"
)

// LockHCL is the name of the dependency lock file.
const LockHCL = ".terraform.lock.hcl"

const filePermission = 0o644

// TFCommandTerragrunt is the value of Param.TFCommand to run terraform or tofu through Terragrunt.
const TFCommandTerragrunt = "terragrunt"

// Param is the input of Run.
type Param struct {
	// TFCommand is terraform, tofu, or terragrunt. It isn't used if Check is true.
	// With terragrunt, whether Terragrunt runs Terraform or OpenTofu is detected in each directory.
	TFCommand string
	// Check only checks .terraform.lock.hcl without running terraform.
	Check bool
	// Upgrade selects the latest allowed version of each provider regardless of the versions in the existing .terraform.lock.hcl.
	// It is set by tfpal update. It isn't used if Check is true.
	Upgrade bool
	// Filter selects the providers which tfpal update updates. nil means all providers.
	// The other providers keep the versions in the existing .terraform.lock.hcl like tfpal lock.
	// It is used only if Upgrade is true.
	Filter *ProviderFilter
	// MaxUpdate limits how far tfpal update moves the selected providers from the versions in the existing .terraform.lock.hcl.
	// The zero value doesn't limit it. It is used only if Upgrade is true.
	MaxUpdate allowlist.UpdateLevel
	// Lock is the central provider allowlist lock file.
	Lock *allowlist.LockFile
	// LockName is the name of the central provider allowlist lock file, used in messages.
	LockName string
	// Dirs is the directories to process.
	Dirs []string
	// Getenv gets an environment variable.
	Getenv func(string) string
}

// DirResult is the result of a directory.
type DirResult struct {
	Dir      string   `json:"dir"`
	LockFile string   `json:"lock_file"`
	Updated  bool     `json:"updated"`
	Errors   []string `json:"errors"`
	// Title describes Errors in the text output.
	Title string `json:"-"`
}

// command returns the tfpal command running the controller, used in messages.
func (p *Param) command() string {
	if p.Upgrade {
		return "tfpal update"
	}
	return "tfpal lock"
}

// Controller generates and checks .terraform.lock.hcl.
type Controller struct {
	Executor command.Executor
	Logger   *slog.Logger
	// TempDir is the directory where temporary directories are created. Empty means os.TempDir().
	TempDir string
}

// Run processes the directories in order.
// A failure in a directory doesn't stop the following directories.
// If the context is canceled, the remaining directories aren't processed.
func (c *Controller) Run(ctx context.Context, param *Param) []*DirResult {
	results := make([]*DirResult, 0, len(param.Dirs))
	for _, dir := range param.Dirs {
		if ctx.Err() != nil {
			break
		}
		result := &DirResult{
			Dir:      dir,
			LockFile: filepath.Join(dir, LockHCL),
			Errors:   []string{},
		}
		if param.Check {
			c.check(param, result)
		} else {
			c.generate(ctx, param, result)
		}
		results = append(results, result)
	}
	return results
}

// brokenSymlinkError is returned by readFile if the lock file is a symbolic link but no file exists at the end of the link.
// It isn't treated as a missing lock file, because the link would be replaced with a regular file
// and the check would pass.
type brokenSymlinkError struct {
	path string
	// target is the content of the symbolic link. It is empty if it can't be read.
	target string
	// command is the tfpal command to run again, e.g. "tfpal lock".
	command string
}

func (e *brokenSymlinkError) Error() string {
	link := "a symbolic link"
	if e.target != "" {
		link += " to " + e.target
	}
	return fmt.Sprintf("%s is %s, but no file exists at the end of the link. Fix the symbolic link, or remove it and run %s again", e.path, link, e.command)
}

// readFile reads the lock file.
// It returns false if the lock file doesn't exist.
// If the lock file is a broken symbolic link, it returns *brokenSymlinkError.
func readFile(p string) (string, bool, error) {
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, checkBrokenSymlink(p, err)
	}
	if err != nil {
		return "", false, err //nolint:wrapcheck
	}
	return string(b), true, nil
}

// checkBrokenSymlink checks whether the path which can't be read because of fs.ErrNotExist is a broken symbolic link.
// readErr is the error of reading the path.
// It returns nil if the path doesn't exist.
func checkBrokenSymlink(p string, readErr error) error {
	fi, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err //nolint:wrapcheck
	}
	if fi.Mode()&fs.ModeSymlink == 0 {
		// The path is replaced after it is read.
		return readErr
	}
	target, err := os.Readlink(p)
	if err != nil {
		target = ""
	}
	return &brokenSymlinkError{path: p, target: target}
}

// readErrorMessage returns the error message of readFile.
// command is the tfpal command which the message tells to run again.
func readErrorMessage(p, command string, err error) string {
	if bErr, ok := errors.AsType[*brokenSymlinkError](err); ok {
		bErr.command = command
		return bErr.Error()
	}
	return fmt.Sprintf("read %s: %s", p, err)
}

// check checks .terraform.lock.hcl only with the central lock file.
// It doesn't run terraform and doesn't touch .terraform.
func (c *Controller) check(param *Param, result *DirResult) {
	content, exists, err := readFile(result.LockFile)
	if err != nil {
		result.Errors = append(result.Errors, readErrorMessage(result.LockFile, param.command(), err))
		return
	}
	if !exists {
		// --check can't tell whether providers are required without running terraform.
		// If they are, the following `terraform init -lockfile=readonly` fails.
		c.Logger.Info(result.LockFile + " doesn't exist, so it isn't checked")
		return
	}
	locked, err := allowlist.ParseLockHCL([]byte(content), result.LockFile)
	if err != nil {
		result.Errors = append(result.Errors, err.Error())
		return
	}
	if errs := allowlist.CheckExistingLock(locked, param.Lock); len(errs) > 0 {
		result.Title = fmt.Sprintf("%s doesn't satisfy the provider allowlist (%s). Update it by tfpal lock without --check", result.LockFile, param.LockName)
		result.Errors = append(result.Errors, errs...)
		return
	}
	c.Logger.Info(result.LockFile+" satisfies the provider allowlist", "allowlist_lock_file", param.LockName)
}

// generate generates .terraform.lock.hcl from the central lock file and the requirements of the configuration and the state.
// It is run by tfpal lock without --check and by tfpal update.
func (c *Controller) generate(ctx context.Context, param *Param, result *DirResult) {
	current, exists, err := readFile(result.LockFile)
	if err != nil {
		result.Errors = append(result.Errors, readErrorMessage(result.LockFile, param.command(), err))
		return
	}
	sel := c.selection(param, current, result.LockFile, exists)
	lr := &lister{
		ctrl:      c,
		param:     param,
		dir:       result.Dir,
		lockFile:  result.LockFile,
		exists:    exists,
		selection: sel,
		tool:      param.TFCommand,
	}
	requirements, errs := lr.list(ctx)
	if len(errs) > 0 {
		result.Title = lr.title
		if result.Title == "" {
			result.Title = "failed to list the providers required by " + result.Dir
		}
		result.Errors = append(result.Errors, errs...)
		return
	}
	if param.Upgrade && param.Filter != nil {
		param.Filter.Record(requiredProviders(requirements))
	}
	providers, reports, errs := allowlist.SelectVersions(requirements, param.Lock, sel)
	if len(errs) > 0 {
		result.Title = allowlistErrorTitle(result.Dir, param.LockName)
		result.Errors = append(result.Errors, errs...)
		return
	}
	c.write(param, result, lr.tool, providers, current, exists)
	if len(result.Errors) == 0 {
		c.warnBaseNotCandidates(param, result, reports)
	}
}

// warnBaseNotCandidates warns about the providers whose base versions of --max-update aren't candidates.
func (c *Controller) warnBaseNotCandidates(param *Param, result *DirResult, reports []*allowlist.BaseNotCandidate) {
	for _, r := range reports {
		reason := "it doesn't satisfy the version constraints"
		if r.NotAllowed {
			reason = "it isn't allowed by the provider allowlist"
		}
		msg := fmt.Sprintf("%s %s in %s isn't a candidate because %s, so %s is selected in the range of --max-update %s",
			r.Provider, r.BaseVersion, result.LockFile, reason, r.Selected, param.MaxUpdate)
		if r.BeyondRange {
			msg = fmt.Sprintf("%s %s in %s isn't a candidate because %s, and no candidate is in the range of --max-update %s, so %s is selected beyond the range",
				r.Provider, r.BaseVersion, result.LockFile, reason, param.MaxUpdate, r.Selected)
		}
		c.Logger.Warn(msg, "dir", result.Dir, "provider", r.Provider, "base_version", r.BaseVersion, "selected_version", r.Selected)
	}
}

// selection returns how the versions are selected from the existing lock file.
// tfpal lock keeps all the versions in it.
// tfpal update keeps the versions of the providers which --include and --exclude don't select,
// and uses the versions of the selected providers as the base versions of --max-update.
// The lock file is parsed only if it is needed:
// tfpal update without --include, --exclude, and --max-update minor or patch doesn't parse it.
func (c *Controller) selection(param *Param, current, lockFile string, exists bool) *allowlist.Selection {
	sel := &allowlist.Selection{MaxUpdate: param.MaxUpdate}
	if !param.Upgrade {
		sel.MaxUpdate = allowlist.UpdateMajor
	}
	if !exists || (param.Upgrade && param.Filter == nil && sel.MaxUpdate == allowlist.UpdateMajor) {
		return sel
	}
	existing := c.parseExisting(current, lockFile)
	if !param.Upgrade {
		sel.Keep = existing
		return sel
	}
	selected, kept := splitSelected(param.Filter, existing)
	sel.Keep = kept
	if sel.MaxUpdate != allowlist.UpdateMajor {
		sel.Base = selected
	}
	return sel
}

// splitSelected splits the providers into those which the filter selects and the others.
// A nil filter selects all providers.
func splitSelected(filter *ProviderFilter, providers []*allowlist.LockedHCLProvider) ([]*allowlist.LockedHCLProvider, []*allowlist.LockedHCLProvider) {
	if filter == nil {
		return providers, nil
	}
	var selected, others []*allowlist.LockedHCLProvider
	for _, p := range providers {
		if filter.Selected(p.Provider) {
			selected = append(selected, p)
		} else {
			others = append(others, p)
		}
	}
	return selected, others
}

// requiredProviders returns the addresses of the required providers except builtin providers.
func requiredProviders(requirements []*allowlist.Requirement) []string {
	addresses := make([]string, 0, len(requirements))
	for _, r := range requirements {
		if !allowlist.IsBuiltin(r.Provider) {
			addresses = append(addresses, r.Provider)
		}
	}
	return addresses
}

// parseExisting parses the existing lock file.
// It is used only to keep the selected versions, so a broken lock file is ignored and regenerated.
func (c *Controller) parseExisting(content, lockFile string) []*allowlist.LockedHCLProvider {
	existing, err := allowlist.ParseLockHCL([]byte(content), lockFile)
	if err != nil {
		c.Logger.Warn("ignore the existing lock file because it can't be parsed", "lock_file", lockFile, "error", err)
		return nil
	}
	return existing
}

// write writes .terraform.lock.hcl if it differs from the providers.
// tool is terraform or tofu, which runs the configuration.
func (c *Controller) write(param *Param, result *DirResult, tool string, providers []*allowlist.LockedHCLProvider, current string, exists bool) {
	if len(providers) == 0 && !exists {
		// Like terraform init, don't create a lock file without providers.
		// An existing lock file is kept and rewritten like terraform init does.
		c.Logger.Info("no provider is required, so " + result.LockFile + " isn't created")
		return
	}
	content := allowlist.RenderLockHCL(tool, providers)
	if exists && content == current {
		c.Logger.Info(result.LockFile+" satisfies the provider allowlist", "allowlist_lock_file", param.LockName)
		return
	}
	if err := os.WriteFile(result.LockFile, []byte(content), filePermission); err != nil { //nolint:gosec // G306: the lock file is committed and has no secret, so it is readable like the other files
		result.Errors = append(result.Errors, fmt.Sprintf("write %s: %s", result.LockFile, err))
		return
	}
	result.Updated = true
	c.Logger.Warn(result.LockFile+" is updated from the provider allowlist", "allowlist_lock_file", param.LockName)
}

func allowlistErrorTitle(dir, lockName string) string {
	return fmt.Sprintf("The providers of %s don't satisfy the provider allowlist (%s)", dir, lockName)
}
