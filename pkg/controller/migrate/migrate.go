// Package migrate helps introduce the provider allowlist into an existing monorepo.
// It adds the provider versions used in the existing .terraform.lock.hcl files to tf-provider-allowlist.yaml,
// generates tf-provider-allowlist-lock.yaml in memory in the same way as tfpal generate,
// and reports the existing .terraform.lock.hcl files which `tfpal lock --check` would reject.
package migrate

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/suzuki-shunsuke/tfpal/pkg/allowlist"
	"github.com/suzuki-shunsuke/tfpal/pkg/command"
	"github.com/suzuki-shunsuke/tfpal/pkg/fetch"
)

// LockHCL is the name of the dependency lock file.
const LockHCL = ".terraform.lock.hcl"

const filePermission = 0o644

// The types of issues.
const (
	IssueMismatch        = "mismatch"
	IssueMissingPlatform = "missing_platform"
	IssueUnknownH1       = "unknown_h1"
	IssueOtherPlatform   = "other_platform"
	IssueNoH1            = "no_h1"
	IssueNotChecked      = "not_checked"
)

// CandidatePlatforms is the platforms whose h1: hashes are compared with unknown h1: hashes, in this order.
var CandidatePlatforms = []string{ //nolint:gochecknoglobals
	"linux_amd64",
	"darwin_arm64",
	"darwin_amd64",
	"windows_amd64",
	"linux_arm64",
	"linux_386",
	"linux_arm",
	"windows_386",
	"windows_arm64",
	"freebsd_amd64",
	"freebsd_386",
	"freebsd_arm",
	"freebsd_arm64",
}

// Param is the input of Run.
type Param struct {
	// AllowlistFile is the path to tf-provider-allowlist.yaml, which is created or updated.
	AllowlistFile string
	// LockFile is the path to tf-provider-allowlist-lock.yaml, which is read if it exists and never written.
	LockFile string
	// Platforms is the platforms of a new allowlist file.
	Platforms []string
	// TFCommand is terraform or tofu.
	TFCommand string
	// Dirs is the directories where .terraform.lock.hcl files are searched.
	Dirs []string
}

// Issue is a provider version in .terraform.lock.hcl which `tfpal lock --check` would reject.
type Issue struct {
	Type      string   `json:"type"`
	Provider  string   `json:"provider"`
	Version   string   `json:"version"`
	Hashes    []string `json:"hashes"`
	Platforms []string `json:"platforms"`
	// Messages are the lines of the text output.
	Messages []string `json:"-"`
}

// DirResult is the result of a root module.
type DirResult struct {
	Dir      string   `json:"dir"`
	LockFile string   `json:"lock_file"`
	Issues   []*Issue `json:"issues"`
	Errors   []string `json:"errors"`

	providers []*allowlist.LockedHCLProvider
}

// Result is the result of Run.
type Result struct {
	AllowlistFile    string       `json:"allowlist_file"`
	Updated          bool         `json:"updated"`
	MissingPlatforms []string     `json:"missing_platforms"`
	Errors           []string     `json:"errors"`
	Directories      []*DirResult `json:"directories"`
}

// HasError returns true if there are errors or issues.
func (r *Result) HasError() bool {
	if len(r.Errors) > 0 {
		return true
	}
	for _, d := range r.Directories {
		if len(d.Errors) > 0 || len(d.Issues) > 0 {
			return true
		}
	}
	return false
}

// Controller runs tfpal migrate.
type Controller struct {
	Executor command.Executor
	Logger   *slog.Logger
	// TempDir is the directory where temporary directories are created. Empty means os.TempDir().
	TempDir string
}

type versionKey struct {
	provider string
	version  string
}

func (k versionKey) String() string {
	return k.provider + " " + k.version
}

// lockedVersion is a version of the allowlist lock file generated in memory.
type lockedVersion struct {
	hashes *allowlist.LockedVersion
	// fetched is true if any hash is got from the registry.
	// Otherwise all hashes are kept from the lock file.
	fetched bool
	// failed is true if the hashes couldn't be got.
	failed bool
}

