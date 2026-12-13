package fetch_test

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/suzuki-shunsuke/tfpal/pkg/command"
	"github.com/suzuki-shunsuke/tfpal/pkg/command/commandtest"
	"github.com/suzuki-shunsuke/tfpal/pkg/fetch"
)

// chdirRecorder records the directory given by -chdir and delegates the execution to FakeTF.
type chdirRecorder struct {
	fake *commandtest.FakeTF
	dirs []string
}

func (r *chdirRecorder) Exec(ctx context.Context, name string, param *command.Param) (*command.Result, error) {
	for _, a := range param.Args {
		if dir, ok := strings.CutPrefix(a, "-chdir="); ok {
			r.dirs = append(r.dirs, dir)
		}
	}
	return r.fake.Exec(ctx, name, param) //nolint:wrapcheck
}

func TestFetcher_LockVersion_tempDir(t *testing.T) {
	t.Parallel()
	tempDir := t.TempDir()
	exec := &chdirRecorder{fake: &commandtest.FakeTF{}}
	f := &fetch.Fetcher{Executor: exec, Logger: slog.New(slog.DiscardHandler), TempDir: tempDir, TFCommand: "terraform"}
	if _, _, err := f.LockVersion(t.Context(), "registry.terraform.io/hashicorp/null", "3.2.3", []string{"linux_amd64"}, nil); err != nil {
		t.Fatal(err)
	}
	if len(exec.dirs) != 1 {
		t.Fatalf("providers lock must be run once: %v", exec.dirs)
	}
	dir := exec.dirs[0]
	if filepath.Dir(dir) != tempDir {
		t.Fatalf("the temporary directory must be created in %s: %s", tempDir, dir)
	}
	if !strings.HasPrefix(filepath.Base(dir), "tfpal-providers-lock-") {
		t.Fatalf("the name of the temporary directory must start with tfpal-providers-lock-: %s", dir)
	}
	entries, err := os.ReadDir(tempDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("temporary directories must be removed: %v", entries)
	}
}
