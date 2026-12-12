package allowlist_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/suzuki-shunsuke/tfpal/pkg/allowlist"
)

const (
	nullAddr = "registry.terraform.io/hashicorp/null"
	timeAddr = "registry.terraform.io/hashicorp/time"
)

func testLock() *allowlist.LockFile {
	return &allowlist.LockFile{
		Platforms: []string{"linux_amd64"},
		Providers: []*allowlist.LockedProvider{
			{
				Provider: nullAddr,
				Versions: []*allowlist.LockedVersion{
					{Version: "3.2.3", ZH: []string{"zh:b"}, H1: map[string]string{"linux_amd64": "h1:a"}},
				},
			},
			{
				Provider: timeAddr,
				Versions: []*allowlist.LockedVersion{
					{Version: "0.12.1", ZH: []string{"zh:only"}, H1: map[string]string{}},
				},
			},
		},
	}
}

func multiLock() *allowlist.LockFile {
	return &allowlist.LockFile{
		Platforms: []string{"linux_amd64"},
		Providers: []*allowlist.LockedProvider{
			{
				Provider: nullAddr,
				Versions: []*allowlist.LockedVersion{
					{Version: "3.2.2", ZH: []string{}, H1: map[string]string{"linux_amd64": "h1:322"}},
					{Version: "3.2.3", ZH: []string{}, H1: map[string]string{"linux_amd64": "h1:323"}},
					{Version: "3.3.0", ZH: []string{}, H1: map[string]string{"linux_amd64": "h1:330"}},
					{Version: "4.0.0", ZH: []string{}, H1: map[string]string{"linux_amd64": "h1:400"}},
				},
			},
		},
	}
}

func versionsOf(providers []*allowlist.LockedHCLProvider) []string {
	ret := make([]string, len(providers))
	for i, p := range providers {
		ret[i] = p.Version
	}
	return ret
}

