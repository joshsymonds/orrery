package enginehost

import (
	"os"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// nodeCheckLostBuild is the build the tests configure their NodeChecks with, as orreryd configures its own.
const nodeCheckLostBuild = "/nix/store/00000000000000000000000000000000-orrery-test/bin/orreryd"

// TestNodeCheckLostRecordsBuild runs two checks under NodeChecks configured with nodeCheckLostBuild. A check whose gate
// cannot be readopted is ended lost at a restart, and the end stores that build as the build that lost it. A check whose
// gate ran and exited is ended with no build stored.
func TestNodeCheckLostRecordsBuild(t *testing.T) {
	t.Parallel()
	configure := func(cfg *NodeChecksConfig) { cfg.Build = nodeCheckLostBuild }

	t.Run("a check that cannot be readopted ends lost at a restart with the build", func(t *testing.T) {
		t.Parallel()
		f := nodeCheckSetupWith(t, configure)
		check := nodeCheckOf(f.head, 60, "/bin/sh", "-c", "exit 0")
		if err := f.st.AddNodeCheck(t.Context(), check, time.Unix(1700000000, 0)); err != nil {
			t.Fatalf("store AddNodeCheck: %v", err)
		}
		// The holder directory has no lock and no exit record, so the gate cannot be readopted.
		holderDir := nodeCheckHolderDir(t, f.checks, check)
		if err := os.MkdirAll(holderDir, 0o700); err != nil {
			t.Fatalf("make the holder directory: %v", err)
		}
		if err := f.st.SetNodeCheckGrant(t.Context(), nodeCheckID, "grant-1", holderDir); err != nil {
			t.Fatalf("SetNodeCheckGrant: %v", err)
		}

		if err := f.checks.Resume(t.Context()); err != nil {
			t.Fatalf("Resume: %v", err)
		}
		nodeCheckEnded(t, f.ended)
		got := nodeCheckStored(t, f.st)
		if got.State != store.NodeEnded || got.NotRun != store.LostAtRestart || got.Build != nodeCheckLostBuild {
			t.Fatalf("stored check = %+v, want ended lost at a restart with build %q", got, nodeCheckLostBuild)
		}
	})

	t.Run("a check that ran and exited ends with no build", func(t *testing.T) {
		t.Parallel()
		f := nodeCheckSetupWith(t, configure)
		if _, err := f.checks.Run(t.Context(), nodeCheckOf(f.head, 60, "/bin/sh", "-c", "exit 3")); err != nil {
			t.Fatalf("Run: %v", err)
		}
		nodeCheckEnded(t, f.ended)
		got := nodeCheckStored(t, f.st)
		if got.State != store.NodeEnded || got.Exit != 3 || got.NotRun != "" || got.Build != "" {
			t.Fatalf("stored check = %+v, want ended with exit 3 and no build", got)
		}
	})
}
