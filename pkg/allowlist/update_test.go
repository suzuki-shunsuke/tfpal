package allowlist_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/suzuki-shunsuke/tfpal/pkg/allowlist"
)

const awsAddr = "registry.terraform.io/hashicorp/aws"

func awsLock(versions ...string) *allowlist.LockFile {
	vs := make([]*allowlist.LockedVersion, len(versions))
	for i, v := range versions {
		vs[i] = &allowlist.LockedVersion{Version: v, ZH: []string{}, H1: map[string]string{"linux_amd64": "h1:" + v}}
	}
	return &allowlist.LockFile{
		Platforms: []string{"linux_amd64"},
		Providers: []*allowlist.LockedProvider{{Provider: awsAddr, Versions: vs}},
	}
}

func TestParseUpdateLevel(t *testing.T) {
	t.Parallel()
	for s, want := range map[string]allowlist.UpdateLevel{
		"major": allowlist.UpdateMajor,
		"minor": allowlist.UpdateMinor,
		"patch": allowlist.UpdatePatch,
	} {
		got, err := allowlist.ParseUpdateLevel(s)
		if err != nil {
			t.Fatal(err)
		}
		if got != want || got.String() != s {
			t.Fatalf("ParseUpdateLevel(%q) = %v", s, got)
		}
	}
	for _, s := range []string{"", "Minor", "PATCH", "foo"} {
		if _, err := allowlist.ParseUpdateLevel(s); err == nil {
			t.Fatalf("ParseUpdateLevel(%q) must fail", s)
		}
	}
	var zero allowlist.UpdateLevel
	if zero != allowlist.UpdateMajor {
		t.Fatal("the zero value must be UpdateMajor")
	}
}

func TestSelectVersions_maxUpdate(t *testing.T) { //nolint:funlen
	t.Parallel()
	lock := awsLock("5.99.0", "5.99.1", "5.100.0", "6.0.0", "6.1.0")
	type want struct {
		version string
		report  *allowlist.BaseNotCandidate
	}
	tests := []struct {
		name       string
		base       string // empty means no base version
		constraint string
		major      want
		minor      want
		patch      want
	}{
		{
			name:  "base is a candidate",
			base:  "5.99.0",
			major: want{version: "6.1.0"},
			minor: want{version: "5.100.0"},
			patch: want{version: "5.99.1"},
		},
		{
			name:  "no newer version in the range keeps the base",
			base:  "5.100.0",
			major: want{version: "6.1.0"},
			minor: want{version: "5.100.0"},
			patch: want{version: "5.100.0"},
		},
		{
			name:  "base isn't allowed and an older version in the range is selected",
			base:  "5.99.2",
			major: want{version: "6.1.0"},
			minor: want{version: "5.100.0", report: &allowlist.BaseNotCandidate{Provider: awsAddr, BaseVersion: "5.99.2", NotAllowed: true, Selected: "5.100.0"}},
			patch: want{version: "5.99.1", report: &allowlist.BaseNotCandidate{Provider: awsAddr, BaseVersion: "5.99.2", NotAllowed: true, Selected: "5.99.1"}},
		},
		{
			name:  "base isn't allowed and no candidate is in the range of patch",
			base:  "5.98.0",
			major: want{version: "6.1.0"},
			minor: want{version: "5.100.0", report: &allowlist.BaseNotCandidate{Provider: awsAddr, BaseVersion: "5.98.0", NotAllowed: true, Selected: "5.100.0"}},
			patch: want{version: "6.1.0", report: &allowlist.BaseNotCandidate{Provider: awsAddr, BaseVersion: "5.98.0", NotAllowed: true, Selected: "6.1.0", BeyondRange: true}},
		},
		{
			name:  "base isn't allowed and no candidate is in the range",
			base:  "4.67.0",
			major: want{version: "6.1.0"},
			minor: want{version: "6.1.0", report: &allowlist.BaseNotCandidate{Provider: awsAddr, BaseVersion: "4.67.0", NotAllowed: true, Selected: "6.1.0", BeyondRange: true}},
			patch: want{version: "6.1.0", report: &allowlist.BaseNotCandidate{Provider: awsAddr, BaseVersion: "4.67.0", NotAllowed: true, Selected: "6.1.0", BeyondRange: true}},
		},
		{
			name:  "no base version",
			major: want{version: "6.1.0"},
			minor: want{version: "6.1.0"},
			patch: want{version: "6.1.0"},
		},
		{
			name:  "a base version which can't be parsed is ignored",
			base:  "foo",
			major: want{version: "6.1.0"},
			minor: want{version: "6.1.0"},
			patch: want{version: "6.1.0"},
		},
		{
			name:       "base doesn't satisfy the constraints",
			base:       "5.99.0",
			constraint: "~> 6.0",
			major:      want{version: "6.1.0"},
			minor:      want{version: "6.1.0", report: &allowlist.BaseNotCandidate{Provider: awsAddr, BaseVersion: "5.99.0", Selected: "6.1.0", BeyondRange: true}},
			patch:      want{version: "6.1.0", report: &allowlist.BaseNotCandidate{Provider: awsAddr, BaseVersion: "5.99.0", Selected: "6.1.0", BeyondRange: true}},
		},
	}
	for _, tt := range tests {
		for level, w := range map[allowlist.UpdateLevel]want{
			allowlist.UpdateMajor: tt.major,
			allowlist.UpdateMinor: tt.minor,
			allowlist.UpdatePatch: tt.patch,
		} {
			t.Run(tt.name+" "+level.String(), func(t *testing.T) {
				t.Parallel()
				sel := &allowlist.Selection{MaxUpdate: level}
				if tt.base != "" {
					sel.Base = []*allowlist.LockedHCLProvider{{Provider: awsAddr, Version: tt.base}}
				}
				reqs := []*allowlist.Requirement{{Provider: awsAddr, Constraint: tt.constraint, Source: "root"}}
				providers, reports, errs := allowlist.SelectVersions(reqs, lock, sel)
				if len(errs) != 0 {
					t.Fatal(errs)
				}
				if diff := cmp.Diff([]string{w.version}, versionsOf(providers)); diff != "" {
					t.Fatal(diff)
				}
				var wantReports []*allowlist.BaseNotCandidate
				if w.report != nil {
					wantReports = []*allowlist.BaseNotCandidate{w.report}
				}
				if diff := cmp.Diff(wantReports, reports); diff != "" {
					t.Fatal(diff)
				}
			})
		}
	}
}

