// Package commandtest provides a fake of terraform and tofu for tests.
package commandtest

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/suzuki-shunsuke/tfpal/pkg/command"
)

const filePermission = 0o600

// FakeTF simulates `providers lock` and `providers mirror` in the directory given by -chdir.
type FakeTF struct {
	// ZH returns the zh: hashes written by `providers lock`. nil writes no zh: hash.
	ZH func(provider, version, platform string) []string
	// H1 returns the h1: hash of a platform. nil means "h1:<version>-<platform>".
	H1 func(provider, version, platform string) string
	// AllH1 makes `providers lock` write the h1: hashes of these platforms as OpenTofu does,
	// instead of the h1: hash of the given platform.
	AllH1 []string
	// Fail makes `providers lock` and `providers mirror` fail.
	Fail func(provider, version, platform string) bool
	// Err makes Exec return the error, e.g. the cancellation of the context.
	Err func(provider, version, platform string) error
	// Calls records "<lock|mirror> <provider> <version> <platform>".
	Calls []string
}

func parseArgs(args []string) (string, string, string) {
	var dir, platform, sub string
	for _, a := range args {
		switch {
		case strings.HasPrefix(a, "-chdir="):
			dir = strings.TrimPrefix(a, "-chdir=")
		case strings.HasPrefix(a, "-platform="):
			platform = strings.TrimPrefix(a, "-platform=")
		case a == "lock" || a == "mirror":
			sub = a
		}
	}
	return dir, platform, sub
}

func readMainTF(dir string) (string, string, error) {
	mainTF, err := os.ReadFile(filepath.Join(dir, "main.tf"))
	if err != nil {
		return "", "", err //nolint:wrapcheck
	}
	var provider, version string
	for line := range strings.SplitSeq(string(mainTF), "\n") {
		line = strings.TrimSpace(line)
		if v, ok := strings.CutPrefix(line, "source  = "); ok {
			provider = strings.Trim(v, `"`)
		}
		if v, ok := strings.CutPrefix(line, "version = "); ok {
			version = strings.Trim(v, `"`)
		}
	}
	return provider, version, nil
}

// Exec implements command.Executor.
func (f *FakeTF) Exec(_ context.Context, _ string, param *command.Param) (*command.Result, error) {
	dir, platform, sub := parseArgs(param.Args)
	provider, version, err := readMainTF(dir)
	if err != nil {
		return nil, err
	}
	f.Calls = append(f.Calls, fmt.Sprintf("%s %s %s %s", sub, provider, version, platform))
	if f.Err != nil {
		if err := f.Err(provider, version, platform); err != nil {
			return nil, err
		}
	}
	if f.Fail != nil && f.Fail(provider, version, platform) {
		return &command.Result{ExitCode: 1, Stderr: "not available"}, nil
	}
	if sub == "mirror" {
		return f.mirror(param, provider, version, platform)
	}
	hashes := f.hashes(provider, version, platform)
	lines := make([]string, len(hashes))
	for i, h := range hashes {
		lines[i] = fmt.Sprintf("    %q,", h)
	}
	content := fmt.Sprintf("provider %q {\n  version = %q\n  hashes = [\n%s\n  ]\n}\n", provider, version, strings.Join(lines, "\n"))
	if err := os.WriteFile(filepath.Join(dir, ".terraform.lock.hcl"), []byte(content), filePermission); err != nil {
		return nil, err //nolint:wrapcheck
	}
	return &command.Result{}, nil
}

func (f *FakeTF) h1(provider, version, platform string) string {
	if f.H1 != nil {
		return f.H1(provider, version, platform)
	}
	return fmt.Sprintf("h1:%s-%s", version, platform)
}

func (f *FakeTF) hashes(provider, version, platform string) []string {
	var hashes []string
	if f.AllH1 != nil {
		for _, p := range f.AllH1 {
			hashes = append(hashes, f.h1(provider, version, p))
		}
	} else {
		hashes = append(hashes, f.h1(provider, version, platform))
	}
	if f.ZH != nil {
		hashes = append(hashes, f.ZH(provider, version, platform)...)
	}
	return hashes
}

func (f *FakeTF) mirror(param *command.Param, provider, version, platform string) (*command.Result, error) {
	mirrorDir := param.Args[len(param.Args)-1]
	p := filepath.Join(mirrorDir, filepath.FromSlash(provider))
	if err := os.MkdirAll(p, 0o755); err != nil { //nolint:mnd
		return nil, err //nolint:wrapcheck
	}
	index := fmt.Sprintf(`{"archives":{%q:{"hashes":[%q,"zh:x"]}}}`, platform, f.h1(provider, version, platform))
	if err := os.WriteFile(filepath.Join(p, version+".json"), []byte(index), filePermission); err != nil {
		return nil, err //nolint:wrapcheck
	}
	return &command.Result{}, nil
}
