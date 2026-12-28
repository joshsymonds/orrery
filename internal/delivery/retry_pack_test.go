package delivery

import (
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/transport"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/holder"
)

func TestRetryPackSweep(t *testing.T) {
	ctx := t.Context()
	f := claimedPair(t)
	s := f.state(t)
	f.shell(t, "git clone -q --no-local . remote")
	remote := filepath.Join(f.repo, "remote")
	revision := f.shell(t, "cd remote; touch remote-only; git add remote-only; "+commit+"; git rev-parse HEAD")
	a := &v1.CommandAttempt{Id: "retry", Execution: "settled", Schedule: &v1.Schedule{}, Manifest: &v1.InputManifest{}}
	dir := f.spool(a)
	if err := holder.PrepareDir(dir); err != nil {
		t.Fatal(err)
	}
	src, err := transport.Commit(ctx, remote, revision, "", filepath.Join(dir, packFile))
	if err != nil {
		t.Fatal(err)
	}
	o := &order{Remote: true, Repository: f.repo, Source: src, Attempt: a.Id}
	if err = f.copyOrder(ctx, s, a, o); err != nil || !exists(f.spool(a), packFile) {
		t.Fatalf("failed to keep an available remote pack: %v", err)
	}
	a.Execution = "settled"

	// The settled pack was present when the retry read its inputs. Let retention
	// remove it just before copyOrder tries to link it into the new spool.
	if err = persist(filepath.Join(dir, outputsSeen), f.now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err = f.sweepRequest(dir, []string{packFile}, f.now()); err != nil {
		t.Fatal(err)
	}
	err = f.copyOrder(ctx, s, a, o)
	if connect.CodeOf(err) != connect.CodeFailedPrecondition || exists(f.spool(a), orderFile) {
		t.Fatalf("copied a retry without its remote commit: %v", err)
	}
	if exists(f.spool(a), ".") {
		t.Fatal("refused retry left a command spool")
	}

	// Once the controller has the same commit, the missing pack can be rebuilt.
	f.shell(t, "git fetch -q ./remote HEAD")
	a.Execution = "settled"
	if err = f.copyOrder(ctx, s, a, o); err != nil {
		t.Fatal(err)
	}
	copied, err := readRecord[order](f.spool(a), orderFile)
	if err != nil {
		t.Fatal(err)
	}
	if err = preparePack(ctx, f.spool(a), copied); err != nil || !exists(f.spool(a), packFile) {
		t.Fatalf("failed to rebuild the exported commit: %v", err)
	}
}
