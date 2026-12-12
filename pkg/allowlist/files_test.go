package allowlist_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/suzuki-shunsuke/tfpal/pkg/allowlist"
)

const validAllowlist = `platforms:
  - linux_amd64
providers:
  - provider: registry.terraform.io/integrations/github
    versions:
      - "6.12.0"
      - "6.13.0"
`

func TestParseAllowlistFile(t *testing.T) {
	t.Parallel()
	got, err := allowlist.ParseAllowlistFile([]byte(validAllowlist), "v.yaml")
	if err != nil {
		t.Fatal(err)
	}
	want := &allowlist.File{
		Platforms: []string{"linux_amd64"},
		Providers: []*allowlist.AllowedProvider{
			{Provider: "registry.terraform.io/integrations/github", Versions: []string{"6.12.0", "6.13.0"}},
		},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatal(diff)
	}
}

func TestParseAllowlistFile_invalid(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		content string
		want    string
	}{
		{"an address without the hostname", strings.Replace(validAllowlist, "registry.terraform.io/", "", 1), "v.yaml"},
		{"an address with upper case letters", strings.Replace(validAllowlist, "integrations", "Integrations", 1), "v.yaml"},
		{"a version range", strings.Replace(validAllowlist, `"6.12.0"`, `">= 6.12.0"`, 1), "v.yaml"},
		{"a prerelease version", strings.Replace(validAllowlist, "6.12.0", "6.12.0-beta1", 1), "v.yaml"},
		{"empty platforms", strings.Replace(validAllowlist, "  - linux_amd64\n", "", 1), "v.yaml"},
		{"a duplicate version", strings.Replace(validAllowlist, `"6.13.0"`, `"6.12.0"`, 1), "duplicate versions"},
		{"an unknown field", validAllowlist + "foo: bar\n", "v.yaml"},
		{"an empty file", "", "v.yaml"},
		{
			"duplicate providers",
			`platforms: [linux_amd64]
providers:
  - provider: registry.terraform.io/hashicorp/null
    versions: ["3.2.3"]
  - provider: registry.terraform.io/hashicorp/null
    versions: ["3.2.2"]
`,
			"duplicate providers",
		},
		{
			"a version read as a number",
			`platforms: [linux_amd64]
providers:
  - provider: registry.terraform.io/hashicorp/null
    versions: [3.2]
`,
			"v.yaml",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := allowlist.ParseAllowlistFile([]byte(tt.content), "v.yaml")
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("got %v, want an error containing %q", err, tt.want)
			}
		})
	}
}

func TestRenderLockFile(t *testing.T) {
	t.Parallel()
	got := allowlist.RenderLockFile(&allowlist.LockFile{
		Platforms: []string{"linux_amd64", "darwin_arm64"},
		Providers: []*allowlist.LockedProvider{
			{
				Provider: "registry.terraform.io/integrations/github",
				Versions: []*allowlist.LockedVersion{
					{
						Version: "6.13.0",
						ZH:      []string{"zh:b", "zh:a"},
						H1:      map[string]string{"linux_amd64": "h1:l", "darwin_arm64": "h1:d"},
					},
					{Version: "6.9.0", ZH: []string{"zh:c"}, H1: map[string]string{"linux_amd64": "h1:c"}},
				},
			},
			{
				Provider: "registry.terraform.io/hashicorp/null",
				Versions: []*allowlist.LockedVersion{
					{Version: "3.2.3", ZH: []string{"zh:e"}, H1: map[string]string{"linux_amd64": "h1:e"}},
				},
			},
		},
	})
	// The same as tfaction renders
	want := `# This file is generated. Don't edit it.
platforms:
  - "darwin_arm64"
  - "linux_amd64"
providers:
  - provider: "registry.terraform.io/hashicorp/null"
    versions:
      - version: "3.2.3"
        zh:
          - "zh:e"
        h1:
          linux_amd64: "h1:e"
  - provider: "registry.terraform.io/integrations/github"
    versions:
      - version: "6.9.0"
        zh:
          - "zh:c"
        h1:
          linux_amd64: "h1:c"
      - version: "6.13.0"
        zh:
          - "zh:a"
          - "zh:b"
        h1:
          darwin_arm64: "h1:d"
          linux_amd64: "h1:l"
`
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatal(diff)
	}
}

func TestRenderLockFile_roundTrip(t *testing.T) {
	t.Parallel()
	lock := &allowlist.LockFile{
		Platforms: []string{"linux_amd64"},
		Providers: []*allowlist.LockedProvider{
			{
				Provider: "registry.terraform.io/hashicorp/null",
				Versions: []*allowlist.LockedVersion{
					{Version: "3.2.3", ZH: []string{"zh:e"}, H1: map[string]string{"linux_amd64": "h1:d"}},
				},
			},
		},
	}
	got, err := allowlist.ParseLockFile([]byte(allowlist.RenderLockFile(lock)), "l.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(lock, got); diff != "" {
		t.Fatal(diff)
	}
}

func TestRenderLockFile_empty(t *testing.T) {
	t.Parallel()
	got := allowlist.RenderLockFile(&allowlist.LockFile{})
	want := "# This file is generated. Don't edit it.\nplatforms: []\nproviders: []\n"
	if got != want {
		t.Fatalf("got %q", got)
	}
	if _, err := allowlist.ParseLockFile([]byte(got), "l.yaml"); err != nil {
		t.Fatal(err)
	}
}

