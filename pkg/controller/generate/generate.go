// Package generate generates tf-provider-allowlist-lock.yaml from tf-provider-allowlist.yaml.
// It is a port of tfaction's generate-provider-lock action.
package generate

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"strings"

	"github.com/suzuki-shunsuke/tfpal/pkg/allowlist"
	"github.com/suzuki-shunsuke/tfpal/pkg/command"
	"github.com/suzuki-shunsuke/tfpal/pkg/fetch"
)

// Param is the input of Run.
type Param struct {
	// AllowlistFile is the path to tf-provider-allowlist.yaml.
	AllowlistFile string
	// LockFile is the path to tf-provider-allowlist-lock.yaml, which is generated.
	LockFile string
	// TFCommand is terraform or tofu.
	TFCommand string
}

// Result is the result of Run.
type Result struct {
	// Updated is true if LockFile is created or updated.
	Updated bool
	// Errors is the error messages.
	Errors []string
}

// Controller generates tf-provider-allowlist-lock.yaml.
type Controller struct {
	Executor command.Executor
	Logger   *slog.Logger
	// TempDir is the directory where temporary directories are created. Empty means os.TempDir().
	TempDir string
}

const filePermission = 0o644

// Run generates the lock file.
// Errors, including the cancellation of the context, are returned in Result.Errors.
func (c *Controller) Run(ctx context.Context, param *Param) *Result {
	result := &Result{Errors: []string{}}
	versions, current, currentContent, err := readFiles(param)
	if err != nil {
		result.Errors = append(result.Errors, err.Error())
		return result
	}

	next := &allowlist.LockFile{Platforms: versions.Platforms, Providers: []*allowlist.LockedProvider{}}
	for _, p := range versions.Providers {
		entry, errs := c.lockAllowedProvider(ctx, param, p, versions.Platforms, current)
		result.Errors = append(result.Errors, errs...)
		if ctx.Err() != nil {
			return result
		}
		if len(entry.Versions) > 0 {
			next.Providers = append(next.Providers, entry)
		}
	}
	if len(result.Errors) > 0 {
		return result
	}

	rendered := allowlist.RenderLockFile(next)
	if currentContent != nil && rendered == *currentContent {
		c.Logger.Info(param.LockFile + " is up to date")
		return result
	}
	if err := os.WriteFile(param.LockFile, []byte(rendered), filePermission); err != nil { //nolint:gosec // G306: the lock file is committed and has no secret, so it is readable like the other files
		result.Errors = append(result.Errors, fmt.Sprintf("write %s: %s", param.LockFile, err))
		return result
	}
	result.Updated = true
	c.Logger.Warn(param.LockFile + " is updated")
	return result
}

// lockAllowedProvider locks the versions of a provider.
func (c *Controller) lockAllowedProvider(ctx context.Context, param *Param, p *allowlist.AllowedProvider, platforms []string, current *allowlist.LockFile) (*allowlist.LockedProvider, []string) {
	entry := &allowlist.LockedProvider{Provider: p.Provider, Versions: []*allowlist.LockedVersion{}}
	var errs []string
	for _, version := range p.Versions {
		if ctx.Err() != nil {
			return entry, append(errs, "canceled: "+ctx.Err().Error())
		}
		v, err := c.lockVersion(ctx, param, p.Provider, version, platforms, allowlist.FindVersion(current, p.Provider, version))
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		entry.Versions = append(entry.Versions, v)
	}
	return entry, errs
}

// readFiles reads the allowlist file and the current lock file.
// currentContent is nil if the lock file doesn't exist.
func readFiles(param *Param) (*allowlist.File, *allowlist.LockFile, *string, error) {
	content, err := os.ReadFile(param.AllowlistFile)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("read %s: %w", param.AllowlistFile, err)
	}
	versions, err := allowlist.ParseAllowlistFile(content, param.AllowlistFile)
	if err != nil {
		return nil, nil, nil, err //nolint:wrapcheck
	}
	b, err := os.ReadFile(param.LockFile)
	if errors.Is(err, fs.ErrNotExist) {
		return versions, &allowlist.LockFile{}, nil, nil
	}
	if err != nil {
		return nil, nil, nil, fmt.Errorf("read %s: %w", param.LockFile, err)
	}
	current, err := allowlist.ParseLockFile(b, param.LockFile)
	if err != nil {
		return nil, nil, nil, err //nolint:wrapcheck
	}
	s := string(b)
	return versions, current, &s, nil
}

// lockVersion locks a provider version by fetch.Fetcher.LockVersion.
// A missing zh: hash means the package of a platform was replaced or removed after the version was added.
func (c *Controller) lockVersion(ctx context.Context, param *Param, provider, version string, platforms []string, existing *allowlist.LockedVersion) (*allowlist.LockedVersion, error) {
	f := &fetch.Fetcher{Executor: c.Executor, Logger: c.Logger, TempDir: c.TempDir, TFCommand: param.TFCommand}
	v, _, err := f.LockVersion(ctx, provider, version, platforms, existing)
	if err == nil {
		return v, nil
	}
	if zhErr, ok := errors.AsType[*fetch.ZHMismatchError](err); ok {
		return nil, fmt.Errorf("the zh: hashes of %s %s in %s aren't in the registry anymore: %s. The package of a platform may have been replaced or removed in the registry. If you trust the current packages, remove the version from %s to get all hashes again",
			provider, version, param.LockFile, strings.Join(zhErr.Removed, ", "), param.LockFile)
	}
	return nil, err //nolint:wrapcheck
}
