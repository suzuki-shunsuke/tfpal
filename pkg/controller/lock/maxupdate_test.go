package lock_test

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/suzuki-shunsuke/tfpal/pkg/allowlist"
	"github.com/suzuki-shunsuke/tfpal/pkg/command"
	"github.com/suzuki-shunsuke/tfpal/pkg/controller/lock"
)

const (
	randomAddr        = "registry.terraform.io/hashicorp/random"
	baseNotCandidate  = "isn't a candidate"
	cantBeParsed      = "can't be parsed"
	maxUpdateProvider = `Providers required by configuration:
.
├── provider[registry.terraform.io/hashicorp/null] >= 2.0.0
└── provider[registry.terraform.io/hashicorp/random] >= 3.0.0
`
)

func maxUpdateCentralLock() *allowlist.LockFile {
	version := func(v string) *allowlist.LockedVersion {
		return &allowlist.LockedVersion{Version: v, ZH: []string{"zh:" + v}, H1: map[string]string{"linux_amd64": "h1:" + v}}
	}
	return &allowlist.LockFile{
		Platforms: []string{"linux_amd64"},
		Providers: []*allowlist.LockedProvider{
			{Provider: nullAddr, Versions: []*allowlist.LockedVersion{version("3.2.3"), version("3.2.4"), version("3.3.0"), version("4.0.0")}},
			{Provider: randomAddr, Versions: []*allowlist.LockedVersion{version("3.6.0"), version("4.0.0")}},
		},
	}
}

func lockOf(versions map[string]string) string {
	var b strings.Builder
	for _, addr := range []string{nullAddr, randomAddr} {
		v, ok := versions[addr]
		if !ok {
			continue
		}
		b.WriteString(`provider "` + addr + "\" {\n  version = \"" + v + "\"\n  hashes = [\"h1:" + v + "\"]\n}\n\n")
	}
	return b.String()
}

func lockVersions(t *testing.T, content string) map[string]string {
	t.Helper()
	providers, err := allowlist.ParseLockHCL([]byte(content), ".terraform.lock.hcl")
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]string{}
	for _, p := range providers {
		m[p.Provider] = p.Version
	}
	return m
}

func maxUpdateExecutor(t *testing.T) *fakeExecutor {
	t.Helper()
	return &fakeExecutor{t: t, handlers: map[string]func(string, []string, int) (*command.Result, error){
		"init": initCreatingPluginPath,
		"providers": func(string, []string, int) (*command.Result, error) {
			return &command.Result{Stdout: maxUpdateProvider}, nil
		},
	}}
}

