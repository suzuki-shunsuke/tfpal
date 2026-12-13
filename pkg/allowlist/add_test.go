package allowlist_test

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/suzuki-shunsuke/tfpal/pkg/allowlist"
)

func TestAddToAllowlist(t *testing.T) { //nolint:funlen
	t.Parallel()
	tests := []*addToAllowlistTest{
		{
			name: "keeps comments, blank lines, and indents",
			content: `# The allow list
platforms:
    - linux_amd64 # CI

providers:
    # GitHub
    - provider: registry.terraform.io/integrations/github
      versions:
          - "6.12.0" # old
          # keep this comment
    - provider: registry.terraform.io/hashicorp/null
      versions:
          - 3.2.3
    # the end
`,
			additions: []*allowlist.Addition{
				{Provider: "registry.terraform.io/integrations/github", Versions: []string{"6.13.0", "6.12.0"}},
				{Provider: "registry.terraform.io/hashicorp/null", Versions: []string{"3.2.4"}},
				{Provider: "registry.terraform.io/hashicorp/aws", Versions: []string{"6.21.0", "6.20.0"}},
			},
			want: `# The allow list
platforms:
    - linux_amd64 # CI

providers:
    # GitHub
    - provider: registry.terraform.io/integrations/github
      versions:
          - "6.12.0" # old
          # keep this comment
          - "6.13.0"
    - provider: registry.terraform.io/hashicorp/null
      versions:
          - 3.2.3
          - "3.2.4"
    # the end
    - provider: registry.terraform.io/hashicorp/aws
      versions:
        - "6.20.0"
        - "6.21.0"
`,
		},
		{
			name: "empty flow sequences",
			content: `platforms: [linux_amd64]
providers:
  - provider: registry.terraform.io/hashicorp/null
    versions: []
`,
			additions: []*allowlist.Addition{
				{Provider: "registry.terraform.io/hashicorp/null", Versions: []string{"3.2.3"}},
			},
			want: `platforms: [linux_amd64]
providers:
  - provider: registry.terraform.io/hashicorp/null
    versions:
      - "3.2.3"
`,
		},
		{
			name: "empty providers",
			content: `platforms:
  - linux_amd64
providers: [] # nothing yet
`,
			additions: []*allowlist.Addition{
				{Provider: "registry.terraform.io/hashicorp/null", Versions: []string{"3.2.3"}},
			},
			want: `platforms:
  - linux_amd64
providers: # nothing yet
  - provider: registry.terraform.io/hashicorp/null
    versions:
      - "3.2.3"
`,
		},
		{
			name: "nothing to add",
			content: `platforms: [linux_amd64]
providers:
  - provider: registry.terraform.io/hashicorp/null
    versions: ["3.2.3"]
`,
			additions: []*allowlist.Addition{
				{Provider: "registry.terraform.io/hashicorp/null", Versions: []string{"3.2.3"}},
			},
			want: `platforms: [linux_amd64]
providers:
  - provider: registry.terraform.io/hashicorp/null
    versions: ["3.2.3"]
`,
		},
		{
			name: "non-empty flow sequence",
			content: `platforms: [linux_amd64]
providers:
  - provider: registry.terraform.io/hashicorp/null
    versions: ["3.2.3"]
`,
			additions: []*allowlist.Addition{
				{Provider: "registry.terraform.io/hashicorp/null", Versions: []string{"3.2.4"}},
			},
			wantErr: "flow style",
		},
		{
			name: "invalid address",
			content: `platforms: [linux_amd64]
providers: []
`,
			additions: []*allowlist.Addition{
				{Provider: "registry.terraform.io/Hashicorp/null", Versions: []string{"3.2.4"}},
			},
			wantErr: "invalid",
		},
		{
			name: "empty flow sequence with a space",
			content: `platforms: [linux_amd64]
providers: [ ]
`,
			additions: []*allowlist.Addition{
				{Provider: "registry.terraform.io/hashicorp/null", Versions: []string{"3.2.3"}},
			},
			want: `platforms: [linux_amd64]
providers:
  - provider: registry.terraform.io/hashicorp/null
    versions:
      - "3.2.3"
`,
		},
		{
			name: "empty flow sequence over lines",
			content: `platforms: [linux_amd64]
providers: [
]
`,
			additions: []*allowlist.Addition{
				{Provider: "registry.terraform.io/hashicorp/null", Versions: []string{"3.2.3"}},
			},
			wantErr: "on one line",
		},
		{
			name: "a version and a new provider after the same line, and a flow sequence over lines before them",
			content: `platforms: [linux_amd64]
providers:
  - provider: registry.terraform.io/hashicorp/aws
    versions: [
      "6.20.0",
    ]
  - provider: registry.terraform.io/hashicorp/null
    versions:
      - "3.2.3"
`,
			additions: []*allowlist.Addition{
				{Provider: "registry.terraform.io/integrations/github", Versions: []string{"6.13.0"}},
				{Provider: "registry.terraform.io/hashicorp/null", Versions: []string{"3.2.4"}},
			},
			want: `platforms: [linux_amd64]
providers:
  - provider: registry.terraform.io/hashicorp/aws
    versions: [
      "6.20.0",
    ]
  - provider: registry.terraform.io/hashicorp/null
    versions:
      - "3.2.3"
      - "3.2.4"
  - provider: registry.terraform.io/integrations/github
    versions:
      - "6.13.0"
`,
		},
		{
			name: "a new provider after a flow sequence over lines",
			content: `platforms: [linux_amd64]
providers:
  - provider: registry.terraform.io/hashicorp/null
    versions: [
      "3.2.3",
    ]
`,
			additions: []*allowlist.Addition{
				{Provider: "registry.terraform.io/integrations/github", Versions: []string{"6.13.0"}},
			},
			want: `platforms: [linux_amd64]
providers:
  - provider: registry.terraform.io/hashicorp/null
    versions: [
      "3.2.3",
    ]
  - provider: registry.terraform.io/integrations/github
    versions:
      - "6.13.0"
`,
		},
		{
			name:    "no trailing newline",
			content: "platforms: [linux_amd64]\nproviders:\n  - provider: registry.terraform.io/hashicorp/null\n    versions:\n      - \"3.2.3\"",
			additions: []*allowlist.Addition{
				{Provider: "registry.terraform.io/hashicorp/null", Versions: []string{"3.2.4"}},
			},
			want: "platforms: [linux_amd64]\nproviders:\n  - provider: registry.terraform.io/hashicorp/null\n    versions:\n      - \"3.2.3\"\n      - \"3.2.4\"",
		},
	}
	runAddToAllowlistTests(t, tests)
}

