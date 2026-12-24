package delivery

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery/workspace"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestDeliveryRoutingGitPath(t *testing.T) {
	ctx := t.Context()
	f := newCheckFixture(t, "true", nil)
	s := f.state(t)
	i := s.Invocations[0]
	i.Generation = s.Generation
	i.Base = s.agreement().Base
	s.Changes[0].Commission.Owned = []string{"."}
	i.Workspace = filepath.Join(t.TempDir(), "isolated")
	if err := workspace.Checkout(ctx, s.agreement().Repository, i.Workspace, i.Base); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(i.Workspace, "report-\xff"), []byte("report"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "-A"}, {"-c", "user.name=Example", "-c", "user.email=author@example.test", "commit", "-qm", "work"}} {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = i.Workspace
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(err, string(b))
		}
	}
	s.recordReturn(
		ctx,
		i,
		store.StepRow{End: "returned", Status: "blocked", Result: `{"status":"blocked","summary":"partial"}`},
	)
	if i.Revision == "" || len(i.Paths) != 1 || i.Paths[0] != `"report-\xff"` || i.Fault != "" {
		t.Fatalf("retained %s paths %q fault %q", i.Revision, i.Paths, i.Fault)
	}
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
}
