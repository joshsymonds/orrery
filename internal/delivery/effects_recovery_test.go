package delivery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery/rollout"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

var errBeforeFree = errors.New("controller interrupted before releasing the claim")

type stopBeforeFree struct{ rollout.Commands }

func (stopBeforeFree) Free(context.Context, string) error { return errBeforeFree }

// Use the real ledger and claims rows. Only the interruption is simulated.
// After restart the first Design is paused and nobody repeats its decision.
func TestGuardedRestartReleasesClaim(t *testing.T) {
	for _, result := range []string{"complete", "stopped", "retry", "settled"} {
		t.Run(result, func(t *testing.T) {
			w := newSite(t)
			w.set("api", "v1")
			w.write("tools/change", changeTool+`
if [ -e "$world/skip-api" ]; then exit 3; fi
if [ -e "$world/supervisor" ]; then exit 75; fi
`)
			if result == "retry" || result == "stopped" {
				w.set("skip-api", "")
			}
			if result == "settled" {
				w.set("supervisor", "")
			}
			bindings, _ := w.policy["bindings"].([]any)
			tool, ok := bindings[0].(map[string]any)
			if !ok {
				t.Fatal("missing command")
			}
			tool["repeatable"] = true
			w.agree()
			for _, design := range []string{"list", "notes"} {
				w.start(design)
				w.permit(design, "go", &v1.ShippingInstruction{}, "deploy service api")
			}
			w.propose("list", w.plan("first", w.change("service", "api", "deploy", "v1", "v2")))
			if result == "settled" || result == "retry" {
				w.settle()
				w.in("list", "first", transitionStopped, "")
			}
			interruptClaimRelease(t, w, result, false)
			l := w.ledgerOf("list")
			if len(l.Unreported) != 0 || !l.Active() || !l.Uncertain() {
				t.Fatal("claim cleanup must remain reachable after reporting")
			}
			w.edit("list", func(s *state) { s.Execution = paused })
			w.restart()
			s := w.state("list")
			if w.operationLook(s, s.release("list-candidate")) == 0 {
				t.Error("no wake to finish releasing the claim")
			}
			w.settle()
			w.writes(1)
			s = w.state("list")
			if w.operationLook(s, s.release("list-candidate")) != 0 {
				t.Fatal("paused Design still needs cleanup")
			}
			from := "v2"
			if result == "retry" || result == "stopped" {
				from = "v1"
				if err := os.Remove(filepath.Join(w.world, "skip-api")); err != nil {
					t.Fatal(err)
				}
			}
			if result == "settled" {
				if err := os.Remove(filepath.Join(w.world, "supervisor")); err != nil {
					t.Fatal(err)
				}
			}
			w.propose("notes", w.plan("next", w.change("service", "api", "deploy", from, "v3")))
			w.settle()
			w.in("notes", "next", transitionDone, "")
			w.has("api", "v3")
			w.writes(2)
		})
	}
}

func interruptClaimRelease(t *testing.T, w *site, result string, dissolve bool) {
	t.Helper()
	gate := w.gate("list")
	gate.Lock()
	defer gate.Unlock()
	const id = "list-candidate"
	s := w.state("list")
	d := w.dispatcher(s, s.release(id), s.candidate(id))
	l := w.ledgerOf("list")
	decision := rollout.Decision{ID: "again", Actor: "owner", Reason: "look again"}
	var err error
	if result == "retry" {
		l, err = d.Decide(t.Context(), l, "first", decision)
		if err != nil {
			t.Fatal(err)
		}
	}
	if dissolve {
		d.Commands = dissolveAtAwait{stopBeforeFree{d.Commands}, func() {
			w.tell("list", "apart", &v1.ShippingInstruction{Text: "Stop here", Dissolve: s.release(id).Batch})
		}}
		if result == "reading" {
			d.Commands = stopBeforeReading{d.Commands}
		}
	} else {
		d.Commands = stopBeforeFree{d.Commands}
	}
	if result == "settled" {
		decision.Settled = "ended"
		_, err = d.Decide(t.Context(), l, "first", decision)
	} else {
		_, err = d.Advance(t.Context(), l)
	}
	if !errors.Is(err, errBeforeFree) {
		t.Fatalf("missed interruption: %v", err)
	}
}

// Await runs outside the Design gate. Record the owner's decision at that
// boundary without racing a background controller or the command's exit.
type dissolveAtAwait struct {
	stopBeforeFree
	dissolve func()
}