// TestRun_maxUpdate tests tfpal update --max-update.
func TestRun_maxUpdate(t *testing.T) { //nolint:funlen,cyclop
	t.Parallel()
	old := map[string]string{nullAddr: "3.2.3", randomAddr: "3.6.0"}
	tests := []struct {
		name      string
		current   *string // nil means no lock file
		maxUpdate allowlist.UpdateLevel
		include   []string
		exclude   []string
		want      map[string]string
		// wantWarnings is the number of the warnings about the base versions which aren't candidates.
		wantWarnings int
		wantBeyond   bool
		wantParseErr bool
	}{
		{
			name:      "major doesn't limit the update",
			current:   new(lockOf(old)),
			maxUpdate: allowlist.UpdateMajor,
			want:      map[string]string{nullAddr: "4.0.0", randomAddr: "4.0.0"},
		},
		{
			name:      "minor excludes major updates",
			current:   new(lockOf(old)),
			maxUpdate: allowlist.UpdateMinor,
			want:      map[string]string{nullAddr: "3.3.0", randomAddr: "3.6.0"},
		},
		{
			name:      "patch excludes minor and major updates",
			current:   new(lockOf(old)),
			maxUpdate: allowlist.UpdatePatch,
			want:      map[string]string{nullAddr: "3.2.4", randomAddr: "3.6.0"},
		},
		{
			name:      "applies only to the providers which --include selects",
			current:   new(lockOf(map[string]string{nullAddr: "3.2.3", randomAddr: "9.9.9"})),
			maxUpdate: allowlist.UpdateMinor,
			include:   []string{"hashicorp/null"},
			// random isn't selected and 9.9.9 isn't a candidate, so it gets the latest without a warning like tfpal lock
			want: map[string]string{nullAddr: "3.3.0", randomAddr: "4.0.0"},
		},
		{
			name:      "the providers which --exclude matches keep their versions",
			current:   new(lockOf(old)),
			maxUpdate: allowlist.UpdatePatch,
			exclude:   []string{"hashicorp/null"},
			want:      map[string]string{nullAddr: "3.2.3", randomAddr: "3.6.0"},
		},
		{
			name:      "no lock file selects the latest versions",
			maxUpdate: allowlist.UpdateMinor,
			want:      map[string]string{nullAddr: "4.0.0", randomAddr: "4.0.0"},
		},
		{
			name:      "a provider which isn't in the lock file selects the latest version",
			current:   new(lockOf(map[string]string{nullAddr: "3.2.3"})),
			maxUpdate: allowlist.UpdateMinor,
			want:      map[string]string{nullAddr: "3.3.0", randomAddr: "4.0.0"},
		},
		{
			name:         "a lock file which can't be parsed is regenerated with the latest versions",
			current:      new("<<<<<<< HEAD\n"),
			maxUpdate:    allowlist.UpdateMinor,
			want:         map[string]string{nullAddr: "4.0.0", randomAddr: "4.0.0"},
			wantParseErr: true,
		},
		{
			name:         "a base version which isn't allowed selects an older version in the range with a warning",
			current:      new(lockOf(map[string]string{nullAddr: "3.2.9", randomAddr: "3.6.0"})),
			maxUpdate:    allowlist.UpdatePatch,
			want:         map[string]string{nullAddr: "3.2.4", randomAddr: "3.6.0"},
			wantWarnings: 1,
		},
		{
			name:         "a base version without candidates in the range selects the latest version beyond the range with a warning",
			current:      new(lockOf(map[string]string{nullAddr: "2.0.0", randomAddr: "3.6.0"})),
			maxUpdate:    allowlist.UpdateMinor,
			want:         map[string]string{nullAddr: "4.0.0", randomAddr: "3.6.0"},
			wantWarnings: 1,
			wantBeyond:   true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			if tt.current != nil {
				writeLock(t, dir, *tt.current)
			}
			ctrl, tempDir := newController(t, maxUpdateExecutor(t))
			logs := &bytes.Buffer{}
			ctrl.Logger = slog.New(slog.NewTextHandler(logs, nil))
			param := newParam(dir)
			param.Lock = maxUpdateCentralLock()
			param.Upgrade = true
			param.MaxUpdate = tt.maxUpdate
			if tt.include != nil || tt.exclude != nil {
				f, err := lock.NewProviderFilter(tt.include, tt.exclude)
				if err != nil {
					t.Fatal(err)
				}
				param.Filter = f
			}
			results := ctrl.Run(t.Context(), param)
			if len(results[0].Errors) != 0 {
				t.Fatalf("unexpected result: %+v", results[0])
			}
			got, _ := readLock(t, dir)
			if diff := cmp.Diff(tt.want, lockVersions(t, got)); diff != "" {
				t.Fatal(diff)
			}
			if n := strings.Count(logs.String(), baseNotCandidate); n != tt.wantWarnings {
				t.Fatalf("the number of the warnings about the base versions: got %d, want %d: %s", n, tt.wantWarnings, logs.String())
			}
			if beyond := strings.Contains(logs.String(), "beyond the range"); beyond != tt.wantBeyond {
				t.Fatalf("the warning beyond the range: got %t, want %t: %s", beyond, tt.wantBeyond, logs.String())
			}
			if parseErr := strings.Contains(logs.String(), cantBeParsed); parseErr != tt.wantParseErr {
				t.Fatalf("the warning about the lock file which can't be parsed: got %t, want %t: %s", parseErr, tt.wantParseErr, logs.String())
			}
			assertCleaned(t, dir, tempDir)
		})
	}
}

