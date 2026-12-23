package interpret

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// The publisher drives the nonpublisher's review. A pause can interrupt that
// review with no verdict after both contributions have passed their gates.
// No approval carries over to a different candidate.
func TestShipperPeerReviewInterrupted(t *testing.T) {
	for _, hold := range []bool{false, true} {
		name := "intact selection"
		if hold {
			name = "peer paused"
		}
		t.Run(name, func(t *testing.T) {
			w, origin, first, tip := shippingPair(t)
			head := passShippingGates(t, w, []string{runEpic, releaseSecondEpic}, first, tip)
			w.ledger.missing = "solution"
			if hold {
				w.ledger.during = func() {
					if err := w.s.PauseEpic(
						t.Context(),
						releaseSecondEpic,
						store.Maker{By: store.MakerOwner},
						runClock(),
					); err != nil {
						t.Fatal(err)
					}
				}
			}
			w.pass()
			if len(w.fakes.checks.calls) != 2 || nodeGit(t, origin, "rev-parse", "main") == head {
				t.Fatal("incomplete review published")
			}
			if !hold {
				if w.flowOf(runEpic).Epic.Phase != store.PhaseStopped {
					t.Fatal("missing proof silently dropped")
				}
				return
			}
			d, err := store.LastShipping(w.flowOf(runEpic).Releases)
			if err != nil || d.State != store.ShippingReturned || !strings.Contains(d.Reason, "solution") {
				t.Fatalf("review failure missing from withdrawn group: %s %v", d.Reason, err)
			}
			w.ledger.missing = ""
			if !w.flowOf(releaseSecondEpic).Epic.Paused {
				t.Fatal("pause was lost")
			}
			chooseShipment(t, w, 1, runEpic)
			carryPush(t, w, 2, tip, 0)
			peer := w.flowOf(releaseSecondEpic)
			if !peer.Epic.Paused || len(releaseRunsOf(peer.Releases, store.ReleasePartStep)) != 0 ||
				nodeGit(t, origin, "rev-parse", "main") != tip || w.flowOf(runEpic).Epic.Phase != "released" {
				t.Fatalf("solo release did not preserve the pause: %s", w.logs)
			}
		})
	}
}
