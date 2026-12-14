package enginehost

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/fleetinventory/inventorytest"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestFleetR9_LiveFacts(t *testing.T) {
	h := inventorytest.New(t)
	ctx := t.Context()
	site := FleetInventory{
		Source: fleetinventory.Production{
			Getenv:     h.Getenv,
			Controller: "control",
			Store:      store.NewReader(filepath.Join(h.State, "orrery.db")),
			Resolve:    h.Lookup,
			Now:        h.Now,
			Facts:      func(context.Context, string) (fleet.Facts, map[string]float64, error) { return fleet.Facts{}, nil, nil },
		},
	}
	board, err := site.Inventory(ctx, h.Binding, h.At)
	if err != nil || len(board.Routes) != 1 {
		t.Fatalf("board: %v %v", board.Findings, err)
	}
	var c fleet.Candidate
	for _, c = range board.Routes {
		if !(fleet.Constraints{}).Check(c).Satisfied {
			t.Fatalf("unsatisfied route: %+v", c)
		}
	}
	observed := board.Inventory.Facts.Machines[0]
	if observed.Host != "lab" || *observed.Hardware.RAMBytes != 8192*1024 || *observed.Free.RAMBytes != 4096*1024 ||
		len(observed.Toolchains) != 1 {
		t.Fatalf("bad observation: %+v", observed)
	}
	c.Inventory = fleet.Inventory{}
	h.At = h.At.Add(time.Second)
	h.Worker.Observed = h.At
	live, err := site.Live(ctx, c)
	if err != nil || !live.Inventory.Facts.Machines[0].Freshness.ObservedAt.Equal(h.At) {
		t.Fatalf("pre-start: %v", err)
	}
	sample, err := site.ReadSample(ctx, c, h.Worker.Binding)
	if err != nil || sample.SampleID != "lab-3" || sample.Source != "ssh" || h.Origin.Reads != 2 {
		t.Fatalf("in-run sample: %+v %v", sample, err)
	}
	t.Log(
		"board and pre-start read new measured capacity and locked executable; in-run counters from destination lab-3, never forwarding PC",
	)
	owners := h.Worker.Owners
	if _, err = site.ReadSample(
		ctx,
		c,
		h.Origin.Binding,
	); err == nil || h.Worker.Reads != 3 ||
		owners != h.Worker.Owners {
		t.Fatal("wrong worker sampled")
	}
	t.Run("committed-pre-start-and-use", func(t *testing.T) { checkLiveUse(t, h, site, c) })
	h.Worker.Tool = "changed"
	if _, err = site.Live(ctx, c); err == nil {
		t.Fatal("changed tool trusted")
	}
	h.Worker.Tool = h.Installed.Endpoints[1].Tools[0].SHA256
	h.Worker.Observed = h.At.Add(-time.Minute)
	if _, err = site.ReadSample(ctx, c, h.Worker.Binding); err == nil {
		t.Fatal("stale sample accepted")
	}
	h.Worker.Observed = h.At
	h.Worker.OnRead = func() { h.Installed.Paths = nil }
	if _, err = site.Live(ctx, c); err == nil {
		t.Fatal("reach revoked during observation")
	}
	reads := h.Worker.Reads
	if _, err = site.ReadSample(ctx, c, h.Worker.Binding); err == nil || h.Worker.Reads != reads {
		t.Fatal("contact after route withdrawal")
	}
	t.Log(
		"changed tool, stale counters, wrong destination and reach revoked mid-observation refused; no capacity guessed",
	)
}

type liveJournal struct{ state store.FleetRestore }

func (j *liveJournal) RestoreFleet(context.Context) (store.FleetRestore, error) { return j.state, nil }

func checkLiveUse(t *testing.T, h *inventorytest.Home, site FleetInventory, c fleet.Candidate) {
	t.Helper()
	ctx := t.Context()
	grant := fleettransport.Grant{
		Request: h.Installed.Request,
		Board: &fleetv1.FleetRecord{
			RecordId: "board",
			Body:     &fleetv1.FleetRecord_Board{Board: &fleetv1.FleetBoard{}},
		},
		Ruling: &fleetv1.FleetRecord{
			RecordId: "ruling",
			Body:     &fleetv1.FleetRecord_Ruling{Ruling: &fleetv1.FleetRuling{BoardId: "board"}},
		},
		Lease: &fleetv1.FleetRecord{
			RecordId: "lease",
			Body: &fleetv1.FleetRecord_Lease{
				Lease: &fleetv1.FleetLease{
					GrantId:  "grant",
					HolderId: "holder",
					Machine:  c.Destination,
					RulingId: "ruling",
				},
			},
		},
		Attempt: &fleetv1.FleetRecord{
			RecordId: "attempt",
			Body: &fleetv1.FleetRecord_Attempt{
				Attempt: &fleetv1.FleetAttempt{LeaseId: "lease", Machine: c.Destination},
			},
		},
	}
	history := fleet.History{
		Request: grant.Request,
		Records: []*fleetv1.FleetRecord{grant.Board, grant.Ruling, grant.Lease, grant.Attempt},
	}
	owner, _ := store.FleetOwner(history)
	use := fleet.Use{
		DecisionID: "decision",
		Attempt:    owner,
		Version:    fleet.RequestVersion{RequestID: c.RequestID},
		Placement:  fleet.Placement{Destination: c.Destination, RouteID: c.RouteID, HolderID: "holder"},
	}
	journal := &liveJournal{
		state: store.FleetRestore{
			Histories: []fleet.History{history},
			Decisions: []store.FleetDecision{
				{
					ID:          use.DecisionID,
					Allocations: map[string]fleet.Allocation{"lease": {}},
					Batch: fleet.Batch{
						Actions: []fleet.Action{{Kind: fleet.Admit, Target: &use.Version, Placement: &use.Placement}},
					},
				},
			},
		},
	}
	site.Journal = journal
	if err := site.BeforeUse(ctx, use); err != nil {
		t.Fatal(err)
	}
	access, err := site.Current(ctx, grant, c.Route)
	if err != nil || access.Endpoint.SSHHost != "lab.invalid" || access.Endpoint.Local ||
		access.Endpoint.Observation.Host != "lab" {
		t.Fatalf("current: %v %+v", err, access.Endpoint)
	}
	reads := h.Worker.Reads
	h.Worker.Status.WorkerProtocol++
	if err = site.BeforeUse(ctx, use); err == nil {
		t.Fatal("worker protocol skew accepted")
	}
	h.Worker.Status.WorkerProtocol--
	h.Worker.Status.Authority.BootID = "different"
	if _, err = site.Current(ctx, grant, c.Route); err == nil {
		t.Fatal("changed owner boot accepted")
	}
	h.Worker.Status.Authority.BootID = h.Worker.Binding.BootID
	journal.state.Histories = nil
	if _, err = site.Current(ctx, grant, c.Route); err == nil || h.Worker.Reads != reads {
		t.Fatal("contact after revocation")
	}
	t.Log(
		"committed placement rechecked before start and SSH use; worker protocol skew, changed boot and withdrawn grant refused",
	)
}