func TestSelectVersions_maxUpdateZeroMajor(t *testing.T) {
	t.Parallel()
	// 0.x versions are compared by the numbers as they are: 0.1.0 -> 0.2.0 is a minor update
	lock := awsLock("0.1.0", "0.1.1", "0.2.0", "1.0.0")
	reqs := []*allowlist.Requirement{{Provider: awsAddr, Source: "root"}}
	base := []*allowlist.LockedHCLProvider{{Provider: awsAddr, Version: "0.1.0"}}
	for level, want := range map[allowlist.UpdateLevel]string{
		allowlist.UpdateMinor: "0.2.0",
		allowlist.UpdatePatch: "0.1.1",
	} {
		providers, _, errs := allowlist.SelectVersions(reqs, lock, &allowlist.Selection{Base: base, MaxUpdate: level})
		if len(errs) != 0 {
			t.Fatal(errs)
		}
		if diff := cmp.Diff([]string{want}, versionsOf(providers)); diff != "" {
			t.Fatal(level, diff)
		}
	}
}

func TestSelectVersions_keepWinsOverBase(t *testing.T) {
	t.Parallel()
	lock := awsLock("5.99.0", "5.100.0", "6.1.0")
	reqs := []*allowlist.Requirement{{Provider: awsAddr, Source: "root"}}
	providers, reports, errs := allowlist.SelectVersions(reqs, lock, &allowlist.Selection{
		Keep:      []*allowlist.LockedHCLProvider{{Provider: awsAddr, Version: "5.99.0"}},
		MaxUpdate: allowlist.UpdateMinor,
	})
	if len(errs) != 0 || len(reports) != 0 {
		t.Fatal(errs, reports)
	}
	if diff := cmp.Diff([]string{"5.99.0"}, versionsOf(providers)); diff != "" {
		t.Fatal(diff)
	}
}

func TestSelectVersions_noReportOnError(t *testing.T) {
	t.Parallel()
	lock := awsLock("5.100.0")
	reqs := []*allowlist.Requirement{
		{Provider: awsAddr, Source: "root"},
		{Provider: nullAddr, Source: "root"}, // not allowed
	}
	providers, reports, errs := allowlist.SelectVersions(reqs, lock, &allowlist.Selection{
		Base:      []*allowlist.LockedHCLProvider{{Provider: awsAddr, Version: "5.99.0"}},
		MaxUpdate: allowlist.UpdateMinor,
	})
	if len(errs) == 0 || providers != nil || reports != nil {
		t.Fatal(errs, providers, reports)
	}
}
