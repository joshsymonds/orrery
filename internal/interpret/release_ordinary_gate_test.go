//go:build orrery_private_delivery

package interpret

import (
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

func TestOrdinaryMergeWaitsForAdmittedGate(t *testing.T) {
	t.Setenv("ORRERY_PRIVATE_DELIVERY", "ordinary-v1")
	for _, outcome := range []string{"failed", "unadmitted", "passed"} {
		t.Run(outcome, func(t *testing.T) {
			w := newAlwaysWorld(t)
			w.pass()
			id := w.integratorID()
			head := w.commitMerge()
			w.endStep(id, "done", "done", doneReturn(head))
			if log := w.pass(); log != "" {
				t.Fatal(log)
			}
			flow := w.flowOf(runEpic)
			if len(flow.Releases) != 0 || len(flow.Checks) != 1 {
				t.Fatalf(
					"integrator claimed lint passed, want pending engine check before credit, got releases=%+v checks=%+v",
					flow.Releases,
					flow.Checks,
				)
			}
			c := flow.Checks[0]
			if c.Gate != "lint" || c.Path != store.OrdinaryMergePath(id) || c.Step != "" || c.Revision != head ||
				!slices.Equal(c.Argv, []string{"./bin/lint"}) ||
				c.Limit != 60 ||
				c.State != store.NodeRunning {
				t.Fatalf("wrong merge check %+v", c)
			}
			w.pass()
			if len(w.fakes.checks.calls) != 1 {
				t.Fatal("queued the same gate twice")
			}
			if outcome != "unadmitted" {
				if err := w.s.SetNodeCheckGrant(t.Context(), c.ID, "grant", "holder"); err != nil {
					t.Fatal(err)
				}
			}
			var end store.NodeCheckEnd
			if outcome == "failed" {
				end.Exit = 1
				end.Stdout = "--- FAIL: TestNeighbor"
			}
			if err := w.s.EndNodeCheck(t.Context(), c.ID, end, runClock()); err != nil {
				t.Fatal(err)
			}
			if log := w.pass(); log != "" {
				t.Fatal(log)
			}
			flow = w.flowOf(runEpic)
			if len(w.fakes.checks.calls) != 1 {
				t.Fatal("resubmitted an ended check")
			}
			passed := outcome == "passed"
			if !slices.ContainsFunc(
				flow.Releases,
				func(r store.ReleaseRun) bool { return r.Part == store.ReleasePartIntegrator && r.Passed == passed },
			) ||
				slices.ContainsFunc(flow.Releases, func(r store.ReleaseRun) bool {
					return r.Part == store.ReleasePartCandidate && r.Head == head && r.Passed
				}) != passed ||
				(!passed && flow.Epic.Phase != store.PhaseStopped) ||
				(!passed && !strings.Contains(flow.Epic.Parked, "Release stopped at Done gate lint on merge "+head)) ||
				(outcome == "failed" && !strings.Contains(flow.Epic.Parked, "TestNeighbor")) {
				t.Fatalf("phase=%s park=%q releases=%+v", flow.Epic.Phase, flow.Epic.Parked, flow.Releases)
			}
		})
	}
}

func TestOrdinaryMergeAssignsGateOnlyToEngine(t *testing.T) {
	t.Setenv("ORRERY_PRIVATE_DELIVERY", "ordinary-v1")
	w := newAlwaysWorld(t)
	w.pass()
	start := w.started(w.integratorID())
	if !strings.Contains(start.Prompt, "Do not run Done gates") ||
		strings.Contains(start.Prompt, "It runs no Done gate") ||
		!strings.Contains(start.Schema, "request an engine check") {
		t.Fatal("integrator still instructed to run the gate too")
	}
}
