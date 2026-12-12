package allowlist_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/suzuki-shunsuke/tfpal/pkg/allowlist"
)

// Written by `terraform providers lock -platform=linux_amd64` (Terraform v1.17.3)
func readTerraformLock(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "terraform.lock.hcl"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParseLockHCL(t *testing.T) {
	t.Parallel()
	providers, err := allowlist.ParseLockHCL(readTerraformLock(t), "terraform.lock.hcl")
	if err != nil {
		t.Fatal(err)
	}
	got := make([][3]string, len(providers))
	for i, p := range providers {
		got[i] = [3]string{p.Provider, p.Version, p.Constraints}
	}
	want := [][3]string{
		{"registry.terraform.io/hashicorp/null", "3.2.3", "3.2.3"},
		{"registry.terraform.io/hashicorp/random", "3.6.0", "3.6.0"},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatal(diff)
	}
	if len(providers[0].Hashes) != 13 {
		t.Fatalf("got %d hashes, want 13", len(providers[0].Hashes))
	}
	if providers[0].Hashes[0] != "h1:+AnORRgFbRO6qqcfaQyeX80W0eX3VmjadjnUFUJTiXo=" {
		t.Fatalf("unexpected first hash: %s", providers[0].Hashes[0])
	}
}

func TestParseLockHCL_noConstraints(t *testing.T) {
	t.Parallel()
	got, err := allowlist.ParseLockHCL([]byte(`provider "registry.terraform.io/hashicorp/null" {
  version = "3.2.3"
  hashes = [
    "h1:a=",
  ]
}
`), "l")
	if err != nil {
		t.Fatal(err)
	}
	want := []*allowlist.LockedHCLProvider{
		{Provider: "registry.terraform.io/hashicorp/null", Version: "3.2.3", Hashes: []string{"h1:a="}},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatal(diff)
	}
}

func TestParseLockHCL_empty(t *testing.T) {
	t.Parallel()
	got, err := allowlist.ParseLockHCL(nil, "l")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("got %d providers", len(got))
	}
}

func TestParseLockHCL_noVersion(t *testing.T) {
	t.Parallel()
	if _, err := allowlist.ParseLockHCL([]byte(`provider "registry.terraform.io/hashicorp/null" {
  hashes = []
}
`), "l"); err == nil {
		t.Fatal("an error must be returned")
	}
}

func TestRenderLockHCL_sameAsTerraform(t *testing.T) {
	t.Parallel()
	content := readTerraformLock(t)
	providers, err := allowlist.ParseLockHCL(content, "terraform.lock.hcl")
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(string(content), allowlist.RenderLockHCL("terraform", providers)); diff != "" {
		t.Fatal(diff)
	}
}

func TestRenderLockHCL(t *testing.T) {
	t.Parallel()
	got := allowlist.RenderLockHCL("tofu", []*allowlist.LockedHCLProvider{
		{
			Provider:       "registry.opentofu.org/hashicorp/random",
			Version:        "3.6.0",
			Constraints:    "3.6.0",
			HasConstraints: true,
			Hashes:         []string{"zh:b", "h1:a"},
		},
		{
			Provider:       "registry.opentofu.org/hashicorp/null",
			Version:        "3.2.3",
			Constraints:    "3.2.3",
			HasConstraints: true,
			Hashes:         []string{"h1:c"},
		},
	})
	want := `# This file is maintained automatically by "tofu init".
# Manual edits may be lost in future updates.

provider "registry.opentofu.org/hashicorp/null" {
  version     = "3.2.3"
  constraints = "3.2.3"
  hashes = [
    "h1:c",
  ]
}

provider "registry.opentofu.org/hashicorp/random" {
  version     = "3.6.0"
  constraints = "3.6.0"
  hashes = [
    "h1:a",
    "zh:b",
  ]
}
`
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatal(diff)
	}
}

func TestParseLockHCL_unexpected(t *testing.T) {
	t.Parallel()
	tests := map[string]string{
		"two labels": `provider "registry.terraform.io/hashicorp/null" "x" {
  version = "3.2.3"
}
`,
		"another block type": `module "x" {
}
`,
		"an unknown attribute": `provider "registry.terraform.io/hashicorp/null" {
  version = "3.2.3"
  foo     = "bar"
}
`,
		"a nested block": `provider "registry.terraform.io/hashicorp/null" {
  version = "3.2.3"
  foo {}
}
`,
		"a top level attribute": `foo = "bar"
`,
	}
	for name, content := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := allowlist.ParseLockHCL([]byte(content), "l"); err == nil {
				t.Fatal("an error must be returned")
			}
		})
	}
}
