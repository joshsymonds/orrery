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
			interruptClaimRelease(t, w, result)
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

func interruptClaimRelease(t *testing.T, w *site, result string) {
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
	d.Commands = stopBeforeFree{d.Commands}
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