func TestParseLockFile_invalid(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		content string
	}{
		{
			"an h1: hash in zh",
			`platforms: [linux_amd64]
providers:
  - provider: registry.terraform.io/hashicorp/null
    versions:
      - version: "3.2.3"
        zh: ["h1:x"]
        h1: {}
`,
		},
		{
			"an invalid platform",
			`platforms: [linux_amd64]
providers:
  - provider: registry.terraform.io/hashicorp/null
    versions:
      - version: "3.2.3"
        zh: []
        h1: {linux: "h1:x"}
`,
		},
		{
			"the old format",
			`platforms: [linux_amd64]
providers:
  - provider: registry.terraform.io/hashicorp/null
    versions:
      - version: "3.2.3"
        hashes: ["h1:x"]
`,
		},
		{
			"an unknown top level field",
			`platforms: [linux_amd64]
providers: []
schema_version: 2
`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := allowlist.ParseLockFile([]byte(tt.content), "l.yaml")
			if err == nil || !strings.Contains(err.Error(), "l.yaml is invalid") {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestFindHashes(t *testing.T) {
	t.Parallel()
	lock := &allowlist.LockFile{
		Platforms: []string{"linux_amd64", "darwin_arm64"},
		Providers: []*allowlist.LockedProvider{
			{
				Provider: "registry.terraform.io/hashicorp/null",
				Versions: []*allowlist.LockedVersion{
					{
						Version: "3.2.3",
						ZH:      []string{"zh:a", "zh:b"},
						H1:      map[string]string{"linux_amd64": "h1:l", "darwin_arm64": "h1:d"},
					},
				},
			},
		},
	}
	got := allowlist.FindHashes(lock, "registry.terraform.io/hashicorp/null", "3.2.3")
	slices.Sort(got)
	if diff := cmp.Diff([]string{"h1:d", "h1:l", "zh:a", "zh:b"}, got); diff != "" {
		t.Fatal(diff)
	}
	if got := allowlist.FindHashes(lock, "registry.terraform.io/hashicorp/null", "3.2.2"); got != nil {
		t.Fatalf("got %v", got)
	}
	if got := allowlist.FindHashes(lock, "registry.opentofu.org/hashicorp/null", "3.2.3"); got != nil {
		t.Fatalf("got %v", got)
	}
}

func TestCompareVersions(t *testing.T) {
	t.Parallel()
	if allowlist.CompareVersions("6.9.0", "6.13.0") >= 0 {
		t.Error("6.9.0 must be less than 6.13.0")
	}
	if allowlist.CompareVersions("6.13.0", "6.13.0") != 0 {
		t.Error("6.13.0 must equal 6.13.0")
	}
	if allowlist.CompareVersions("7.0.0", "6.13.0") <= 0 {
		t.Error("7.0.0 must be greater than 6.13.0")
	}
}

func TestParseFiles_required(t *testing.T) {
	t.Parallel()
	allowlistTests := map[string]string{
		"no providers": "platforms: [linux_amd64]\n",
		"no versions":  "platforms: [linux_amd64]\nproviders:\n  - provider: registry.terraform.io/hashicorp/null\n",
	}
	for name, content := range allowlistTests {
		t.Run("allowlist "+name, func(t *testing.T) {
			t.Parallel()
			if _, err := allowlist.ParseAllowlistFile([]byte(content), "v.yaml"); err == nil || !strings.Contains(err.Error(), "required") {
				t.Fatalf("got %v", err)
			}
		})
	}
	lockTests := map[string]string{
		"no platforms": "providers: []\n",
		"no providers": "platforms: []\n",
		"no versions":  "platforms: []\nproviders:\n  - provider: registry.terraform.io/hashicorp/null\n",
		"no zh":        "platforms: []\nproviders:\n  - provider: registry.terraform.io/hashicorp/null\n    versions:\n      - version: \"3.2.3\"\n        h1: {}\n",
	}
	for name, content := range lockTests {
		t.Run("lock "+name, func(t *testing.T) {
			t.Parallel()
			if _, err := allowlist.ParseLockFile([]byte(content), "l.yaml"); err == nil || !strings.Contains(err.Error(), "required") {
				t.Fatalf("got %v", err)
			}
		})
	}
	if _, err := allowlist.ParseAllowlistFile([]byte("platforms: [linux_amd64]\nproviders: []\n"), "v.yaml"); err != nil {
		t.Fatalf("an empty providers must be valid: %v", err)
	}
}

// The files in testdata/lock-yaml are rendered by renderLockFile of tfaction (PR #4659).
// RenderLockFile must render the same bytes.
func TestRenderLockFile_golden(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob(filepath.Join("testdata", "lock-yaml", "*.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no golden file")
	}
	for _, file := range files {
		t.Run(filepath.Base(file), func(t *testing.T) {
			t.Parallel()
			content := readTestdata(t, filepath.Join("lock-yaml", filepath.Base(file)))
			lock, err := allowlist.ParseLockFile([]byte(content), file)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(content, allowlist.RenderLockFile(lock)); diff != "" {
				t.Fatal(diff)
			}
		})
	}
}
