package allowlist

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

// LockedHCLProvider is a provider block of a dependency lock file (.terraform.lock.hcl).
type LockedHCLProvider struct {
	Provider    string
	Version     string
	Constraints string
	// HasConstraints is false if the block has no constraints attribute.
	HasConstraints bool
	Hashes         []string
}

func stringAttr(attrs hclsyntax.Attributes, name string) (string, bool, error) {
	attr, ok := attrs[name]
	if !ok {
		return "", false, nil
	}
	v, diags := attr.Expr.Value(nil)
	if diags.HasErrors() {
		return "", false, fmt.Errorf("evaluate %s: %w", name, diags)
	}
	if v.IsNull() || !v.Type().Equals(cty.String) {
		return "", false, fmt.Errorf("%s must be a string", name)
	}
	return v.AsString(), true, nil
}

func hashesAttr(attrs hclsyntax.Attributes) ([]string, error) {
	attr, ok := attrs["hashes"]
	if !ok {
		return nil, nil
	}
	v, diags := attr.Expr.Value(nil)
	if diags.HasErrors() {
		return nil, fmt.Errorf("evaluate hashes: %w", diags)
	}
	if v.IsNull() || !v.CanIterateElements() {
		return nil, errors.New("hashes must be a list")
	}
	var hashes []string
	for it := v.ElementIterator(); it.Next(); {
		_, h := it.Element()
		if h.IsNull() || !h.Type().Equals(cty.String) {
			return nil, errors.New("hashes must be strings")
		}
		hashes = append(hashes, h.AsString())
	}
	return hashes, nil
}

func parseProviderBlock(block *hclsyntax.Block) (*LockedHCLProvider, error) {
	if len(block.Body.Blocks) > 0 {
		return nil, fmt.Errorf("unexpected block %s", block.Body.Blocks[0].Type)
	}
	for attr := range block.Body.Attributes {
		switch attr {
		case "version", "constraints", "hashes":
		default:
			return nil, fmt.Errorf("unexpected attribute %s", attr)
		}
	}
	p := &LockedHCLProvider{Provider: block.Labels[0]}
	version, ok, err := stringAttr(block.Body.Attributes, "version")
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("version is required")
	}
	p.Version = version
	p.Constraints, p.HasConstraints, err = stringAttr(block.Body.Attributes, "constraints")
	if err != nil {
		return nil, err
	}
	p.Hashes, err = hashesAttr(block.Body.Attributes)
	if err != nil {
		return nil, err
	}
	return p, nil
}

// ParseLockHCL parses a dependency lock file written by Terraform or OpenTofu.
// name is the name of the file used in error messages.
func ParseLockHCL(content []byte, name string) ([]*LockedHCLProvider, error) {
	f, diags := hclsyntax.ParseConfig(content, name, hcl.InitialPos)
	if diags.HasErrors() {
		return nil, fmt.Errorf("parse %s: %w", name, diags)
	}
	body, ok := f.Body.(*hclsyntax.Body)
	if !ok {
		return nil, fmt.Errorf("parse %s: unexpected body type", name)
	}
	providers := make([]*LockedHCLProvider, 0, len(body.Blocks))
	// Reject what Terraform doesn't accept, so that `tfpal lock --check` doesn't pass a lock file
	// which tfpal reads differently from Terraform.
	for attr := range body.Attributes {
		return nil, fmt.Errorf("parse %s: unexpected attribute %s", name, attr)
	}
	for _, block := range body.Blocks {
		if block.Type != "provider" {
			return nil, fmt.Errorf("parse %s: unexpected block type %s", name, block.Type)
		}
		if len(block.Labels) != 1 {
			return nil, fmt.Errorf("parse %s: a provider block must have one label, but got %d", name, len(block.Labels))
		}
		p, err := parseProviderBlock(block)
		if err != nil {
			return nil, fmt.Errorf("the provider block of %s in %s: %w", block.Labels[0], name, err)
		}
		providers = append(providers, p)
	}
	return providers, nil
}

// RenderLockHCL renders a dependency lock file in the same format as Terraform and OpenTofu write.
// tfCommand is terraform or tofu, used in the header comment.
func RenderLockHCL(tfCommand string, providers []*LockedHCLProvider) string {
	var b strings.Builder
	b.WriteString(`# This file is maintained automatically by "` + tfCommand + ` init".` + "\n")
	b.WriteString("# Manual edits may be lost in future updates.\n")
	sorted := slices.Clone(providers)
	slices.SortFunc(sorted, func(a, b *LockedHCLProvider) int { return strings.Compare(a.Provider, b.Provider) })
	for _, p := range sorted {
		b.WriteString("\nprovider \"" + p.Provider + "\" {\n")
		if p.HasConstraints {
			b.WriteString(`  version     = "` + p.Version + "\"\n")
			b.WriteString(`  constraints = "` + p.Constraints + "\"\n")
		} else {
			b.WriteString(`  version = "` + p.Version + "\"\n")
		}
		b.WriteString("  hashes = [\n")
		hashes := slices.Clone(p.Hashes)
		slices.Sort(hashes)
		for _, h := range hashes {
			b.WriteString(`    "` + h + "\",\n")
		}
		b.WriteString("  ]\n}\n")
	}
	return b.String()
}
