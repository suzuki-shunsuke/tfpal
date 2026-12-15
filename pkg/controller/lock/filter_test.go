package lock_test

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/suzuki-shunsuke/tfpal/pkg/controller/lock"
)

func TestNewProviderFilter_invalid(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		include []string
		exclude []string
		want    string
	}{
		{name: "one part", include: []string{"aws"}, want: `--include "aws" must be <namespace>/<type> or <hostname>/<namespace>/<type>`},
		{name: "a wildcard alone", exclude: []string{"*"}, want: `--exclude "*" must be`},
		{name: "four parts", include: []string{"a/b/c/d"}, want: "must be"},
		{name: "an empty part", include: []string{"hashicorp/"}, want: `--include "hashicorp/" has an empty part`},
		{name: "an empty hostname", exclude: []string{"/hashicorp/aws"}, want: "has an empty part"},
		{name: "a bad pattern", include: []string{"hashicorp/[aws"}, want: `--include "hashicorp/[aws" is an invalid pattern`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := lock.NewProviderFilter(tt.include, tt.exclude)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("want an error containing %q, got %v", tt.want, err)
			}
		})
	}
}

func TestProviderFilter_Selected(t *testing.T) {
	t.Parallel()
	const (
		aws     = "registry.terraform.io/hashicorp/aws"
		tofuAWS = "registry.opentofu.org/hashicorp/aws"
		random  = "registry.terraform.io/hashicorp/random"
		private = "app.example.com/hashicorp/aws"
		other   = "registry.terraform.io/integrations/github"
	)
	all := []string{aws, tofuAWS, random, private, other}
	tests := []struct {
		name    string
		include []string
		exclude []string
		want    []string
	}{
		{name: "no pattern", want: all},
		{name: "namespace/type matches the default registries", include: []string{"hashicorp/aws"}, want: []string{aws, tofuAWS}},
		{name: "hostname/namespace/type matches the full address", include: []string{"app.example.com/hashicorp/aws"}, want: []string{private}},
		{name: "glob in the type", include: []string{"hashicorp/*"}, want: []string{aws, tofuAWS, random}},
		{name: "glob in all parts", include: []string{"*/*/*"}, want: all},
		{name: "glob in the hostname", include: []string{"*/hashicorp/*"}, want: []string{aws, tofuAWS, random, private}},
		{name: "exclude", exclude: []string{"hashicorp/aws"}, want: []string{random, private, other}},
		{name: "exclude wins over include", include: []string{"hashicorp/*"}, exclude: []string{"hashicorp/aws"}, want: []string{random}},
		{name: "multiple includes", include: []string{"hashicorp/random", "integrations/github"}, want: []string{random, other}},
		{name: "case sensitive", include: []string{"HashiCorp/AWS"}, want: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f, err := lock.NewProviderFilter(tt.include, tt.exclude)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, a := range all {
				if f.Selected(a) {
					got = append(got, a)
				}
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Fatal(diff)
			}
			if u := f.Unmatched(); len(u) != 0 {
				t.Fatalf("Selected must not record matches: %v", u)
			}
		})
	}
}

func TestProviderFilter_Unmatched(t *testing.T) { //nolint:funlen
	t.Parallel()
	const (
		aws    = "registry.terraform.io/hashicorp/aws"
		random = "registry.terraform.io/hashicorp/random"
	)
	tests := []struct {
		name    string
		include []string
		exclude []string
		records [][]string
		want    []string
	}{
		{
			name:    "nothing is reported if no directory is listed",
			include: []string{"hashicorp/foo"},
		},
		{
			name:    "a pattern matching no provider",
			include: []string{"hashicorp/aws", "hashicorp/foo"},
			exclude: []string{"hashicorp/bar"},
			records: [][]string{{aws}},
			want:    []string{"--include hashicorp/foo", "--exclude hashicorp/bar"},
		},
		{
			name:    "overlapping includes are checked independently",
			include: []string{"hashicorp/*", "hashicorp/aws"},
			records: [][]string{{aws}},
		},
		{
			name:    "an exclude matching a provider which no include selects is matched",
			include: []string{"hashicorp/aws"},
			exclude: []string{"hashicorp/random"},
			records: [][]string{{aws, random}},
		},
		{
			name:    "matches in any directory count",
			include: []string{"hashicorp/aws", "hashicorp/random"},
			records: [][]string{{aws}, {}, {random}},
		},
		{
			name:    "a directory without providers counts as listed",
			include: []string{"hashicorp/aws"},
			records: [][]string{{}},
			want:    []string{"--include hashicorp/aws"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f, err := lock.NewProviderFilter(tt.include, tt.exclude)
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range tt.records {
				f.Record(r)
			}
			if diff := cmp.Diff(tt.want, f.Unmatched()); diff != "" {
				t.Fatal(diff)
			}
		})
	}
}
