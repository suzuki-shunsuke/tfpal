// Package generate generates tf-provider-allowlist-lock.yaml from tf-provider-allowlist.yaml.
// It is a port of tfaction's generate-provider-lock action.
package generate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/suzuki-shunsuke/tfpal/pkg/allowlist"
	"github.com/suzuki-shunsuke/tfpal/pkg/command"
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

const (
	filePermission     = 0o644
	tempFilePermission = 0o600
)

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

type platformHashes struct {
	// The h1: hash of the platform
	h1 string
	// The zh: hashes of all platforms
	zh []string
}

// lockVersion locks a provider version.
// The hashes of platforms which are already in the lock file are kept as they are,
// and the h1: hashes of the other platforms are got.
// The h1: hashes of platforms which aren't in the platforms anymore are removed.
// zh: hashes got from the registry must include the existing zh: hashes:
// a missing zh: hash means the package of a platform was replaced or removed after the version was added.
func (c *Controller) lockVersion(ctx context.Context, param *Param, provider, version string, platforms []string, existing *allowlist.LockedVersion) (*allowlist.LockedVersion, error) {
	h1 := map[string]string{}
	var missing []string
	for _, platform := range platforms {
		if existing != nil {
			if hash, ok := existing.H1[platform]; ok {
				h1[platform] = hash
				continue
			}
		}
		missing = append(missing, platform)
	}
	if existing != nil && len(missing) == 0 {
		return &allowlist.LockedVersion{Version: version, ZH: existing.ZH, H1: h1}, nil
	}

	zh, err := c.fetchMissing(ctx, param, provider, version, missing, h1)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return &allowlist.LockedVersion{Version: version, ZH: zh, H1: h1}, nil
	}
	merged, err := mergeZH(param, provider, version, existing.ZH, zh)
	if err != nil {
		return nil, err
	}
	return &allowlist.LockedVersion{Version: version, ZH: merged, H1: h1}, nil
}

// fetchMissing gets the hashes of the platforms, sets the h1: hashes to h1, and returns the zh: hashes.
func (c *Controller) fetchMissing(ctx context.Context, param *Param, provider, version string, platforms []string, h1 map[string]string) ([]string, error) {
	var errs []string
	var fetchedZH [][]string
	for _, platform := range platforms {
		hashes, err := c.lockProvider(ctx, param, provider, version, platform)
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		h1[platform] = hashes.h1
		fetchedZH = append(fetchedZH, hashes.zh)
	}
	if len(errs) > 0 {
		return nil, errors.New(strings.Join(errs, "\n"))
	}
	zh := fetchedZH[0]
	for _, z := range fetchedZH[1:] {
		if !sameSet(z, zh) {
			return nil, fmt.Errorf("the zh: hashes of %s %s got from the registry differ between platforms. Run tfpal generate again", provider, version)
		}
	}
	if zh == nil {
		zh = []string{}
	}
	return zh, nil
}

// mergeZH returns the union of the existing and fetched zh: hashes.
// It fails if an existing zh: hash isn't fetched.
func mergeZH(param *Param, provider, version string, existing, fetched []string) ([]string, error) {
	var removed []string
	for _, h := range existing {
		if !slices.Contains(fetched, h) {
			removed = append(removed, h)
		}
	}
	if len(removed) > 0 {
		return nil, fmt.Errorf("the zh: hashes of %s %s in %s aren't in the registry anymore: %s. The package of a platform may have been replaced or removed in the registry. If you trust the current packages, remove the version from %s to get all hashes again",
			provider, version, param.LockFile, strings.Join(removed, ", "), param.LockFile)
	}
	merged := slices.Clone(existing)
	for _, h := range fetched {
		if !slices.Contains(merged, h) {
			merged = append(merged, h)
		}
	}
	return merged, nil
}

func sameSet(a, b []string) bool {
	for _, x := range a {
		if !slices.Contains(b, x) {
			return false
		}
	}
	for _, x := range b {
		if !slices.Contains(a, x) {
			return false
		}
	}
	return true
}

