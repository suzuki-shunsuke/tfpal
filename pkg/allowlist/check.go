package allowlist

import (
	"fmt"
	"slices"
	"strings"

	"github.com/apparentlymart/go-versions/versions"
)

func describeSource(source string) string {
	switch source {
	case SourceRoot:
		return "the root module"
	case SourceState:
		return "the state"
	case SourceConfiguration:
		return "the configuration"
	default:
		if strings.HasPrefix(source, "test.") {
			return "the test " + source
		}
		return source
	}
}

type requirementGroup struct {
	provider     string
	requirements []*Requirement
}

// groupRequirements groups requirements by provider, sorted by the provider address.
// Builtin providers such as terraform.io/builtin/terraform are ignored.
func groupRequirements(requirements []*Requirement) []*requirementGroup {
	byProvider := map[string]*requirementGroup{}
	var groups []*requirementGroup
	for _, r := range requirements {
		if IsBuiltin(r.Provider) {
			continue
		}
		g, ok := byProvider[r.Provider]
		if !ok {
			g = &requirementGroup{provider: r.Provider}
			byProvider[r.Provider] = g
			groups = append(groups, g)
		}
		g.requirements = append(g.requirements, r)
	}
	slices.SortFunc(groups, func(a, b *requirementGroup) int { return strings.Compare(a.provider, b.provider) })
	return groups
}

func (g *requirementGroup) constraints() ([]*Constraint, []string) {
	var errs []string
	cs := make([]*Constraint, 0, len(g.requirements))
	for _, r := range g.requirements {
		c, err := ParseConstraints(r.Constraint)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s (%s): %s", g.provider, describeSource(r.Source), err.Error()))
			continue
		}
		cs = append(cs, c)
	}
	return cs, errs
}

func (g *requirementGroup) noCandidateError(allowed []*LockedVersion) string {
	required := make([]string, len(g.requirements))
	for i, r := range g.requirements {
		c := r.Constraint
		if c == "" {
			c = "any version"
		}
		required[i] = fmt.Sprintf("%s (%s)", c, describeSource(r.Source))
	}
	allowedVersions := "no version is allowed"
	if len(allowed) > 0 {
		vs := make([]string, len(allowed))
		for i, v := range allowed {
			vs[i] = v.Version
		}
		allowedVersions = "allowed versions: " + strings.Join(vs, ", ")
	}
	return fmt.Sprintf(
		"no allowed version of %s satisfies the version constraints: %s; %s. Add a version to the provider allowlist file and merge it first, or change the version constraints",
		g.provider, strings.Join(required, ", "), allowedVersions)
}

func allowedVersions(lock *LockFile, provider string) []*LockedVersion {
	for _, p := range lock.Providers {
		if p.Provider == provider {
			return p.Versions
		}
	}
	return nil
}

// selectVersion returns the version in the existing lock file (sel.Keep) if it is a candidate.
// If the provider has a base version of --max-update (sel.Base), it returns the latest candidate in the range from the base version.
// Otherwise it returns the latest candidate.
// inRangeFound is false if the provider has a base version but no candidate is in the range.
func selectVersion(provider string, candidates []*LockedVersion, sel *Selection) (selected *LockedVersion, hasBase, inRangeFound bool) {
	if sel != nil {
		idx := slices.IndexFunc(sel.Keep, func(e *LockedHCLProvider) bool { return e.Provider == provider })
		if idx >= 0 {
			if c := slices.IndexFunc(candidates, func(c *LockedVersion) bool { return c.Version == sel.Keep[idx].Version }); c >= 0 {
				return candidates[c], false, false
			}
		}
	}
	if _, base, ok := sel.baseVersion(provider); ok {
		var inRangeCandidates []*LockedVersion
		for _, c := range candidates {
			v, err := versions.ParseVersion(c.Version)
			if err == nil && inRange(sel.MaxUpdate, base, v) {
				inRangeCandidates = append(inRangeCandidates, c)
			}
		}
		if len(inRangeCandidates) > 0 {
			return latestVersion(inRangeCandidates), true, true
		}
		return latestVersion(candidates), true, false
	}
	return latestVersion(candidates), false, false
}

func latestVersion(candidates []*LockedVersion) *LockedVersion {
	return slices.MaxFunc(candidates, func(a, b *LockedVersion) int {
		return CompareVersions(a.Version, b.Version)
	})
}

