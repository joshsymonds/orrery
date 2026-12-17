package grants

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

func TestFleetR5_CompleteSnapshot(t *testing.T) {
	t.Parallel()
	for _, n := range []int{40, 400} {
		at := time.Unix(1800000000, 0)
		b := NewBroker(
			Config{
				Host:   "node",
				Sample: func(context.Context, string) (HostState, error) { t.Error("unexpected probe"); return HostState{}, nil },
				Now:    func() time.Time { return at },
			},
		)
		t.Cleanup(b.Close)
		b.mu.Lock()
		b.holds[memberKey{host: "node", name: "slot"}] = at
		b.samples["node"] = hostSample{
			read:  true,
			at:    at,
			state: HostState{Scopes: map[string]uint64{"scope": 37}, Sample: &fleetv1.FleetSample{SampleId: "sample1"}},
		}
		for i := 1; i <= n; i++ {
			req := Request{
				Project:   fmt.Sprintf("p%d", i%9),
				Kind:      KindCapture,
				Host:      "node",
				Command:   []string{"sh", "-c", strings.Repeat("line;", 500)},
				Starting:  Requirement{Cores: 2},
				Submitted: &fleetv1.FleetDimensions{CpuCores: proto.Float64(3)},
			}
			b.waiting = append(b.waiting, &waiter{req: req, id: fmt.Sprintf("req-%03d", i), queuedAt: at})
		}
		b.detached["run"] = &waiter{
			id:        "active",
			req:       Request{Kind: KindCapture, Host: "node", Project: "own", Command: []string{"test"}},
			grant:     &Grant{ID: "run"},
			grantedAt: at,
		}
		b.mu.Unlock()
		cut, err := b.SignalSnapshot(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		last := fmt.Sprintf("req-%03d", n)
		if len(cut.Waiting) != n || cut.Waiting[n-1].Request != last || len(cut.Status.Holds) != 1 ||
			len(cut.Running) != 1 ||
			cut.Attempts["run"].RequestID != "active" ||
			len(cut.Settling) != 1 ||
			len(b.FleetBoard().First) != 5 {
			t.Fatalf(
				"incomplete cut: waits=%d runs=%d holds=%d settling=%d",
				len(cut.Waiting),
				len(cut.Running),
				len(cut.Status.Holds),
				len(cut.Settling),
			)
		}
		cut.Waiting[n-1].Command[0] = "changed"
		cut.Running[0].Command[0] = "changed"
		cut.Status.Hosts[0].State.Scopes["scope"] = 0
		cut.Samples["node"].SampleId = "changed"
		*cut.Requests[last].Submitted.CpuCores = 0
		again, err := b.SignalSnapshot(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if cut.ID == "" || cut.ID != again.ID || again.Waiting[n-1].Command[0] != "sh" ||
			again.Running[0].Command[0] != "test" ||
			again.Status.Hosts[0].State.Scopes["scope"] != 37 ||
			again.Samples["node"].SampleId != "sample1" ||
			again.Requests[last].Submitted.GetCpuCores() != 3 || again.Requests[last].Minimum.GetCpuCores() != 2 || again.Requests[last].Minimum.RamBytes != nil {
			t.Fatal("mutation reached broker")
		}
		t.Logf("total=%d last=%s legacy=5 held=1 running=1 settling=1 immutable scope=37", n, last)
	}
}

func TestAdmissionJournal(t *testing.T) {
	b := NewBroker(Config{Host: "controller"})
	t.Cleanup(b.Close)
	prior := &fleetv1.FleetFeedback{Actual: &fleetv1.FleetDimensions{RamBytes: proto.Int64(937)}}
	w := &waiter{
		id: "local",
		req: Request{
			SignalID: "capture:one",
			Host:     "worker",
			Kind:     KindCapture,
			Command:  []string{"tool", "private-argument"},
			Provenance: &fleetv1.FleetProvenance{
				Workload: "recipe/go-whole/abc",
			},
			Prior: []*fleetv1.FleetFeedback{prior},
		},
	}
	w.review.token = "token"
	b.waiting = append(b.waiting, w)
	raw, err := json.Marshal(b.MemberOffers())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "capture:one") || !strings.Contains(string(raw), "go-whole") ||
		strings.Contains(string(raw), "private-argument") {
		t.Errorf("unidentified offer %s", raw)
	}
	snap := w.signalRequest()
	if len(snap.Prior) != 1 || snap.Prior[0].Actual.GetRamBytes() != 937 {
		t.Fatal("snapshot lost history")
	}
	*snap.Prior[0].Actual.RamBytes = 0
	if prior.Actual.GetRamBytes() != 937 {
		t.Fatal("snapshot aliases broker history")
	}
}