func TestAddToAllowlist_lineEnding(t *testing.T) { //nolint:funlen
	t.Parallel()
	crlf := func(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }
	tests := []*addToAllowlistTest{
		{
			name: "CRLF",
			content: crlf(`platforms:
  - linux_amd64
providers:
  - provider: registry.terraform.io/hashicorp/aws
    versions:
      - "5.0.0"
`),
			additions: []*allowlist.Addition{
				{Provider: "registry.terraform.io/hashicorp/aws", Versions: []string{"6.0.0"}},
				{Provider: "registry.terraform.io/hashicorp/null", Versions: []string{"3.2.0"}},
			},
			want: crlf(`platforms:
  - linux_amd64
providers:
  - provider: registry.terraform.io/hashicorp/aws
    versions:
      - "5.0.0"
      - "6.0.0"
  - provider: registry.terraform.io/hashicorp/null
    versions:
      - "3.2.0"
`),
		},
		{
			name: "CRLF empty providers",
			content: crlf(`platforms:
  - linux_amd64
providers: [] # nothing yet
`),
			additions: []*allowlist.Addition{
				{Provider: "registry.terraform.io/hashicorp/null", Versions: []string{"3.2.3"}},
			},
			want: crlf(`platforms:
  - linux_amd64
providers: # nothing yet
  - provider: registry.terraform.io/hashicorp/null
    versions:
      - "3.2.3"
`),
		},
		{
			name: "CRLF empty versions",
			content: crlf(`platforms: [linux_amd64]
providers:
  - provider: registry.terraform.io/hashicorp/null
    versions: [] # c
`),
			additions: []*allowlist.Addition{
				{Provider: "registry.terraform.io/hashicorp/null", Versions: []string{"3.2.3"}},
			},
			want: crlf(`platforms: [linux_amd64]
providers:
  - provider: registry.terraform.io/hashicorp/null
    versions: # c
      - "3.2.3"
`),
		},
		{
			name:    "mixed line endings follow the first line break",
			content: "platforms: [linux_amd64]\nproviders:\r\n  - provider: registry.terraform.io/hashicorp/null\r\n    versions: []\r\n  - provider: registry.terraform.io/hashicorp/aws\r\n    versions:\r\n      - \"5.0.0\"\r\n",
			additions: []*allowlist.Addition{
				{Provider: "registry.terraform.io/hashicorp/null", Versions: []string{"3.2.3"}},
				{Provider: "registry.terraform.io/hashicorp/aws", Versions: []string{"6.0.0"}},
			},
			want: "platforms: [linux_amd64]\nproviders:\r\n  - provider: registry.terraform.io/hashicorp/null\r\n    versions:\r\n      - \"3.2.3\"\n  - provider: registry.terraform.io/hashicorp/aws\r\n    versions:\r\n      - \"5.0.0\"\r\n      - \"6.0.0\"\n",
		},
		{
			name:    "CRLF without trailing newline",
			content: "platforms: [linux_amd64]\r\nproviders:\r\n  - provider: registry.terraform.io/hashicorp/null\r\n    versions:\r\n      - \"3.2.3\"",
			additions: []*allowlist.Addition{
				{Provider: "registry.terraform.io/hashicorp/null", Versions: []string{"3.2.4"}},
				{Provider: "registry.terraform.io/integrations/github", Versions: []string{"6.13.0"}},
			},
			want: "platforms: [linux_amd64]\r\nproviders:\r\n  - provider: registry.terraform.io/hashicorp/null\r\n    versions:\r\n      - \"3.2.3\"\r\n      - \"3.2.4\"\r\n  - provider: registry.terraform.io/integrations/github\r\n    versions:\r\n      - \"6.13.0\"",
		},
		{
			name:    "CRLF empty providers without trailing newline",
			content: "platforms: [linux_amd64]\r\nproviders: []",
			additions: []*allowlist.Addition{
				{Provider: "registry.terraform.io/hashicorp/null", Versions: []string{"3.2.3"}},
			},
			want: "platforms: [linux_amd64]\r\nproviders:\r\n  - provider: registry.terraform.io/hashicorp/null\r\n    versions:\r\n      - \"3.2.3\"",
		},
	}
	runAddToAllowlistTests(t, tests)
}