type run struct {
	c       *Controller
	param   *Param
	result  *Result
	fetcher *fetch.Fetcher
	// platforms is the platforms of the allowlist file.
	platforms []string
	lock      map[versionKey]*lockedVersion
}

// Run runs tfpal migrate.
// Errors, including the cancellation of the context, are returned in Result.
func (c *Controller) Run(ctx context.Context, param *Param) *Result {
	r := &run{
		c:     c,
		param: param,
		result: &Result{
			AllowlistFile:    param.AllowlistFile,
			MissingPlatforms: []string{},
			Errors:           []string{},
			Directories:      []*DirResult{},
		},
		fetcher: &fetch.Fetcher{Executor: c.Executor, Logger: c.Logger, TempDir: c.TempDir, TFCommand: param.TFCommand},
		lock:    map[versionKey]*lockedVersion{},
	}
	r.run(ctx)
	return r.result
}

func (r *run) addError(err string) {
	r.result.Errors = append(r.result.Errors, err)
}

func (r *run) canceled(ctx context.Context) bool {
	if ctx.Err() == nil {
		return false
	}
	r.addError("canceled: " + ctx.Err().Error())
	return true
}

func (r *run) run(ctx context.Context) {
	dirs, errs := findLockFiles(r.param.Dirs)
	for _, e := range errs {
		r.addError(e)
	}
	if len(dirs) == 0 {
		return
	}
	r.result.Directories = dirs
	for _, d := range dirs {
		readLockHCL(d)
	}
	used := usedVersions(dirs)

	file, lockFile, err := r.updateAllowlist(used)
	if err != nil {
		r.addError(err.Error())
		return
	}
	r.platforms = file.Platforms
	if !r.generateLock(ctx, file, lockFile) {
		return
	}
	r.check(dirs)
	r.identify(ctx, dirs)
	r.result.MissingPlatforms = missingPlatforms(dirs)
}

// findLockFiles finds .terraform.lock.hcl files in the directories.
// Directories named .terraform and .git and symbolic links to directories are skipped.
// A symbolic link to a file named .terraform.lock.hcl is read as the lock file of the directory where it is.
// Errors of the search, such as a directory which can't be read, are returned and the search continues.
// If no lock file is found, the error is added to the end of the errors.
func findLockFiles(roots []string) ([]*DirResult, []string) {
	var dirs []*DirResult
	var errs []string
	seen := map[string]struct{}{}
	seenErrs := map[string]struct{}{}
	for _, root := range roots {
		found, walkErrs := walk(root)
		for _, err := range walkErrs {
			msg := fmt.Sprintf("search %s in %s: %s", LockHCL, root, err)
			if _, ok := seenErrs[msg]; ok {
				continue
			}
			seenErrs[msg] = struct{}{}
			errs = append(errs, msg)
		}
		for _, p := range found {
			if _, ok := seen[p]; ok {
				continue
			}
			seen[p] = struct{}{}
			dirs = append(dirs, &DirResult{
				Dir:      filepath.Dir(p),
				LockFile: p,
				Issues:   []*Issue{},
				Errors:   []string{},
			})
		}
	}
	if len(dirs) == 0 {
		errs = append(errs, fmt.Sprintf("no %s is found in %s", LockHCL, strings.Join(roots, ", ")))
	}
	return dirs, errs
}

// walk returns the paths of the lock files in the directory and the errors of the search.
// A directory which can't be read is skipped, and the search continues.
func walk(root string) ([]string, []error) {
	var found []string
	var errs []error
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			errs = append(errs, err)
			if d != nil && d.IsDir() {
				// WalkDir calls the function again with the error when it fails to read the directory.
				return filepath.SkipDir
			}
			// e.g. Lstat of the root fails. WalkDir ends.
			return nil
		}
		if d.IsDir() {
			// .terragrunt-cache has copies of the lock files made by Terragrunt.
			if p != root && (d.Name() == ".terraform" || d.Name() == ".git" || d.Name() == ".terragrunt-cache") {
				return filepath.SkipDir
			}
			return nil
		}
		if isLockFile(p, d) {
			found = append(found, p)
		}
		return nil
	})
	return found, errs
}