// lockProvider gets the hashes of a provider version for a platform by `providers lock` in a temporary root module.
// `providers lock` is run per platform because the h1: hashes in .terraform.lock.hcl don't say which platform they belong to.
// The command runs in the current directory so that the version of terraform or tofu
// is resolved there (e.g. by aqua), and the temporary directory is passed by -chdir.
func (c *Controller) lockProvider(ctx context.Context, param *Param, provider, version, platform string) (*platformHashes, error) {
	dir, err := os.MkdirTemp(c.TempDir, "tfpal-generate-")
	if err != nil {
		return nil, fmt.Errorf("create a temporary directory: %w", err)
	}
	defer func() {
		if err := os.RemoveAll(dir); err != nil {
			c.Logger.Warn("remove a temporary directory", "dir", dir, "error", err)
		}
	}()
	mainTF := fmt.Sprintf(`terraform {
  required_providers {
    %s = {
      source  = "%s"
      version = "%s"
    }
  }
}
`, path.Base(provider), provider, version)
	if err := os.WriteFile(filepath.Join(dir, "main.tf"), []byte(mainTF), tempFilePermission); err != nil {
		return nil, fmt.Errorf("write main.tf: %w", err)
	}
	result, err := c.Executor.Exec(ctx, param.TFCommand, &command.Param{
		Args: []string{"-chdir=" + dir, "providers", "lock", "-platform=" + platform},
	})
	if err != nil {
		return nil, err //nolint:wrapcheck
	}
	if result.ExitCode != 0 {
		return nil, fmt.Errorf("failed to get the hashes of %s %s for the platform %s. The version may not be available for the platform:\n%s",
			provider, version, platform, result.Output())
	}
	h1, zh, err := readGeneratedLock(dir, provider, version, platform)
	if err != nil {
		return nil, err
	}
	if len(h1) == 1 {
		// Terraform writes only the h1: hash of the given platform.
		return &platformHashes{h1: h1[0], zh: zh}, nil
	}
	// OpenTofu writes the h1: hashes of all platforms which the registry returns,
	// so they don't say which is of the given platform.
	// `providers mirror` downloads the package of the platform and writes its h1: hash to the index of the mirror.
	hash, err := c.mirrorH1(ctx, param, dir, provider, version, platform)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(h1, hash) {
		return nil, fmt.Errorf("the h1: hash of %s %s for the platform %s got by providers mirror isn't in the lock file generated by providers lock: %s",
			provider, version, platform, hash)
	}
	return &platformHashes{h1: hash, zh: zh}, nil
}

// readGeneratedLock reads .terraform.lock.hcl generated by `providers lock` and returns the h1: and zh: hashes of the provider.
func readGeneratedLock(dir, provider, version, platform string) ([]string, []string, error) {
	content, err := os.ReadFile(filepath.Join(dir, ".terraform.lock.hcl"))
	if err != nil {
		return nil, nil, fmt.Errorf("read the lock file generated by providers lock: %w", err)
	}
	locked, err := allowlist.ParseLockHCL(content, ".terraform.lock.hcl")
	if err != nil {
		return nil, nil, fmt.Errorf("parse the lock file generated by providers lock: %w", err)
	}
	idx := slices.IndexFunc(locked, func(p *allowlist.LockedHCLProvider) bool { return p.Provider == provider })
	if idx < 0 {
		return nil, nil, fmt.Errorf("the lock file generated by providers lock doesn't contain %s", provider)
	}
	var h1, zh []string
	for _, h := range locked[idx].Hashes {
		switch {
		case strings.HasPrefix(h, "h1:"):
			h1 = append(h1, h)
		case strings.HasPrefix(h, "zh:"):
			zh = append(zh, h)
		}
	}
	if len(h1) == 0 {
		return nil, nil, fmt.Errorf("the lock file generated by providers lock contains no h1: hash of %s %s for the platform %s",
			provider, version, platform)
	}
	return h1, zh, nil
}

// mirrorIndex is the index of a provider version written by `providers mirror`.
// https://developer.hashicorp.com/terraform/internals/provider-network-mirror-protocol#list-available-installation-packages
type mirrorIndex struct {
	Archives map[string]struct {
		Hashes []string `json:"hashes"`
	} `json:"archives"`
}

// mirrorH1 gets the h1: hash of a provider version for a platform by `providers mirror`.
func (c *Controller) mirrorH1(ctx context.Context, param *Param, dir, provider, version, platform string) (string, error) {
	mirrorDir := filepath.Join(dir, "mirror")
	result, err := c.Executor.Exec(ctx, param.TFCommand, &command.Param{
		Args: []string{"-chdir=" + dir, "providers", "mirror", "-platform=" + platform, mirrorDir},
	})
	if err != nil {
		return "", err //nolint:wrapcheck
	}
	if result.ExitCode != 0 {
		return "", fmt.Errorf("failed to get the h1: hash of %s %s for the platform %s by providers mirror:\n%s",
			provider, version, platform, result.Output())
	}
	b, err := os.ReadFile(filepath.Join(mirrorDir, filepath.FromSlash(provider), version+".json"))
	if err != nil {
		return "", fmt.Errorf("read the index written by providers mirror: %w", err)
	}
	index := &mirrorIndex{}
	if err := json.Unmarshal(b, index); err != nil {
		return "", fmt.Errorf("parse the index written by providers mirror: %w", err)
	}
	var h1 []string
	for _, h := range index.Archives[platform].Hashes {
		if strings.HasPrefix(h, "h1:") {
			h1 = append(h1, h)
		}
	}
	if len(h1) != 1 {
		return "", fmt.Errorf("the index written by providers mirror must contain one h1: hash of %s %s for the platform %s, but got %d",
			provider, version, platform, len(h1))
	}
	return h1[0], nil
}