func (d dissolveAtAwait) Await(ctx context.Context, p rollout.Progress, execution string) (rollout.Ended, error) {
	d.dissolve()
	return d.Commands.Await(ctx, p, execution)
}

func interruptedSingleton(t *testing.T, result string, dissolve bool) *site {
	t.Helper()
	w := newSite(t)
	w.write("tools/change", changeTool+`
if [ -e "$world/skip-api" ]; then exit 3; fi
`)
	bindings, _ := w.policy["bindings"].([]any)
	tool, _ := bindings[0].(map[string]any)
	tool["repeatable"] = true
	w.queued("api")
	w.serves("list", map[string]string{"list": shippedList}, "api")
	w.settle()
	w.set("skip-api", "")
	w.permit("list", "go", &v1.ShippingInstruction{}, "deploy service api")
	w.propose("list", w.plan("first", w.change("service", "api", "deploy", "v1", "v2")))
	if result == "retry" {
		w.settle()
		w.in("list", "first", transitionStopped, "exited with 3")
	}
	interruptClaimRelease(t, w, result, dissolve)
	l := w.ledgerOf("list")
	p := l.Find("first")
	if !p.Releasing || len(p.Attempts) != 1 || p.Attempts[0].ExitCode != 3 ||
		(result == "retry") != (p.Attempts[0].Outcome == rollout.NotApplied) ||
		len(w.released("list").Attempts) != 0 || !apiClaim(t, w).GetCommitted() {
		t.Fatalf("missed the crash boundary: %+v", p)
	}
	w.has("api", "v1")
	return w
}

func TestGuardedDissolveBeforeFree(t *testing.T) {
	for _, result := range []string{"stopped", "retry"} {
		t.Run(result, func(t *testing.T) {
			w := interruptedSingleton(t, result, true)
			stale := w.ledgerOf("list")
			w.restart()
			w.pass(laneID(w.repo))
			checkDissolved(t, w)
			if err := os.Remove(filepath.Join(w.world, "skip-api")); err != nil {
				t.Fatal(err)
			}
			w.serves("notes", map[string]string{"notes": "more notes\n"}, "api")
			w.settle()
			w.permit("notes", "go", &v1.ShippingInstruction{}, "deploy service api")
			w.propose("notes", w.plan("next", w.change("service", "api", "deploy", "v1", "v3")))
			checkStaleCleanup(t, w, stale)
			w.settle()
			w.in("notes", "next", transitionDone, "")
			w.has("api", "v3")
			w.writes(2)
		})
	}
}

func checkDissolved(t *testing.T, w *site) {
	t.Helper()
	w.settle()
	s := w.state("list")
	if b := w.lane().Batches[0]; b.State != batchDissolved || w.released("list") != nil ||
		s.Changes[0].Phase != accepted || s.gate.stopTimer != nil || s.record.Ledgers["list-candidate"] != nil {
		t.Fatalf("dissolution did not retire the unpublished Release: %v", b)
	}
	if claim := apiClaim(t, w); claim != nil {
		t.Errorf("withdrawn Release still holds the resource: %v", claim)
	}
	w.writes(1)
}

func checkStaleCleanup(t *testing.T, w *site, stale rollout.Ledger) {
	t.Helper()
	s := w.state("notes")
	s.gate.Lock()
	defer s.gate.Unlock()
	const id = "notes-candidate"
	d := w.dispatcher(s, s.release(id), s.candidate(id))
	d.Commands = stopBeforeFree{d.Commands}
	if _, err := d.Advance(t.Context(), w.ledgerOf("notes")); !errors.Is(err, errBeforeFree) {
		t.Fatalf("second writer did not reach Free: %v", err)
	}
	if freed, err := stale.ReleaseClaims(t.Context(), w.freeClaim); err != nil || !freed {
		t.Fatalf("stale cleanup: %v, %v", freed, err)
	}
	if claim := apiClaim(t, w); !claim.GetCommitted() || claim.Design != "notes" {
		t.Fatalf("stale cleanup lost the second claim: %v", claim)
	}
}

func TestGuardedDissolveBeforeRetry(t *testing.T) {
	w := interruptedSingleton(t, "retry", true)
	w.restart()
	w.pass("list")
	w.Wait()
	w.writes(1)
	w.pass(laneID(w.repo))
	checkDissolved(t, w)
}

