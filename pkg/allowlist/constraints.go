package allowlist

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/apparentlymart/go-versions/versions"
	"github.com/apparentlymart/go-versions/versions/constraints"
)

// Terraform's version constraints (Ruby-style), e.g. ">= 3.0.0, ~> 3.2, != 3.2.2".
// https://developer.hashicorp.com/terraform/language/expressions/version-constraints
//
// Whether a version satisfies constraints is decided by apparentlymart/go-versions,
// the library Terraform uses.
// Terms are also parsed here to write `constraints` in .terraform.lock.hcl in the same way as Terraform.

// operator is the operator of a term.
// The values are in the order of operators with the same boundary in `constraints`.
type operator int

const (
	opGT operator = iota + 1
	opGE
	opEQ
	opTildePatch
	opTildeMinor
	opLE
	opLT
	opNE
)

var operatorPrefix = map[operator]string{ //nolint:gochecknoglobals
	opGT:         "> ",
	opGE:         ">= ",
	opEQ:         "",
	opTildePatch: "~> ",
	opTildeMinor: "~> ",
	opLE:         "<= ",
	opLT:         "< ",
	opNE:         "!= ",
}

var operators = map[string]operator{ //nolint:gochecknoglobals
	"":   opEQ,
	"=":  opEQ,
	">":  opGT,
	">=": opGE,
	"<":  opLT,
	"<=": opLE,
	"!=": opNE,
}

// Term is a term of version constraints, e.g. "~> 3.2".
type Term struct {
	op         operator
	major      int
	minor      int
	patch      int
	prerelease string
}

var termPattern = regexp.MustCompile(`^(>=|<=|!=|~>|>|<|=)?\s*v?([0-9]+)(?:\.([0-9]+))?(?:\.([0-9]+))?(?:-([0-9A-Za-z.-]+))?$`)

func parseTerm(raw string) (*Term, error) {
	m := termPattern.FindStringSubmatch(strings.TrimSpace(raw))
	if m == nil {
		if strings.Contains(raw, "+") {
			return nil, fmt.Errorf("invalid version constraint: %s (build metadata isn't supported)", raw)
		}
		return nil, fmt.Errorf("invalid version constraint: %s", raw)
	}
	t := &Term{prerelease: m[5]}
	t.major, _ = strconv.Atoi(m[2])
	if m[3] != "" {
		t.minor, _ = strconv.Atoi(m[3])
	}
	if m[4] != "" {
		t.patch, _ = strconv.Atoi(m[4])
	}
	switch {
	case m[1] != "~>":
		t.op = operators[m[1]]
	case m[4] == "":
		t.op = opTildeMinor
	default:
		t.op = opTildePatch
	}
	return t, nil
}

// Constraint is the parsed version constraints of a requirement.
type Constraint struct {
	Terms []*Term
	set   versions.Set
}

// ParseConstraints parses a constraint string. An empty string means no constraint.
func ParseConstraints(s string) (*Constraint, error) {
	c := &Constraint{}
	for raw := range strings.SplitSeq(s, ",") {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		t, err := parseTerm(raw)
		if err != nil {
			return nil, err
		}
		c.Terms = append(c.Terms, t)
	}
	spec, err := constraints.ParseRubyStyleMulti(s)
	if err != nil {
		return nil, fmt.Errorf("invalid version constraint: %s: %w", s, err)
	}
	c.set = versions.MeetingConstraints(spec)
	return c, nil
}

// Satisfies returns true if the version satisfies all constraints.
func Satisfies(version string, cs []*Constraint) bool {
	v, err := versions.ParseVersion(version)
	if err != nil {
		return false
	}
	for _, c := range cs {
		if !c.set.Has(v) {
			return false
		}
	}
	return true
}

func (t *Term) boundary() string {
	s := fmt.Sprintf("%d.%d.%d", t.major, t.minor, t.patch)
	if t.prerelease != "" {
		s += "-" + t.prerelease
	}
	return s
}

func (t *Term) format() string {
	if t.op == opTildeMinor {
		s := fmt.Sprintf("%d.%d", t.major, t.minor)
		if t.prerelease != "" {
			s += "-" + t.prerelease
		}
		return operatorPrefix[t.op] + s
	}
	return operatorPrefix[t.op] + t.boundary()
}

func compareBoundary(a, b *Term) int {
	va, errA := versions.ParseVersion(a.boundary())
	vb, errB := versions.ParseVersion(b.boundary())
	if errA != nil || errB != nil {
		return strings.Compare(a.boundary(), b.boundary())
	}
	switch {
	case va.LessThan(vb):
		return -1
	case va.GreaterThan(vb):
		return 1
	default:
		return 0
	}
}

// ConstraintsString returns the canonical string of the terms in the same way as Terraform writes
// `constraints` in .terraform.lock.hcl: omitted version parts are filled with zero,
// duplicates are removed, and the terms are sorted by the boundary and the operator.
// It is ported from tfaction's constraintsString.
func ConstraintsString(cs []*Constraint) string {
	seen := map[string]struct{}{}
	var unique []*Term
	for _, c := range cs {
		for _, t := range c.Terms {
			key := fmt.Sprintf("%d %s", t.op, t.boundary())
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			unique = append(unique, t)
		}
	}
	slices.SortStableFunc(unique, func(a, b *Term) int {
		if c := compareBoundary(a, b); c != 0 {
			return c
		}
		return int(a.op) - int(b.op)
	})
	parts := make([]string, len(unique))
	for i, t := range unique {
		parts[i] = t.format()
	}
	return strings.Join(parts, ", ")
}
