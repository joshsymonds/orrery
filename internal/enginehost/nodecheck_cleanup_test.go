package enginehost

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// errClearRefused is the error clearFailingHost's Clear returns.
var errClearRefused = errors.New("clear refused")

// clearFailingHost is the local host, except that Clear refuses every holder directory, so a gate's clean-up fails
// after the gate ran.
type clearFailingHost struct {
	hostexec.Host
}

// Clear refuses dir with errClearRefused.
func (clearFailingHost) Clear(context.Context, string) error {
	return errClearRefused
}

// clearFailingHosts resolves every host name to a clearFailingHost over the local host.
type clearFailingHosts struct{}

// Host returns a clearFailingHost over the local host, whatever name it is asked for.
func (clearFailingHosts) Host(string) (hostexec.Host, error) {
	return clearFailingHost{Host: hostexec.NewLocal()}, nil
}

// TestNodeChecksCleanupFailureLeavesAPassingCheckPassed runs a command that exits 0 on a host whose holder clean-up
// fails. The check is stored with exit 0 and no not-run reason, so it still passes, and the failed clean-up is logged.
func TestNodeChecksCleanupFailureLeavesAPassingCheckPassed(t *testing.T) {
	t.Parallel()
	repo := stepGitTestRepo(t)
	head := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	st := openTestStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	created := time.Unix(1700000000, 0)
	if err := st.CreateEpic(t.Context(), store.ChangeRow{
		ID: nodeCheckEpic, Repository: repo, Title: "Synthetic check epic.", Intent: "Synthetic intent.",
		Care: "serious", Phase: "accepted", Created: created, Changed: created,
	}); err != nil {
		t.Fatalf("store CreateEpic: %v", err)
	}
	home := t.TempDir()
	stepGateWriteFile(t, filepath.Join(home, "orrery", "pools.toml"), stepGatePoolsText("gate"))
	ended := make(chan error, 1)
	var logs bytes.Buffer
	checks := NewNodeChecks(NodeChecksConfig{
		Store:        nodeCheckStore{Store: st, ended: ended},
		Hosts:        clearFailingHosts{},
		Pools:        &fakeGatePools{},
		Environ:      gateEnv("XDG_CONFIG_HOME=" + home),
		StateDir:     t.TempDir(),
		GateStateDir: gateShortStateDir(t),
		Logger:       slog.New(slog.NewTextHandler(&logs, nil)),
	})
	t.Cleanup(checks.Close)

	if _, err := checks.Run(t.Context(), nodeCheckOf(head, 60, "/bin/sh", "-c", "echo out")); err != nil {
		t.Fatalf("Run: %v", err)
	}
	nodeCheckEnded(t, ended)
	checks.Close()

	got := nodeCheckStored(t, st)
	if got.State != store.NodeEnded || got.NotRun != "" || got.TimedOut || got.Exit != 0 || got.Stdout != "out\n" {
		t.Fatalf("stored check = %+v, want ended with exit 0, its stdout, and no not-run reason", got)
	}
	if text := logs.String(); !strings.Contains(text, "node check cleanup failed") ||
		!strings.Contains(text, errClearRefused.Error()) {
		t.Fatalf("logs = %q, want the failed clean-up logged with its error", text)
	}
}