// isLockFile returns true if the entry is a file named .terraform.lock.hcl or a symbolic link to a file.
func isLockFile(p string, d fs.DirEntry) bool {
	if d.Name() != LockHCL {
		return false
	}
	if d.Type()&fs.ModeSymlink == 0 {
		return d.Type().IsRegular()
	}
	info, err := os.Stat(p)
	// a broken link or a link to a directory isn't a lock file
	return err == nil && !info.IsDir()
}

// readLockHCL reads the lock file of the directory.
// Builtin providers and prerelease versions aren't checked. Prerelease versions are errors of the directory.
func readLockHCL(d *DirResult) {
	content, err := os.ReadFile(d.LockFile)
	if err != nil {
		d.Errors = append(d.Errors, fmt.Sprintf("read %s: %s", d.LockFile, err))
		return
	}
	providers, err := allowlist.ParseLockHCL(content, d.LockFile)
	if err != nil {
		d.Errors = append(d.Errors, err.Error())
		return
	}
	for _, p := range providers {
		if allowlist.IsBuiltin(p.Provider) {
			continue
		}
		if !allowlist.IsAllowableVersion(p.Version) {
			d.Errors = append(d.Errors, fmt.Sprintf("%s %s can't be added to the provider allowlist file because only versions like 1.2.3 are supported. Prerelease versions aren't supported",
				p.Provider, p.Version))
			continue
		}
		d.providers = append(d.providers, p)
	}
}

func usedVersions(dirs []*DirResult) []*allowlist.Addition {
	byProvider := map[string]*allowlist.Addition{}
	var additions []*allowlist.Addition
	for _, d := range dirs {
		for _, p := range d.providers {
			a, ok := byProvider[p.Provider]
			if !ok {
				a = &allowlist.Addition{Provider: p.Provider}
				byProvider[p.Provider] = a
				additions = append(additions, a)
			}
			if !slices.Contains(a.Versions, p.Version) {
				a.Versions = append(a.Versions, p.Version)
			}
		}
	}
	return additions
}

// updateAllowlist adds the used versions to the allowlist file and reads the allowlist lock file.
func (r *run) updateAllowlist(used []*allowlist.Addition) (*allowlist.File, *allowlist.LockFile, error) {
	name := r.param.AllowlistFile
	content, next, err := r.nextAllowlist(used)
	if err != nil {
		return nil, nil, err
	}
	file, err := allowlist.ParseAllowlistFile([]byte(next), name)
	if err != nil {
		return nil, nil, err //nolint:wrapcheck
	}
	lockFile, err := readLockFile(r.param.LockFile)
	if err != nil {
		return nil, nil, err
	}
	if content != nil && next == *content {
		return file, lockFile, nil
	}
	// Write the file before getting hashes, so that it remains even if getting hashes fails or is canceled.
	if err := os.WriteFile(name, []byte(next), filePermission); err != nil { //nolint:gosec // G306: the file is committed and has no secret
		return nil, nil, fmt.Errorf("write %s: %w", name, err)
	}
	r.result.Updated = true
	r.c.Logger.Warn(name + " is updated")
	return file, lockFile, nil
}

// nextAllowlist returns the current content of the allowlist file (nil if it doesn't exist) and the new content.
func (r *run) nextAllowlist(used []*allowlist.Addition) (*string, string, error) {
	name := r.param.AllowlistFile
	b, err := os.ReadFile(name)
	if errors.Is(err, fs.ErrNotExist) {
		if len(r.param.Platforms) == 0 {
			return nil, "", fmt.Errorf("%s doesn't exist. Pass --platform to create it", name)
		}
		return nil, allowlist.NewAllowlistFile(r.param.Platforms, used), nil
	}
	if err != nil {
		return nil, "", fmt.Errorf("read %s: %w", name, err)
	}
	if len(r.param.Platforms) > 0 {
		return nil, "", fmt.Errorf("--platform can't be passed because %s exists. Edit platforms in the file instead", name)
	}
	next, err := allowlist.AddToAllowlist(b, name, used)
	if err != nil {
		return nil, "", err //nolint:wrapcheck
	}
	content := string(b)
	return &content, next, nil
}

