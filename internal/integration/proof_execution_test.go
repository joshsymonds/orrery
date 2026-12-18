//go:build proofreplay

package integration_test

import (
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/proof"
)

func TestProofExecution(t *testing.T) {
	r := newExecutionReplay(t)
	r.startDaemon(t)
	r.expect(t, "done resume")
	r.launch(t, "offer shared quota")
	r.send(t, "offer dissent quota")
	r.expect(t, "done offer dissent quota")
	r.send(t, "offer cancel quota")
	r.expect(t, "done offer cancel quota")
	if r.count(t, "proof_run_consumers WHERE work_id='shared-request' AND detached=0") != 3 || len(r.starts(t)) != 1 ||
		r.count(t, "grants") != 1 {
		t.Fatal("authorized receivers failed to share")
	}
	r.send(t, "detach cancel shared-request")
	r.expect(t, "done detach cancel shared-request")
	if r.count(t, "proof_run_consumers WHERE work_id='shared-request' AND detached=0") != 2 || len(r.starts(t)) != 1 ||
		r.count(t, "grants") != 1 {
		t.Fatal("detach disturbed siblings")
	}
	t.Log("one shared start and grant, one cancellation leaves two live consumers on independent Changes")
	r.launch(t, "independent policy quota")
	r.checkOverlap(t, "policy")
	r.finish(t, "independent policy quota")
	r.launch(t, "isolated isolated quota")
	r.checkOverlap(t, "isolated")
	r.finish(t, "isolated isolated quota")
	r.send(t, "offer late quota")
	r.expect(t, "done offer late quota")
	r.allow(t, "shared")
	// The reviewers run concurrently. Hold all three at the filing barrier
	// before detaching late, so no reply can release the wrong reviewer and
	// no other review message can race the acknowledgement of the detach.
	pending := map[string]bool{"review shared": true, "review dissent": true, "review late": true}
	for len(pending) != 0 {
		line := <-r.lines
		if !pending[line] {
			t.Fatalf("unexpected %q, waiting for %v", line, pending)
		}
		delete(pending, line)
	}
	r.send(t, "detach late shared-request")
	r.expect(t, "done detach late shared-request")
	for range 3 {
		r.send(t, "file")
	}
	r.expect(t, "done offer shared quota")
	r.audit(t, 3, 3, 4)
	t.Log("shared and dissent across Changes, cancel detached, independent policy and isolation refused live sharing")
	r.launch(t, "offer restore quota")
	r.kill(t)
	r.startDaemon(t)
	r.allow(t, "restore")
	r.expect(t, "review restore")
	r.kill(t)
	r.driftRuntime(t)
	r.startDaemon(t)
	refusal := <-r.lines
	if !strings.HasPrefix(refusal, "error resume ") || !strings.Contains(refusal, "receiver restore:") ||
		!strings.Contains(refusal, proof.ErrStale.Error()) {
		t.Fatalf("expected stale restore refusal, got %q", refusal)
	}
	r.kill(t)
	during := r.restoreVerdicts(t)
	r.audit(t, 4, 4, 4)
	if during != 0 {
		t.Fatalf("restore verdicts during runtime drift=%d", during)
	}
	r.save(t, "inventory", r.inventory)
	r.startDaemon(t)
	r.expect(t, "review restore")
	r.send(t, "file")
	r.expect(t, "done resume")
	r.audit(t, 4, 4, 5)
	r.kill(t)
	r.startDaemon(t)
	r.expect(t, "done resume")
	r.audit(t, 4, 4, 5)
	after := r.restoreVerdicts(t)
	if after != 1 {
		t.Fatalf("restore verdicts after restoring inputs=%d", after)
	}
	t.Logf(
		"restart refused runtime drift at identical candidate (%s), restore verdicts during drift=%d after restoring inputs=%d",
		refusal,
		during,
		after,
	)
	t.Log("SIGKILL before and after filing, retained report, no duplicate execution or credit")
	r.launch(t, "offer parallel quota")
	r.send(t, "loss")
	if line := <-r.lines; !strings.HasPrefix(line, "loss lost synthetic-host") {
		t.Fatal(line)
	}
	// Wait for the loss ruling to commit before changing its board.
	traceCheck(t, r.driver.AwaitWaitOf(t.Context(), 2*time.Minute))
	r.send(t, "stop")
	r.expect(t, `waiting proof:"parallel-request":1`)
	r.send(t, "hold")
	traceCheck(t, r.driver.AwaitWaitOf(t.Context(), time.Minute))
	if r.count(t, "fleet_warden_holds WHERE lifted_by IS NULL") != 1 || len(r.starts(t)) != 5 {
		t.Fatal("hold not enforced")
	}
	traceCheck(t, r.driver.Advance(time.Minute))
	r.expect(t, `waiting proof:"parallel-request":1`)
	r.send(t, "admit")
	r.awaitStart(t, "parallel", "quota")
	r.finish(t, "offer parallel quota")
	if r.count(t, "fleet_warden_holds WHERE lifted_by IS NOT NULL") != 1 ||
		r.count(t, "fleet_attempt_fences WHERE cause='process stop' AND result_id IS NOT NULL") != 1 ||
		r.count(t, "fleet_reasons WHERE reason_id LIKE 'loss:%' AND acknowledged_by IS NOT NULL") != 1 {
		t.Fatal("missing hold, stop, or loss record")
	}
	t.Log("Warden loss reported, stop claimed, reoffer held without a start until explicit lift and new admission")
	r.launch(t, "offer mixed quota other")
	r.allow(t, "mixed")
	r.expect(t, `waiting proof:"mixed-request":2`)
	r.send(t, "admit")
	r.awaitStart(t, "mixed", "other")
	r.allow(t, "mixed")
	r.expect(t, "done offer mixed quota other")
	r.audit(t, 8, 7, 6)
	r.checkRecovery(t)
	r.checkJudgments(t)
}
