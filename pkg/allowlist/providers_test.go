package allowlist_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/suzuki-shunsuke/tfpal/pkg/allowlist"
)

// Output of `terraform providers` and `tofu providers` (Terraform v1.17.3, OpenTofu v1.13.11)
func readTestdata(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestParseProviders_terraform(t *testing.T) {
	t.Parallel()
	want := []*allowlist.Requirement{
		{Provider: "registry.terraform.io/hashicorp/null", Constraint: "3.2.3", Source: "root"},
		{Provider: "registry.terraform.io/hashicorp/random", Source: "root"},
		{Provider: "registry.terraform.io/hashicorp/time", Constraint: "~> 0.12", Source: "test.tests.a.run.setup"},
		{Provider: "registry.terraform.io/hashicorp/null", Constraint: ">= 3.0.0", Source: "test.tests.a.run.setup"},
		{Provider: "registry.terraform.io/hashicorp/null", Constraint: ">= 3.0.0", Source: "module.m"},
		{Provider: "registry.terraform.io/hashicorp/time", Constraint: "~> 0.12", Source: "module.m"},
	}
	if diff := cmp.Diff(want, allowlist.ParseProviders(readTestdata(t, "providers-tf.txt"))); diff != "" {
		t.Fatal(diff)
	}
}

func TestParseProviders_opentofu(t *testing.T) {
	t.Parallel()
	got := allowlist.ParseProviders(readTestdata(t, "providers-tofu.txt"))
	if len(got) != 6 {
		t.Fatalf("got %d requirements, want 6", len(got))
	}
	for _, want := range []*allowlist.Requirement{
		{Provider: "registry.opentofu.org/hashicorp/null", Constraint: "3.2.3", Source: "root"},
		{Provider: "registry.opentofu.org/hashicorp/time", Constraint: "~> 0.12", Source: "test.tests.a.run.setup"},
		{Provider: "registry.opentofu.org/hashicorp/time", Constraint: "~> 0.12", Source: "module.m"},
	} {
		found := false
		for _, r := range got {
			if cmp.Equal(want, r) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("%+v isn't found", want)
		}
	}
}

func TestParseProviders_state(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		file string
		host string
	}{
		{"Terraform", "providers-state-tf.txt", "registry.terraform.io"},
		{"OpenTofu", "providers-state-tofu.txt", "registry.opentofu.org"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			want := []*allowlist.Requirement{
				{Provider: tt.host + "/hashicorp/null", Constraint: "3.2.3", Source: "root"},
				{Provider: "terraform.io/builtin/terraform", Source: "root"},
				{Provider: tt.host + "/hashicorp/random", Source: "state"},
			}
			if diff := cmp.Diff(want, allowlist.ParseProviders(readTestdata(t, tt.file))); diff != "" {
				t.Fatal(diff)
			}
		})
	}
}

func TestParseProviders_ansi(t *testing.T) {
	t.Parallel()
	got := allowlist.ParseProviders("\x1b[1mProviders required by configuration:\x1b[0m\n.\n└── provider[registry.terraform.io/hashicorp/null] 3.2.3\n")
	want := []*allowlist.Requirement{
		{Provider: "registry.terraform.io/hashicorp/null", Constraint: "3.2.3", Source: "root"},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatal(diff)
	}
}

func TestIsBuiltin(t *testing.T) {
	t.Parallel()
	if !allowlist.IsBuiltin("terraform.io/builtin/terraform") {
		t.Error("terraform.io/builtin/terraform is builtin")
	}
	if allowlist.IsBuiltin("registry.terraform.io/hashicorp/null") {
		t.Error("registry.terraform.io/hashicorp/null isn't builtin")
	}
}

func TestNormalizeForOpenTofu(t *testing.T) {
	t.Parallel()
	got := allowlist.NormalizeForOpenTofu([]*allowlist.Requirement{
		{Provider: "registry.opentofu.org/hashicorp/null", Constraint: "3.2.3", Source: "root"},
		{Provider: "registry.terraform.io/integrations/github", Source: "state"},
		{Provider: "registry.terraform.io/hashicorp/null", Constraint: "3.2.3", Source: "root"},
		{Provider: "example.com/foo/bar", Source: "state"},
	}, false)
	want := []*allowlist.Requirement{
		{Provider: "registry.opentofu.org/hashicorp/null", Constraint: "3.2.3", Source: "root"},
		{Provider: "registry.opentofu.org/integrations/github", Source: "state"},
		{Provider: "registry.terraform.io/hashicorp/null", Constraint: "3.2.3", Source: "root"},
		{Provider: "example.com/foo/bar", Source: "state"},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatal(diff)
	}
}

func TestNormalizeForOpenTofu_references(t *testing.T) {
	t.Parallel()
	requirements := []*allowlist.Requirement{
		{Provider: "registry.terraform.io/hashicorp/null", Constraint: "3.2.3", Source: "root"},
		{Provider: "registry.terraform.io/hashicorp/null", Source: "state"},
	}
	// keeps state addresses referenced by the configuration
	if diff := cmp.Diff(requirements, allowlist.NormalizeForOpenTofu(requirements, false)); diff != "" {
		t.Fatal(diff)
	}
	// keeps all addresses if the translation is disabled
	stateOnly := requirements[1:]
	if diff := cmp.Diff(stateOnly, allowlist.NormalizeForOpenTofu(stateOnly, true)); diff != "" {
		t.Fatal(diff)
	}
}

func TestParseInitJSON_tf115(t *testing.T) {
	t.Parallel()
	want := []*allowlist.Requirement{
		{Provider: "registry.terraform.io/hashicorp/time", Source: "configuration"},
		{Provider: "registry.terraform.io/hashicorp/google", Constraint: "~> 7.0", Source: "configuration"},
		{Provider: "registry.terraform.io/hashicorp/random", Source: "configuration"},
		{Provider: "registry.terraform.io/hashicorp/null", Constraint: ">= 3.1.0, ~> 3.2", Source: "configuration"},
	}
	if diff := cmp.Diff(want, allowlist.ParseInitJSON(readTestdata(t, "init-json-tf115.txt"))); diff != "" {
		t.Fatal(diff)
	}
}

func TestParseInitJSON_others(t *testing.T) {
	t.Parallel()
	line := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	output := strings.Join([]string{
		"not json",
		"{invalid",
		line(map[string]any{"@message": 1}),
		line(map[string]any{"@message": `Finding matching versions for provider: example.com/foo/bar, version_constraint: "1.0.0"`}),
		line(map[string]any{"@message": "example.com/foo/baz: Finding latest version..."}),
	}, "\n")
	want := []*allowlist.Requirement{
		{Provider: "example.com/foo/bar", Constraint: "1.0.0", Source: "configuration"},
		{Provider: "example.com/foo/baz", Source: "configuration"},
	}
	if diff := cmp.Diff(want, allowlist.ParseInitJSON(output)); diff != "" {
		t.Fatal(diff)
	}
}