type addToAllowlistTest struct {
	name      string
	content   string
	additions []*allowlist.Addition
	want      string
	wantErr   string
}

func runAddToAllowlistTests(t *testing.T, tests []*addToAllowlistTest) {
	t.Helper()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := allowlist.AddToAllowlist([]byte(tt.content), "tf-provider-allowlist.yaml", tt.additions)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("expected an error containing %q, got %v", tt.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Fatal(diff)
			}
		})
	}
}

func TestNewAllowlistFile(t *testing.T) {
	t.Parallel()
	got := allowlist.NewAllowlistFile([]string{"linux_amd64", "darwin_arm64"}, []*allowlist.Addition{
		{Provider: "registry.terraform.io/integrations/github", Versions: []string{"6.13.0", "6.9.0"}},
		{Provider: "registry.terraform.io/hashicorp/aws", Versions: []string{"6.20.0"}},
	})
	want := `platforms:
  - linux_amd64
  - darwin_arm64
providers:
  - provider: registry.terraform.io/hashicorp/aws
    versions:
      - "6.20.0"
  - provider: registry.terraform.io/integrations/github
    versions:
      - "6.9.0"
      - "6.13.0"
`
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatal(diff)
	}
	if _, err := allowlist.ParseAllowlistFile([]byte(got), "x"); err != nil {
		t.Fatal(err)
	}
	if got := allowlist.NewAllowlistFile([]string{"linux_amd64"}, nil); got != "platforms:\n  - linux_amd64\nproviders: []\n" {
		t.Fatal(got)
	}
}
