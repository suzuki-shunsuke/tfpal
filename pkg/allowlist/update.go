package allowlist

import (
	"fmt"

	"github.com/apparentlymart/go-versions/versions"
)

// UpdateLevel limits how far tfpal update --max-update moves a provider from the version in the existing lock file.
// The zero value is UpdateMajor, which doesn't limit it.
type UpdateLevel int

const (
	// UpdateMajor doesn't limit the update.
	UpdateMajor UpdateLevel = iota
	// UpdateMinor selects versions with the same major version as the base version.
	UpdateMinor
	// UpdatePatch selects versions with the same major and minor versions as the base version.
	UpdatePatch
)

func (l UpdateLevel) String() string {
	switch l {
	case UpdateMinor:
		return "minor"
	case UpdatePatch:
		return "patch"
	default:
		return "major"
	}
}

// ParseUpdateLevel parses the value of --max-update. The value is case sensitive.
func ParseUpdateLevel(s string) (UpdateLevel, error) {
	switch s {
	case "major":
		return UpdateMajor, nil
	case "minor":
		return UpdateMinor, nil
	case "patch":
		return UpdatePatch, nil
	default:
		return UpdateMajor, fmt.Errorf("--max-update must be major, minor, or patch, but got %q", s)
	}
}

// Selection decides how versions are selected from the candidates.
type Selection struct {
	// Keep is the providers whose versions are kept if they are candidates, like tfpal lock.
	Keep []*LockedHCLProvider
	// Base is the providers whose versions are the base versions of MaxUpdate.
	// It is used only if MaxUpdate isn't UpdateMajor.
	Base []*LockedHCLProvider
	// MaxUpdate limits how far a provider in Base moves from the base version.
	MaxUpdate UpdateLevel
}

// BaseNotCandidate reports a provider whose base version of --max-update isn't a candidate.
type BaseNotCandidate struct {
	Provider    string
	BaseVersion string
	// NotAllowed is true if the base version isn't in the allow list.
	// Otherwise the base version doesn't satisfy the version constraints.
	NotAllowed bool
	// Selected is the selected version.
	Selected string
	// BeyondRange is true if no candidate is in the range of MaxUpdate,
	// so the latest candidate beyond the range is selected.
	BeyondRange bool
}

// inRange returns true if v is in the range of level from base.
func inRange(level UpdateLevel, base, v versions.Version) bool {
	switch level {
	case UpdateMinor:
		return v.Major == base.Major
	case UpdatePatch:
		return v.Major == base.Major && v.Minor == base.Minor
	default:
		return true
	}
}

// baseVersion returns the base version of the provider. ok is false if there is no base version or it can't be parsed.
func (s *Selection) baseVersion(provider string) (string, versions.Version, bool) {
	if s == nil || s.MaxUpdate == UpdateMajor {
		return "", versions.Version{}, false
	}
	for _, p := range s.Base {
		if p.Provider != provider {
			continue
		}
		v, err := versions.ParseVersion(p.Version)
		if err != nil {
			return "", versions.Version{}, false
		}
		return p.Version, v, true
	}
	return "", versions.Version{}, false
}