func apiClaim(t *testing.T, w *site) *v1.ResourceClaim {
	t.Helper()
	var claim *v1.ResourceClaim
	if err := w.claims(t.Context(), func(held map[string]*v1.ResourceClaim) error {
		claim = held["service:api"]
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return claim
}

// Interrupt after the exit status, while the saved reading still predates
// dispatch. The command wrote v2 even though it returned an error.
type stopBeforeReading struct{ rollout.Commands }

func (d stopBeforeReading) SaveLedger(ctx context.Context, l rollout.Ledger) error {
	if err := d.Commands.SaveLedger(ctx, l); err != nil {
		return err
	}
	if a := l.Find("first").Attempts; len(a) != 0 && a[0].Returned {
		return errBeforeFree
	}
	return nil
}

func TestGuardedDissolveBeforeReading(t *testing.T) {
	w := newSite(t)
	w.write("tools/change", changeTool+"exit 3\n")
	w.queued("api")
	w.serves("list", map[string]string{"list": shippedList}, "api")
	w.settle()
	w.permit("list", "go", &v1.ShippingInstruction{}, "deploy service api")
	w.propose("list", w.plan("first", w.change("service", "api", "deploy", "v1", "v2")))
	interruptClaimRelease(t, w, "reading", true)
	w.has("api", "v2")
	w.restart()
	w.pass(laneID(w.repo))
	if w.released("list") == nil || !apiClaim(t, w).GetCommitted() {
		t.Fatal("lost the dispatch before reading its result")
	}
	w.settle()
	w.writes(1)
	if r := w.released("list"); len(r.GetAttempts()) != 1 || !r.Attempts[0].Confirmed || !r.Attempts[0].Changed ||
		r.Attempts[0].Digest != "v2" || apiClaim(t, w) != nil {
		t.Fatalf("missing the result of the original dispatch: %v", r)
	}
}

// Exercise the other ways an unwritten Release can lose its ledger. Keep
// the interrupted claim and result in the real store for every replacement.
func TestGuardedReplaceBeforeFree(t *testing.T) {
	for _, path := range []string{"regrant", "candidate", "batch", "shared", "aside"} {
		t.Run(path, func(t *testing.T) {
			w := interruptedSingleton(t, "retry", false)
			w.restart()
			b := w.lane().Batches[0]
			const id = "list-candidate"
			switch path {
			case "regrant":
				grant := &v1.PublicationGrant{Candidate: id, Destinations: []string{"service:other"}}
				if err := w.control(&v1.ControlRequest{
					OperationId: "elsewhere", Action: &v1.ControlRequest_Grant{Grant: grant},
				}); err != nil {
					t.Fatal(err)
				}
			case "candidate":
				w.edit("list", func(s *state) {
					k := &v1.Candidate{Submission: &v1.Submission{Id: "replacement"}}
					s.admitRelease(b, k, b.Destinations)
				})
			case "batch":
				b.Id += "-next"
				if err := w.admitBatch(t.Context(), b); err != nil {
					t.Fatal(err)
				}
			case "aside":
				// A file plan beside the guarded operation has not started.
				w.edit("list", func(s *state) {
					s.record.Rollouts = map[string][]byte{id: []byte("{}")}
				})
				b.State = batchAside
				if err := w.discardPlan(t.Context(), b); err != nil {
					t.Fatal(err)
				}
			case "shared":
				b.Id += "-shared"
				b.Host = "notes"
				r := &v1.Release{Candidate: "notes-candidate", Destinations: b.Destinations}
				if err := w.link(t.Context(), b, b.Members[0], r, nil); err != nil {
					t.Fatal(err)
				}
			}
			s := w.state("list")
			if claim := apiClaim(t, w); claim != nil || s.record.Ledgers[id] != nil || s.shelved(id) != 1 {
				t.Fatalf("replacement left claim %v or kept the old plan active: %v", claim, s.Releases)
			}
			w.writes(1)
		})
	}
}

// Lose the withdrawal after the claims row commits but before the Design
// does. The original result is still the authority for the next pass.
func TestGuardedInterruptedWithdrawal(t *testing.T) {
	w := interruptedSingleton(t, "stopped", true)
	s := w.state("list")
	r := s.release("list-candidate")
	s.withdraw(r)
	if err := w.retireClaims(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	if apiClaim(t, w) != nil || w.released("list") == nil {
		t.Fatal("missed the gap between writes")
	}
	w.restart()
	w.pass(laneID(w.repo))
	checkDissolved(t, w)
	l, err := w.state("list").guarded(r.Candidate + "@" + r.Batch)
	if err != nil || l.Find("first") == nil || l.Find("first").Releasing || l.Find("first").ClaimGeneration != 1 {
		t.Fatalf("withdrawal did not acknowledge the original claim exactly once: %+v, %v", l, err)
	}
}
