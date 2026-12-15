package lock

import (
	"fmt"
	"path"
	"slices"
	"strings"
)

const (
	// partsWithoutHostname is the number of the parts of a pattern <namespace>/<type>.
	partsWithoutHostname = 2
	// partsWithHostname is the number of the parts of a pattern <hostname>/<namespace>/<type>.
	partsWithHostname = 3
)

// pattern is a pattern of --include or --exclude.
type pattern struct {
	// flag is the flag which gives the pattern, used in messages.
	flag  string
	value string
	// withHostname is true if the pattern is <hostname>/<namespace>/<type>.
	withHostname bool
	// matched is true if the pattern matches a provider required by a directory.
	matched bool
}

func newPattern(flag, value string) (*pattern, error) {
	parts := strings.Split(value, "/")
	if len(parts) != partsWithoutHostname && len(parts) != partsWithHostname {
		return nil, fmt.Errorf("%s %q must be <namespace>/<type> or <hostname>/<namespace>/<type>", flag, value)
	}
	if slices.Contains(parts, "") {
		return nil, fmt.Errorf("%s %q has an empty part", flag, value)
	}
	if _, err := path.Match(value, ""); err != nil {
		return nil, fmt.Errorf("%s %q is an invalid pattern: %w", flag, value, err)
	}
	return &pattern{flag: flag, value: value, withHostname: len(parts) == partsWithHostname}, nil
}

// match returns whether the pattern matches the full provider address.
func (p *pattern) match(address string) bool {
	if p.withHostname {
		ok, _ := path.Match(p.value, address)
		return ok
	}
	hostname, name, found := strings.Cut(address, "/")
	if !found || !isDefaultRegistry(hostname) {
		return false
	}
	ok, _ := path.Match(p.value, name)
	return ok
}

// isDefaultRegistry returns whether a pattern without a hostname matches the hostname.
// The default registries of Terraform and OpenTofu match,
// so the same pattern works whichever runs the configuration.
func isDefaultRegistry(hostname string) bool {
	return hostname == "registry.terraform.io" || hostname == "registry.opentofu.org"
}

// ProviderFilter selects the providers which tfpal update updates by --include and --exclude.
// The providers which it doesn't select keep the versions in the existing .terraform.lock.hcl like tfpal lock.
type ProviderFilter struct {
	include []*pattern
	exclude []*pattern
	// listed is true if the providers of a directory are listed.
	listed bool
}

// NewProviderFilter validates the patterns and returns the filter.
func NewProviderFilter(include, exclude []string) (*ProviderFilter, error) {
	f := &ProviderFilter{}
	for _, v := range include {
		p, err := newPattern("--include", v)
		if err != nil {
			return nil, err
		}
		f.include = append(f.include, p)
	}
	for _, v := range exclude {
		p, err := newPattern("--exclude", v)
		if err != nil {
			return nil, err
		}
		f.exclude = append(f.exclude, p)
	}
	return f, nil
}

// Selected returns whether the provider is updated.
// A provider is selected if it matches any --include (or --include isn't given) and doesn't match any --exclude.
// It doesn't record matches.
func (f *ProviderFilter) Selected(address string) bool {
	if len(f.include) > 0 && !anyMatch(f.include, address) {
		return false
	}
	return !anyMatch(f.exclude, address)
}

func anyMatch(patterns []*pattern, address string) bool {
	return slices.ContainsFunc(patterns, func(p *pattern) bool { return p.match(address) })
}

// Record records the patterns which match the providers required by a directory whose providers are listed.
// Each pattern is checked independently of the others.
func (f *ProviderFilter) Record(addresses []string) {
	f.listed = true
	for _, p := range f.patterns() {
		if !p.matched {
			p.matched = slices.ContainsFunc(addresses, p.match)
		}
	}
}

// Unmatched returns the patterns which match no provider required by the listed directories, e.g. "--include hashicorp/aws".
// It returns nothing if no directory is listed.
func (f *ProviderFilter) Unmatched() []string {
	if !f.listed {
		return nil
	}
	var unmatched []string
	for _, p := range f.patterns() {
		if !p.matched {
			unmatched = append(unmatched, p.flag+" "+p.value)
		}
	}
	return unmatched
}

func (f *ProviderFilter) patterns() []*pattern {
	return append(append([]*pattern{}, f.include...), f.exclude...)
}