func TestCheckRequirements(t *testing.T) { //nolint:funlen,cyclop
	t.Parallel()
	t.Run("selects the version pinned in the root module", func(t *testing.T) {
		t.Parallel()
		providers, errs := allowlist.CheckRequirements([]*allowlist.Requirement{
			{Provider: nullAddr, Constraint: "3.2.3", Source: "root"},
			{Provider: nullAddr, Constraint: ">= 3.0.0", Source: "module.m"},
			{Provider: "terraform.io/builtin/terraform", Source: "root"},
		}, testLock(), nil)
		if len(errs) != 0 {
			t.Fatal(errs)
		}
		want := []*allowlist.LockedHCLProvider{
			{
				Provider:       nullAddr,
				Version:        "3.2.3",
				Constraints:    ">= 3.0.0, 3.2.3",
				HasConstraints: true,
				Hashes:         []string{"h1:a", "zh:b"},
			},
		}
		if diff := cmp.Diff(want, providers); diff != "" {
			t.Fatal(diff)
		}
	})

	t.Run("selects the latest allowed version satisfying all constraints", func(t *testing.T) {
		t.Parallel()
		providers, errs := allowlist.CheckRequirements([]*allowlist.Requirement{
			{Provider: nullAddr, Constraint: "~> 3.2", Source: "root"},
			{Provider: nullAddr, Constraint: "!= 3.3.0", Source: "module.m"},
		}, multiLock(), nil)
		if len(errs) != 0 {
			t.Fatal(errs)
		}
		want := []*allowlist.LockedHCLProvider{
			{
				Provider:       nullAddr,
				Version:        "3.2.3",
				Constraints:    "~> 3.2, != 3.3.0",
				HasConstraints: true,
				Hashes:         []string{"h1:323"},
			},
		}
		if diff := cmp.Diff(want, providers); diff != "" {
			t.Fatal(diff)
		}
	})

	t.Run("keeps the version in the existing lock file if it is a candidate", func(t *testing.T) {
		t.Parallel()
		reqs := []*allowlist.Requirement{{Provider: nullAddr, Constraint: "~> 3.2", Source: "root"}}
		providers, _ := allowlist.CheckRequirements(reqs, multiLock(), []*allowlist.LockedHCLProvider{
			{Provider: nullAddr, Version: "3.2.2"},
		})
		if diff := cmp.Diff([]string{"3.2.2"}, versionsOf(providers)); diff != "" {
			t.Fatal(diff)
		}
		// 4.0.0 doesn't satisfy the constraint, so the latest candidate is selected
		providers, _ = allowlist.CheckRequirements(reqs, multiLock(), []*allowlist.LockedHCLProvider{
			{Provider: nullAddr, Version: "4.0.0"},
		})
		if diff := cmp.Diff([]string{"3.3.0"}, versionsOf(providers)); diff != "" {
			t.Fatal(diff)
		}
	})

	t.Run("selects an allowed version for providers without constraints", func(t *testing.T) {
		t.Parallel()
		providers, errs := allowlist.CheckRequirements([]*allowlist.Requirement{
			{Provider: nullAddr, Source: "module.m"},
			{Provider: nullAddr, Source: "state"},
		}, multiLock(), nil)
		if len(errs) != 0 {
			t.Fatal(errs)
		}
		want := []*allowlist.LockedHCLProvider{
			{Provider: nullAddr, Version: "4.0.0", Hashes: []string{"h1:400"}},
		}
		if diff := cmp.Diff(want, providers); diff != "" {
			t.Fatal(diff)
		}
	})

	t.Run("fails if no allowed version satisfies the constraints", func(t *testing.T) {
		t.Parallel()
		providers, errs := allowlist.CheckRequirements([]*allowlist.Requirement{
			{Provider: nullAddr, Constraint: ">= 3.2.0", Source: "root"},
			{Provider: nullAddr, Constraint: "< 3.2.0", Source: "test.tests.a.run.setup"},
			{Provider: "registry.terraform.io/hashicorp/random", Source: "state"},
		}, testLock(), nil)
		if providers != nil {
			t.Fatalf("providers must be nil: %v", providers)
		}
		want := []string{
			"no allowed version of " + nullAddr + " satisfies the version constraints: >= 3.2.0 (the root module), < 3.2.0 (the test test.tests.a.run.setup); allowed versions: 3.2.3. Add a version to the provider allowlist file and merge it first, or change the version constraints",
			"no allowed version of registry.terraform.io/hashicorp/random satisfies the version constraints: any version (the state); no version is allowed. Add a version to the provider allowlist file and merge it first, or change the version constraints",
		}
		if diff := cmp.Diff(want, errs); diff != "" {
			t.Fatal(diff)
		}
	})

	t.Run("fails if a version constraint is invalid", func(t *testing.T) {
		t.Parallel()
		_, errs := allowlist.CheckRequirements([]*allowlist.Requirement{
			{Provider: nullAddr, Constraint: "3.2.3+abc", Source: "module.m"},
		}, testLock(), nil)
		want := []string{nullAddr + " (module.m): invalid version constraint: 3.2.3+abc (build metadata isn't supported)"}
		if diff := cmp.Diff(want, errs); diff != "" {
			t.Fatal(diff)
		}
	})

	t.Run("fails if the selected version has no h1: hash", func(t *testing.T) {
		t.Parallel()
		_, errs := allowlist.CheckRequirements([]*allowlist.Requirement{
			{Provider: timeAddr, Constraint: "0.12.1", Source: "root"},
		}, testLock(), nil)
		want := []string{timeAddr + " 0.12.1 has no h1: hash in the provider allowlist lock file"}
		if diff := cmp.Diff(want, errs); diff != "" {
			t.Fatal(diff)
		}
	})
}

func TestCheckExistingLock(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		locked []*allowlist.LockedHCLProvider
		want   []string
	}{
		{
			name:   "accepts a lock file whose hashes are a subset of the allowed hashes",
			locked: []*allowlist.LockedHCLProvider{{Provider: nullAddr, Version: "3.2.3", Hashes: []string{"h1:a"}}},
		},
		{
			name:   "ignores builtin providers",
			locked: []*allowlist.LockedHCLProvider{{Provider: "terraform.io/builtin/terraform", Version: "1.0.0"}},
		},
		{
			name:   "rejects versions which aren't allowed",
			locked: []*allowlist.LockedHCLProvider{{Provider: nullAddr, Version: "3.2.2", Hashes: []string{"h1:a"}}},
			want:   []string{".terraform.lock.hcl contains " + nullAddr + " 3.2.2, which isn't allowed"},
		},
		{
			name:   "rejects unknown hashes and missing h1: hashes",
			locked: []*allowlist.LockedHCLProvider{{Provider: nullAddr, Version: "3.2.3", Hashes: []string{"zh:b", "zh:x"}}},
			want: []string{
				".terraform.lock.hcl contains hashes of " + nullAddr + " 3.2.3 which aren't in the provider allowlist lock file: zh:x",
				".terraform.lock.hcl has no h1: hash of " + nullAddr + " 3.2.3",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if diff := cmp.Diff(tt.want, allowlist.CheckExistingLock(tt.locked, testLock())); diff != "" {
				t.Fatal(diff)
			}
		})
	}
}
