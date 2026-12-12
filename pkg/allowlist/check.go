package allowlist

import (
	"fmt"
	"slices"
	"strings"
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

// selectVersion returns the version in the existing lock file if it is a candidate, otherwise the latest candidate.
func selectVersion(provider string, candidates []*LockedVersion, existing []*LockedHCLProvider) *LockedVersion {
	idx := slices.IndexFunc(existing, func(e *LockedHCLProvider) bool { return e.Provider == provider })
	if idx >= 0 {
		if c := slices.IndexFunc(candidates, func(c *LockedVersion) bool { return c.Version == existing[idx].Version }); c >= 0 {
			return candidates[c]
		}
	}
	return slices.MaxFunc(candidates, func(a, b *LockedVersion) int {
		return CompareVersions(a.Version, b.Version)
	})
}

// checkGroup selects a version of a provider.
func checkGroup(g *requirementGroup, lock *LockFile, existing []*LockedHCLProvider) (*LockedHCLProvider, []string) {
	cs, errs := g.constraints()
	if len(errs) > 0 {
		return nil, errs
	}
	allowed := allowedVersions(lock, g.provider)
	var candidates []*LockedVersion
	for _, v := range allowed {
		if Satisfies(v.Version, cs) {
			candidates = append(candidates, v)
		}
	}
	if len(candidates) == 0 {
		return nil, []string{g.noCandidateError(allowed)}
	}
	selected := selectVersion(g.provider, candidates, existing)
	if len(selected.H1) == 0 {
		return nil, []string{fmt.Sprintf("%s %s has no h1: hash in the provider allowlist lock file", g.provider, selected.Version)}
	}
	constraints := ConstraintsString(cs)
	return &LockedHCLProvider{
		Provider:       g.provider,
		Version:        selected.Version,
		Constraints:    constraints,
		HasConstraints: constraints != "",
		Hashes:         VersionHashes(selected),
	}, nil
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
	var errs []string
	var providers []*LockedHCLProvider
	for _, g := range groupRequirements(requirements) {
		p, e := checkGroup(g, lock, existing)
		if len(e) > 0 {
			errs = append(errs, e...)
			continue
		}
		providers = append(providers, p)
	}
	if len(errs) > 0 {
		return nil, errs
	}
	return providers, nil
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
