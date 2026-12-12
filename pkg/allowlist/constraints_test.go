package allowlist_test

import (
	"strings"
	"testing"

	"github.com/suzuki-shunsuke/tfpal/pkg/allowlist"
)

func TestSatisfies(t *testing.T) {
	t.Parallel()
	tests := []struct {
		version    string
		constraint string
		want       bool
	}{
		{"3.2.3", "", true},
		{"3.2.3", "3.2.3", true},
		{"3.2.3", "= 3.2.3", true},
		{"3.2.3", "=3.2.3", true},
		{"3.2.4", "3.2.3", false},
		{"3.2.3", "!= 3.2.3", false},
		{"3.2.4", "!= 3.2.3", true},
		{"3.2.3", ">= 3.0", true},
		{"2.9.9", ">= 3.0", false},
		{"3.0.0", "> 3.0.0", false},
		{"3.0.1", "> 3.0.0", true},
		{"3.9.9", "< 4", true},
		{"4.0.0", "< 4", false},
		{"4.0.0", "<= 4.0.0", true},
		// ~> with two parts allows the minor version to increase
		{"3.2.0", "~> 3.2", true},
		{"3.9.0", "~> 3.2", true},
		{"4.0.0", "~> 3.2", false},
		{"3.1.9", "~> 3.2", false},
		// ~> with three parts allows only the patch version to increase
		{"3.2.9", "~> 3.2.1", true},
		{"3.3.0", "~> 3.2.1", false},
		{"3.2.0", "~> 3.2.1", false},
		// ~> with one part is the same as ~> X.0
		{"3.9.0", "~> 3", true},
		{"4.0.0", "~> 3", false},
		// omitted parts of = and != are zero, as Terraform does
		{"3.0.0", "= 3", true},
		{"3.5.1", "= 3", false},
		{"3.2.5", "!= 3.2", true},
		{"3.2.0", "!= 3.2", false},
		{"3.3.2", ">= 3.0.0, ~> 3.2, != 3.2.2", true},
		{"3.2.2", ">= 3.0.0, ~> 3.2, != 3.2.2", false},
		// a release doesn't equal a prerelease
		{"1.0.0", "1.0.0-beta1", false},
		{"1.0.0", "> 1.0.0-beta1", true},
	}
	for _, tt := range tests {
		t.Run(tt.version+" "+tt.constraint, func(t *testing.T) {
			t.Parallel()
			c, err := allowlist.ParseConstraints(tt.constraint)
			if err != nil {
				t.Fatal(err)
			}
			if got := allowlist.Satisfies(tt.version, []*allowlist.Constraint{c}); got != tt.want {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestParseConstraints_invalid(t *testing.T) {
	t.Parallel()
	tests := []struct {
		constraint string
		want       string
	}{
		{">= foo", "invalid version constraint"},
		{"3.6.0+abc", "build metadata isn't supported"},
	}
	for _, tt := range tests {
		t.Run(tt.constraint, func(t *testing.T) {
			t.Parallel()
			_, err := allowlist.ParseConstraints(tt.constraint)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("got %v, want an error containing %q", err, tt.want)
			}
		})
	}
}

func TestConstraintsString(t *testing.T) {
	t.Parallel()
	tests := []struct {
		constraints []string
		want        string
	}{
		// the same as Terraform v1.17.3 and OpenTofu v1.13.11 write in .terraform.lock.hcl
		{[]string{"~> 3.2, != 3.2.2", ">= 3.0.0"}, ">= 3.0.0, ~> 3.2, != 3.2.2"},
		{[]string{"= 3.2.3"}, "3.2.3"},
		{[]string{"3.2.3", "3.2.3"}, "3.2.3"},
		{[]string{">= 3.0", ">= 3.0.0"}, ">= 3.0.0"},
		{[]string{"~> 3"}, "~> 3.0"},
		{[]string{"~> 3.2.0"}, "~> 3.2.0"},
		{[]string{"< 4.0.0", "> 3.0.0", "3.5.0"}, "> 3.0.0, 3.5.0, < 4.0.0"},
		{
			[]string{">= 3.2.0", "~> 3.2.0", "~> 3.2", "<= 3.2.0", "3.2.0"},
			">= 3.2.0, 3.2.0, ~> 3.2.0, ~> 3.2, <= 3.2.0",
		},
		{[]string{""}, ""},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.constraints, " | "), func(t *testing.T) {
			t.Parallel()
			cs := make([]*allowlist.Constraint, len(tt.constraints))
			for i, s := range tt.constraints {
				c, err := allowlist.ParseConstraints(s)
				if err != nil {
					t.Fatal(err)
				}
				cs[i] = c
			}
			if got := allowlist.ConstraintsString(cs); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}