func readLockFile(name string) (*allowlist.LockFile, error) {
	b, err := os.ReadFile(name)
	if errors.Is(err, fs.ErrNotExist) {
		return &allowlist.LockFile{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", name, err)
	}
	return allowlist.ParseLockFile(b, name) //nolint:wrapcheck
}

// generateLock generates the allowlist lock file in memory in the same way as tfpal generate.
// It returns false if it is canceled.
func (r *run) generateLock(ctx context.Context, file *allowlist.File, lockFile *allowlist.LockFile) bool {
	for _, p := range file.Providers {
		for _, version := range p.Versions {
			if r.canceled(ctx) {
				return false
			}
			key := versionKey{provider: p.Provider, version: version}
			v, fetched, err := r.fetcher.LockVersion(ctx, p.Provider, version, file.Platforms, allowlist.FindVersion(lockFile, p.Provider, version))
			if err != nil {
				if r.canceled(ctx) {
					return false
				}
				r.addError(r.versionError(key, err))
				r.lock[key] = &lockedVersion{failed: true}
				continue
			}
			r.lock[key] = &lockedVersion{hashes: v, fetched: fetched}
		}
	}
	return true
}

func (r *run) versionError(key versionKey, err error) string {
	if zhErr, ok := errors.AsType[*fetch.ZHMismatchError](err); ok {
		return fmt.Sprintf("%s: the zh: hashes in %s aren't in the registry anymore: %s. The package of a platform may have been replaced or removed in the registry after the version was added to the central repository. Resolve it in the central repository: tfpal generate in the central repository fails too",
			key, r.param.LockFile, strings.Join(zhErr.Removed, ", "))
	}
	return fmt.Sprintf("%s: %s", key, err.Error())
}

func h1Hashes(hashes []string) []string {
	var h1 []string
	for _, h := range hashes {
		if strings.HasPrefix(h, "h1:") {
			h1 = append(h1, h)
		}
	}
	return h1
}

// check compares the lock files with the allowlist lock file.
// Unknown h1: hashes are left as pending issues, which identify classifies.
func (r *run) check(dirs []*DirResult) {
	for _, d := range dirs {
		for _, p := range d.providers {
			if issue := r.checkProvider(p); issue != nil {
				d.Issues = append(d.Issues, issue)
			}
		}
	}
}

// pendingType is the type of an issue whose unknown h1: hashes aren't classified yet.
const pendingType = "pending"

func (r *run) checkProvider(p *allowlist.LockedHCLProvider) *Issue {
	key := versionKey{provider: p.Provider, version: p.Version}
	lv := r.lock[key]
	if lv == nil || lv.failed {
		return &Issue{
			Type: IssueNotChecked, Provider: p.Provider, Version: p.Version, Hashes: []string{}, Platforms: []string{},
			Messages: []string{fmt.Sprintf("%s: not checked because the hashes couldn't be got (see the error of %s)", key, key)},
		}
	}
	zh, other, unknownH1 := unknownHashes(p.Hashes, allowlist.VersionHashes(lv.hashes))
	if len(zh) > 0 || len(other) > 0 {
		return r.mismatch(p, lv, zh, other)
	}
	if len(h1Hashes(p.Hashes)) == 0 {
		return &Issue{
			Type: IssueNoH1, Provider: p.Provider, Version: p.Version, Hashes: []string{}, Platforms: []string{},
			Messages: []string{key.String() + ": no h1: hash"},
		}
	}
	if len(unknownH1) > 0 {
		return &Issue{Type: pendingType, Provider: p.Provider, Version: p.Version, Hashes: unknownH1, Platforms: []string{}}
	}
	return nil
}

// unknownHashes returns the zh:, other, and h1: hashes which aren't allowed.
func unknownHashes(hashes, allowed []string) ([]string, []string, []string) {
	var zh, other, h1 []string
	for _, h := range hashes {
		if slices.Contains(allowed, h) {
			continue
		}
		switch {
		case strings.HasPrefix(h, "h1:"):
			h1 = append(h1, h)
		case strings.HasPrefix(h, "zh:"):
			zh = append(zh, h)
		default:
			other = append(other, h)
		}
	}
	return zh, other, h1
}

func (r *run) mismatch(p *allowlist.LockedHCLProvider, lv *lockedVersion, zh, other []string) *Issue {
	key := versionKey{provider: p.Provider, version: p.Version}
	var messages []string
	if len(zh) > 0 {
		against := "the hashes of " + r.param.LockFile
		if lv.fetched {
			against = "the registry"
		}
		messages = append(messages, fmt.Sprintf("%s: zh: hashes aren't in %s: %s. The package may have been replaced or removed after the lock file was created",
			key, against, strings.Join(zh, ", ")))
	}
	if len(other) > 0 {
		messages = append(messages, fmt.Sprintf("%s: hashes which are neither h1: nor zh:: %s", key, strings.Join(other, ", ")))
	}
	return &Issue{
		Type: IssueMismatch, Provider: p.Provider, Version: p.Version,
		Hashes: append(zh, other...), Platforms: []string{}, Messages: messages,
	}
}

// identification is the result of identifying the platforms of unknown h1: hashes of a provider version.
type identification struct {
	// platforms maps an identified h1: hash to its platform. The platform is empty for OpenTofu.
	platforms map[string]string
	// failedPlatforms is the candidate platforms whose hashes couldn't be got.
	failedPlatforms []string
	// failed is true if the identification stopped because of an error.
	failed bool
}

// identify classifies the unknown h1: hashes of pending issues.
func (r *run) identify(ctx context.Context, dirs []*DirResult) {
	keys, pending := collectPending(dirs)
	results := map[versionKey]*identification{}
	for _, key := range keys {
		if r.canceled(ctx) {
			break
		}
		var id *identification
		if r.param.TFCommand == "tofu" {
			id = r.identifyTofu(ctx, key, pending[key])
		} else {
			id = r.identifyTerraform(ctx, key, pending[key])
		}
		if ctx.Err() != nil {
			r.canceled(ctx)
			break
		}
		results[key] = id
	}
	for _, d := range dirs {
		issues := []*Issue{}
		for _, issue := range d.Issues {
			if issue.Type != pendingType {
				issues = append(issues, issue)
				continue
			}
			issues = append(issues, r.classify(issue, results[versionKey{provider: issue.Provider, version: issue.Version}])...)
		}
		d.Issues = issues
	}
}

// collectPending returns the provider versions of pending issues and the union of their unknown h1: hashes over all directories.
func collectPending(dirs []*DirResult) ([]versionKey, map[versionKey][]string) {
	pending := map[versionKey][]string{}
	var keys []versionKey
	for _, d := range dirs {
		for _, issue := range d.Issues {
			if issue.Type != pendingType {
				continue
			}
			key := versionKey{provider: issue.Provider, version: issue.Version}
			if _, ok := pending[key]; !ok {
				keys = append(keys, key)
			}
			for _, h := range issue.Hashes {
				if !slices.Contains(pending[key], h) {
					pending[key] = append(pending[key], h)
				}
			}
		}
	}
	return keys, pending
}

// checkZH checks that the zh: hashes got from the registry include the zh: hashes of the allowlist lock file.
func (r *run) checkZH(key versionKey, zh []string) bool {
	if _, err := fetch.MergeZH(key.provider, key.version, r.lock[key].hashes.ZH, zh); err != nil {
		r.addError(r.versionError(key, err))
		return false
	}
	return true
}

func (r *run) identifyTerraform(ctx context.Context, key versionKey, unknown []string) *identification {
	id := &identification{platforms: map[string]string{}}
	for _, platform := range CandidatePlatforms {
		if len(id.platforms) == len(unknown) {
			break
		}
		if slices.Contains(r.platforms, platform) {
			continue
		}
		r.c.Logger.Info("get the h1: hash of the platform to identify the platforms of unknown h1: hashes", "provider", key.provider, "version", key.version, "platform", platform)
		h1, zh, err := r.fetcher.PlatformHashes(ctx, key.provider, key.version, platform)
		if err != nil {
			if ctx.Err() != nil {
				return id
			}
			r.c.Logger.Warn("failed to get the h1: hash of the candidate platform", "provider", key.provider, "version", key.version, "platform", platform, "error", err)
			id.failedPlatforms = append(id.failedPlatforms, platform)
			continue
		}
		if !r.checkZH(key, zh) {
			id.failed = true
			return id
		}
		if slices.Contains(unknown, h1) {
			id.platforms[h1] = platform
		}
	}
	return id
}

func (r *run) identifyTofu(ctx context.Context, key versionKey, unknown []string) *identification {
	id := &identification{platforms: map[string]string{}}
	platform := r.platforms[0]
	r.c.Logger.Info("get the h1: hashes of all platforms to check unknown h1: hashes", "provider", key.provider, "version", key.version, "platform", platform)
	h1, zh, err := r.fetcher.AllHashes(ctx, key.provider, key.version, platform)
	if err != nil {
		if ctx.Err() != nil {
			return id
		}
		r.addError(r.versionError(key, err))
		id.failed = true
		return id
	}
	if !r.checkZH(key, zh) {
		id.failed = true
		return id
	}
	for _, h := range unknown {
		if slices.Contains(h1, h) {
			id.platforms[h] = ""
		}
	}
	return id
}

// classify converts a pending issue to issues.
func (r *run) classify(issue *Issue, id *identification) []*Issue {
	key := versionKey{provider: issue.Provider, version: issue.Version}
	if id == nil || id.failed {
		return []*Issue{{
			Type: IssueNotChecked, Provider: issue.Provider, Version: issue.Version, Hashes: []string{}, Platforms: []string{},
			Messages: []string{fmt.Sprintf("%s: not checked because the hashes couldn't be got (see the error of %s)", key, key)},
		}}
	}
	identified, unknown, platforms := id.split(issue.Hashes)
	var issues []*Issue
	if len(identified) > 0 {
		issues = append(issues, r.identifiedIssue(issue, identified, platforms))
	}
	if len(unknown) > 0 {
		failed := slices.Clone(id.failedPlatforms)
		if failed == nil {
			failed = []string{}
		}
		msg := fmt.Sprintf("%s: h1: hashes which don't match any platform: %s", key, strings.Join(unknown, ", "))
		if len(failed) > 0 {
			msg += fmt.Sprintf(" (failed to get the candidate platforms: %s)", strings.Join(failed, ", "))
		}
		issues = append(issues, &Issue{
			Type: IssueUnknownH1, Provider: issue.Provider, Version: issue.Version, Hashes: unknown, Platforms: failed,
			Messages: []string{msg},
		})
	}
	return issues
}

// split splits h1: hashes into the identified ones and the others, and returns the platforms of the identified ones.
func (id *identification) split(hashes []string) ([]string, []string, []string) {
	var identified, unknown, platforms []string
	for _, h := range hashes {
		platform, ok := id.platforms[h]
		if !ok {
			unknown = append(unknown, h)
			continue
		}
		identified = append(identified, h)
		if platform != "" && !slices.Contains(platforms, platform) {
			platforms = append(platforms, platform)
		}
	}
	slices.Sort(platforms)
	return identified, unknown, platforms
}

func (r *run) identifiedIssue(issue *Issue, identified, platforms []string) *Issue {
	key := versionKey{provider: issue.Provider, version: issue.Version}
	if r.param.TFCommand == "tofu" {
		return &Issue{
			Type: IssueOtherPlatform, Provider: issue.Provider, Version: issue.Version, Hashes: identified, Platforms: []string{},
			Messages: []string{fmt.Sprintf("%s: h1: hashes of platforms which aren't in platforms: %s", key, strings.Join(identified, ", "))},
		}
	}
	return &Issue{
		Type: IssueMissingPlatform, Provider: issue.Provider, Version: issue.Version, Hashes: identified, Platforms: platforms,
		Messages: []string{fmt.Sprintf("%s: h1: hashes of the platforms which aren't in platforms: %s", key, strings.Join(platforms, ", "))},
	}
}

func missingPlatforms(dirs []*DirResult) []string {
	platforms := []string{}
	for _, d := range dirs {
		for _, issue := range d.Issues {
			if issue.Type != IssueMissingPlatform {
				continue
			}
			for _, p := range issue.Platforms {
				if !slices.Contains(platforms, p) {
					platforms = append(platforms, p)
				}
			}
		}
	}
	slices.Sort(platforms)
	return platforms
}