func TestRun_maxUpdateWarning(t *testing.T) { //nolint:funlen,cyclop,gocognit
	t.Parallel()

	t.Run("doesn't parse the lock file without --include, --exclude, and --max-update", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		writeLock(t, dir, "<<<<<<< HEAD\n")
		ctrl, _ := newController(t, maxUpdateExecutor(t))
		logs := &bytes.Buffer{}
		ctrl.Logger = slog.New(slog.NewTextHandler(logs, nil))
		param := newParam(dir)
		param.Lock = maxUpdateCentralLock()
		param.Upgrade = true
		results := ctrl.Run(t.Context(), param)
		if len(results[0].Errors) != 0 {
			t.Fatalf("unexpected result: %+v", results[0])
		}
		if strings.Contains(logs.String(), cantBeParsed) {
			t.Fatalf("the lock file must not be parsed: %s", logs.String())
		}
	})

	t.Run("doesn't warn if writing the lock file fails", func(t *testing.T) {
		t.Parallel()
		if os.Geteuid() == 0 {
			t.Skip("root can write a read-only file")
		}
		dir := t.TempDir()
		writeLock(t, dir, lockOf(map[string]string{nullAddr: "3.2.9", randomAddr: "3.6.0"}))
		if err := os.Chmod(filepath.Join(dir, ".terraform.lock.hcl"), 0o444); err != nil {
			t.Fatal(err)
		}
		ctrl, _ := newController(t, maxUpdateExecutor(t))
		logs := &bytes.Buffer{}
		ctrl.Logger = slog.New(slog.NewTextHandler(logs, nil))
		param := newParam(dir)
		param.Lock = maxUpdateCentralLock()
		param.Upgrade = true
		param.MaxUpdate = allowlist.UpdatePatch
		results := ctrl.Run(t.Context(), param)
		if len(results[0].Errors) == 0 {
			t.Fatalf("writing the lock file must fail: %+v", results[0])
		}
		if strings.Contains(logs.String(), baseNotCandidate) {
			t.Fatalf("must not warn: %s", logs.String())
		}
	})

	t.Run("doesn't warn if selecting the versions fails", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		writeLock(t, dir, lockOf(map[string]string{nullAddr: "3.2.9", randomAddr: "3.6.0"}))
		ctrl, _ := newController(t, maxUpdateExecutor(t))
		logs := &bytes.Buffer{}
		ctrl.Logger = slog.New(slog.NewTextHandler(logs, nil))
		param := newParam(dir)
		param.Lock = maxUpdateCentralLock()
		param.Lock.Providers = param.Lock.Providers[:1] // random isn't allowed
		param.Upgrade = true
		param.MaxUpdate = allowlist.UpdatePatch
		results := ctrl.Run(t.Context(), param)
		if len(results[0].Errors) == 0 {
			t.Fatalf("must fail: %+v", results[0])
		}
		if strings.Contains(logs.String(), baseNotCandidate) {
			t.Fatalf("must not warn: %s", logs.String())
		}
	})

	t.Run("a later directory sharing the lock file uses the version which the earlier directory wrote as the base", func(t *testing.T) {
		t.Parallel()
		shared := filepath.Join(t.TempDir(), "shared.hcl")
		// 3.2.9 isn't allowed
		if err := os.WriteFile(shared, []byte(lockOf(map[string]string{nullAddr: "3.2.9", randomAddr: "3.6.0"})), 0o600); err != nil {
			t.Fatal(err)
		}
		dir1 := t.TempDir()
		dir2 := t.TempDir()
		symlink(t, shared, dir1)
		symlink(t, shared, dir2)
		ctrl, _ := newController(t, maxUpdateExecutor(t))
		logs := &bytes.Buffer{}
		ctrl.Logger = slog.New(slog.NewTextHandler(logs, nil))
		param := newParam(dir1, dir2)
		param.Lock = maxUpdateCentralLock()
		param.Upgrade = true
		param.MaxUpdate = allowlist.UpdatePatch
		results := ctrl.Run(t.Context(), param)
		if len(results[0].Errors) != 0 || len(results[1].Errors) != 0 || !results[0].Updated || results[1].Updated {
			t.Fatalf("unexpected results: %+v %+v", results[0], results[1])
		}
		b, err := os.ReadFile(shared)
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(map[string]string{nullAddr: "3.2.4", randomAddr: "3.6.0"}, lockVersions(t, string(b))); diff != "" {
			t.Fatal(diff)
		}
		// Only the first directory warns, because 3.2.4 written by it is a candidate in the second directory.
		if n := strings.Count(logs.String(), baseNotCandidate); n != 1 {
			t.Fatalf("must warn once, but got %d: %s", n, logs.String())
		}
	})

	t.Run("warns once when initializing the backend with the allowed providers", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		// 3.1.0 isn't allowed. testLock allows 3.2.3 and 3.3.0, which are in the range of minor
		writeLock(t, dir, lockOf(map[string]string{nullAddr: "3.1.0"}))
		exec := backendInitExecutor(t)
		ctrl, _ := newController(t, exec)
		logs := &bytes.Buffer{}
		ctrl.Logger = slog.New(slog.NewTextHandler(logs, nil))
		param := newParam(dir)
		param.Upgrade = true
		param.MaxUpdate = allowlist.UpdateMinor
		results := ctrl.Run(t.Context(), param)
		if len(results[0].Errors) != 0 {
			t.Fatalf("unexpected result: %+v", results[0])
		}
		assertReadonlyInitLock(t, exec, expectedLock)
		if n := strings.Count(logs.String(), baseNotCandidate); n != 1 {
			t.Fatalf("must warn once, but got %d: %s", n, logs.String())
		}
	})
}
