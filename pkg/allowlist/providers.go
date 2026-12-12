package allowlist

import (
	"encoding/json"
	"regexp"
	"strings"
)

// Requirement is a provider requirement reported by `terraform providers`.
type Requirement struct {
	Provider string
	// Constraint is the version constraint. Empty if there is none.
	Constraint string
	// Source is where the requirement comes from.
	//   - "root": the root module itself (required_providers or an implicit provider)
	//   - "state": the state
	//   - "configuration": the configuration (the constraints merged across the root module and child modules)
	//   - otherwise the path of the node, e.g. "module.foo", "module.foo.module.bar", "test.tests.a.run.setup"
	Source string
}

// The sources of requirements.
const (
	SourceRoot          = "root"
	SourceState         = "state"
	SourceConfiguration = "configuration"
)

var (
	providerLinePattern = regexp.MustCompile(`^provider\[([^\]]+)\](?:\s+(.*))?$`)
	branchPattern       = regexp.MustCompile(`[├└]── `)
	ansiPattern         = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
)

// treeParser parses the tree of the configuration in the output of `terraform providers`.
type treeParser struct {
	// The names of the nodes from the root to the current depth
	stack []string
}

// parse parses a line of the tree. It returns nil if the line isn't a provider.
func (tp *treeParser) parse(line string) *Requirement {
	loc := branchPattern.FindStringIndex(line)
	if loc == nil {
		return nil
	}
	// Each level of the tree is indented by 4 characters.
	// The tree contains multibyte characters, so the characters are counted instead of bytes.
	depth := len([]rune(line[:loc[0]])) / 4 //nolint:mnd
	name := strings.TrimSpace(line[loc[1]:])
	if depth < len(tp.stack) {
		tp.stack = tp.stack[:depth]
	}
	m := providerLinePattern.FindStringSubmatch(name)
	if m == nil {
		tp.stack = append(tp.stack, name)
		return nil
	}
	source := SourceRoot
	if depth > 0 {
		source = strings.Join(tp.stack, ".")
	}
	return &Requirement{
		Provider:   m[1],
		Constraint: strings.TrimSpace(m[2]),
		Source:     source,
	}
}

// ParseProviders parses the output of `terraform providers` and `tofu providers`.
// It returns the requirements from the configuration, including child modules and test files,
// and from the state.
func ParseProviders(output string) []*Requirement {
	var requirements []*Requirement
	section := ""
	tp := &treeParser{}
	for rawLine := range strings.SplitSeq(ansiPattern.ReplaceAllString(output, ""), "\n") {
		line := strings.TrimRight(rawLine, " \t\r\u00a0")
		switch {
		case strings.HasPrefix(line, "Providers required by configuration:"):
			section = SourceConfiguration
		case strings.HasPrefix(line, "Providers required by state:"):
			section = SourceState
		case section == SourceState:
			if m := providerLinePattern.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
				requirements = append(requirements, &Requirement{Provider: m[1], Source: SourceState})
			}
		case section == SourceConfiguration:
			if r := tp.parse(line); r != nil {
				requirements = append(requirements, r)
			}
		}
	}
	return requirements
}

const builtinPrefix = "terraform.io/builtin/"

// IsBuiltin returns true if the provider is a builtin provider such as terraform.io/builtin/terraform.
func IsBuiltin(provider string) bool {
	return strings.HasPrefix(provider, builtinPrefix)
}

const (
	terraformRegistryPrefix = "registry.terraform.io/"
	opentofuRegistryPrefix  = "registry.opentofu.org/"
)

// NormalizeForOpenTofu converts the provider addresses in the state in the same way as OpenTofu.
// `tofu providers` shows the provider addresses in the state as they are written.
// A state written by Terraform has registry.terraform.io addresses,
// but `tofu init` reads them as registry.opentofu.org addresses
// unless the configuration references the registry.terraform.io address.
// OpenTofu doesn't convert them if OPENTOFU_STATEFILE_PROVIDER_ADDRESS_TRANSLATION is "0".
// https://github.com/opentofu/opentofu/blob/v1.13.11/internal/tofumigrate/tofumigrate.go
func NormalizeForOpenTofu(requirements []*Requirement, translationDisabled bool) []*Requirement {
	if translationDisabled {
		return requirements
	}
	referenced := map[string]struct{}{}
	for _, r := range requirements {
		if r.Source != SourceState {
			referenced[r.Provider] = struct{}{}
		}
	}
	ret := make([]*Requirement, len(requirements))
	for i, r := range requirements {
		_, ok := referenced[r.Provider]
		if r.Source == SourceState && strings.HasPrefix(r.Provider, terraformRegistryPrefix) && !ok {
			ret[i] = &Requirement{
				Provider:   opentofuRegistryPrefix + strings.TrimPrefix(r.Provider, terraformRegistryPrefix),
				Constraint: r.Constraint,
				Source:     r.Source,
			}
			continue
		}
		ret[i] = r
	}
	return ret
}

var (
	findingVersionsPattern = regexp.MustCompile(`^Finding matching versions for provider: (\S+), version_constraint: "(.*)"$`)
	findingLatestPattern   = regexp.MustCompile(`^(\S+): Finding latest version\.\.\.$`)
)

// fullAddress converts a provider address shown by Terraform to the full address.
// Terraform omits the hostname of the default registry.
func fullAddress(address string) string {
	if len(strings.Split(address, "/")) == 2 { //nolint:mnd
		return terraformRegistryPrefix + address
	}
	return address
}

// ParseInitJSON parses the output of `terraform init -json` and returns the providers required by the configuration.
// Some versions of Terraform, such as v1.15.6, install the providers required by the configuration before initializing the backend,
// and log each of them and the version constraints merged across the root module and child modules.
// The output doesn't include providers only in the state,
// and may miss providers only in provider blocks of test files.
// `terraform providers` lists them after the backend is initialized.
func ParseInitJSON(output string) []*Requirement {
	var requirements []*Requirement
	for line := range strings.SplitSeq(output, "\n") {
		line = strings.TrimRight(line, "\r")
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var msg struct {
			Message any `json:"@message"`
		}
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			continue
		}
		message, ok := msg.Message.(string)
		if !ok {
			continue
		}
		if m := findingVersionsPattern.FindStringSubmatch(message); m != nil {
			requirements = append(requirements, &Requirement{
				Provider:   fullAddress(m[1]),
				Constraint: m[2],
				Source:     SourceConfiguration,
			})
			continue
		}
		if m := findingLatestPattern.FindStringSubmatch(message); m != nil {
			requirements = append(requirements, &Requirement{
				Provider: fullAddress(m[1]),
				Source:   SourceConfiguration,
			})
		}
	}
	return requirements
}
