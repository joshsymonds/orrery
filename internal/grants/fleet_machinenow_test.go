package grants

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/hosts"
)

// TestMachineNowGrantedRunsListTheMachineEachCountsOn grants a run a route sends to placeFixed and a run another host
// requests with no route and no machine named. testHost, the broker's own host, is full, so the sent run goes to
// placeFixed. The broker's GrantedRuns lists the placed run under placeFixed, the machine it was placed on, and the
// unplaced run under otherHost, the host that requested it, not under the broker's own host.
func TestMachineNowGrantedRunsListTheMachineEachCountsOn(t *testing.T) {
	s := openStore(t)
	states := newAdmitHosts()
	states.set(testHost, placeState(2, 2))
	states.set(placeFixed, placeState(4, 0))
	states.set(otherHost, placeState(8, 0))
	sizes := newFitSizes()
	sizes.set("sent", placeCores(2))
	sizes.set("requested", placeCores(2))
	b, ends := fitBroker(t, s, states, sizes.expect, map[string]HostProcesses{placeFixed: nil, otherHost: nil}, nil)
	b.SetClasses([]hosts.Class{placeFixedClass(placeFixed)}, "")
	route := Route{Runner: "ssh", Classes: []string{"fixed"}}

	sentReq := placeRun(awakePool(t, "fleet", 4, "m1", "m2"), testHost, "sent", "sent", route)
	sentReq.Epic, sentReq.Task = "epic sent", "T1"
	sent := placedRun(t, b, ends, sentReq, placeFixed)

	requestedDef := onHost(awakePool(t, "fleet", 4, "d1", "d2"), otherHost)
	requestedReq := placeRun(requestedDef, otherHost, "requested", "requested")
	requestedReq.Epic, requestedReq.Task = "epic requested", "T2"
	requested, _ := grantOf(t, b, requestedReq)
	awaitQuiet(b, ends)

	want := []GrantedRun{
		{
			Grant: sent.ID, Machine: placeFixed, Host: testHost, Epic: "epic sent", Task: "T1", Project: admitProject,
			Kind: KindCapture, Argv: []string{"sent"}, GrantedAt: sent.GrantedAt,
		},
		{
			Grant: requested.ID, Machine: otherHost, Host: otherHost, Epic: "epic requested", Task: "T2",
			Project: admitProject, Kind: KindCapture, Argv: []string{"requested"}, GrantedAt: requested.GrantedAt,
		},
	}
	// Grant ids are random, so the runs come in the order of their ids, as the broker lists them.
	slices.SortFunc(want, func(x, y GrantedRun) int { return strings.Compare(x.Grant, y.Grant) })
	if got := b.GrantedRuns(); !reflect.DeepEqual(got, want) {
		t.Fatalf("granted runs = %+v, want %+v", got, want)
	}
}