// baseNotCandidate returns the report of the provider if its base version of --max-update isn't a candidate.
func baseNotCandidate(provider string, allowed, candidates []*LockedVersion, sel *Selection, selected *LockedVersion, inRangeFound bool) *BaseNotCandidate {
	baseVersion, _, ok := sel.baseVersion(provider)
	if !ok {
		return nil
	}
	isVersion := func(v *LockedVersion) bool { return v.Version == baseVersion }
	if slices.ContainsFunc(candidates, isVersion) {
		return nil
	}
	return &BaseNotCandidate{
		Provider:    provider,
		BaseVersion: baseVersion,
		NotAllowed:  !slices.ContainsFunc(allowed, isVersion),
		Selected:    selected.Version,
		BeyondRange: !inRangeFound,
	}
}

// checkGroup selects a version of a provider.
func checkGroup(g *requirementGroup, lock *LockFile, sel *Selection) (*LockedHCLProvider, *BaseNotCandidate, []string) {
	cs, errs := g.constraints()
	if len(errs) > 0 {
		return nil, nil, errs
	}
	allowed := allowedVersions(lock, g.provider)
	var candidates []*LockedVersion
	for _, v := range allowed {
		if Satisfies(v.Version, cs) {
			candidates = append(candidates, v)
		}
	}
	if len(candidates) == 0 {
		return nil, nil, []string{g.noCandidateError(allowed)}
	}
	selected, hasBase, inRangeFound := selectVersion(g.provider, candidates, sel)
	if len(selected.H1) == 0 {
		return nil, nil, []string{fmt.Sprintf("%s %s has no h1: hash in the provider allowlist lock file", g.provider, selected.Version)}
	}
	var report *BaseNotCandidate
	if hasBase {
		report = baseNotCandidate(g.provider, allowed, candidates, sel, selected, inRangeFound)
	}
	constraints := ConstraintsString(cs)
	return &LockedHCLProvider{
		Provider:       g.provider,
		Version:        selected.Version,
		Constraints:    constraints,
		HasConstraints: constraints != "",
		Hashes:         VersionHashes(selected),
	}, report, nil
}

// CheckRequirements selects a version of each required provider from the versions allowed by the central lock file.
// The version must satisfy all version constraints in the configuration
// (the root module, child modules, and test files).
// If the version in the existing .terraform.lock.hcl is a candidate, it is selected.
// Otherwise the latest candidate is selected.
// Builtin providers such as terraform.io/builtin/terraform are ignored.
// existing is the providers in the existing .terraform.lock.hcl.
// The returned providers are set only if no error is returned.
func CheckRequirements(requirements []*Requirement, lock *LockFile, existing []*LockedHCLProvider) ([]*LockedHCLProvider, []string) {
	providers, _, errs := SelectVersions(requirements, lock, &Selection{Keep: existing})
	return providers, errs
}

// SelectVersions selects a version of each required provider like CheckRequirements, according to sel.
// It also returns the providers whose base versions of --max-update aren't candidates.
// The returned providers and reports are set only if no error is returned.
func SelectVersions(requirements []*Requirement, lock *LockFile, sel *Selection) ([]*LockedHCLProvider, []*BaseNotCandidate, []string) {
	var errs []string
	var providers []*LockedHCLProvider
	var reports []*BaseNotCandidate
	for _, g := range groupRequirements(requirements) {
		p, report, e := checkGroup(g, lock, sel)
		if len(e) > 0 {
			errs = append(errs, e...)
			continue
		}
		providers = append(providers, p)
		if report != nil {
			reports = append(reports, report)
		}
	}
	if len(errs) > 0 {
		return nil, nil, errs
	}
	return providers, reports, nil
}

// CheckExistingLock checks an existing .terraform.lock.hcl against the central lock file.
// Each provider version must be allowed, each hash must be included in the allowed hashes,
// and each provider must have at least one h1: hash.
func CheckExistingLock(locked []*LockedHCLProvider, lock *LockFile) []string {
	var errs []string
	for _, l := range locked {
		if IsBuiltin(l.Provider) {
			continue
		}
		allowed := FindHashes(lock, l.Provider, l.Version)
		if allowed == nil {
			errs = append(errs, fmt.Sprintf(".terraform.lock.hcl contains %s %s, which isn't allowed", l.Provider, l.Version))
			continue
		}
		var unknown []string
		for _, h := range l.Hashes {
			if !slices.Contains(allowed, h) {
				unknown = append(unknown, h)
			}
		}
		if len(unknown) > 0 {
			errs = append(errs, fmt.Sprintf(
				".terraform.lock.hcl contains hashes of %s %s which aren't in the provider allowlist lock file: %s",
				l.Provider, l.Version, strings.Join(unknown, ", ")))
		}
		if !slices.ContainsFunc(l.Hashes, func(h string) bool { return strings.HasPrefix(h, "h1:") }) {
			errs = append(errs, fmt.Sprintf(".terraform.lock.hcl has no h1: hash of %s %s", l.Provider, l.Version))
		}
	}
	return errs
}
