package tart

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cirruslabs/orchard/internal/worker/vmmanager/base"
	"go.uber.org/zap"
)

func TestProgressWriter(t *testing.T) {
	var got []int
	w := &progressWriter{report: func(n int) { got = append(got, n) }}
	for _, chunk := range []string{"pulling 5%\n0%\n2", "5%", "\n100%\n101%\n%\n-1%\n3%%\n4% done\n", strings.Repeat("9", 10000) + "%\n7%\n9%"} {
		if n, err := w.Write([]byte(chunk)); err != nil || n != len(chunk) {
			t.Fatal(n, err)
		}
	}
	if !slices.Equal(got, []int{0, 25, 100, 7}) {
		t.Fatal(got)
	}
}

func TestLiveProgressPreservesCommandResult(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	marker := filepath.Join(t.TempDir(), "received")
	w := &progressWriter{report: func(n int) {
		if n == 25 {
			if err := os.WriteFile(marker, nil, 0600); err != nil {
				t.Error(err)
			}
		}
	}}
	// The child cannot exit normally until the callback sees the percentage.
	stdout, stderr, err := base.CmdWithStdout(ctx, zap.NewNop().Sugar(), "sh", w, "-c",
		`echo '25%'; while [ ! -f "$1" ]; do sleep 0.02; done; echo failed >&2; exit 7`, "sh", marker)
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 7 || stdout != "25%\n" || stderr != "failed\n" {
		t.Fatal(stdout, stderr, err)
	}
}
