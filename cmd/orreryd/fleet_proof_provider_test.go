package main

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetproof"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hosts"
)

func providerFixture(t *testing.T) ProviderPrefix {
	t.Helper()
	now := time.Unix(100, 0)
	boundary := &spotBoundary{spotTest: &spotTest{spotProvider: &spotProvider{t: t}}, records: map[string]spotRecord{}}
	a := spotAuthority{Host: boundary, budget: 3, Now: func() time.Time { return now },
		spotSource: spotSource{Class: hosts.Class{Name: "gates", Launch: []string{"adapter"}}, MaxAge: time.Minute}}
	p := ProviderPrefix{
		Cut:      fleetproof.CollectionCut{ExerciseID: "exercise", Generation: 1},
		Bindings: map[string]ProviderBinding{},
	}
	for _, n := range []string{"1", "2"} {
		launch, stop := "launch-"+n, "stop-"+n
		box := spotBox{
			Region:   "us-west-2",
			Name:     "box-" + n,
			Instance: "i-" + n,
			Token:    "private-" + n,
			State:    stateRunning,
			Market:   "spot",
			Price:    "0.45",
		}
		machine := &fv.FleetMachine{MachineId: "worker-" + n, Incarnation: box.Region + "/" + box.Instance}
		owner := fleetproof.Intervention{
			Occurrence: fleetproof.Occurrence{ExerciseID: p.Cut.ExerciseID, RequestID: "req", WorkloadID: "loss"},
			LeaseID:    "lease-" + n,
			GrantID:    "grant-" + n,
			HolderID:   "holder-" + n,
			AttemptID:  "attempt-" + n,
			Machine:    machine,
			InstanceID: box.Name,
		}
		if n == "1" {
			owner.InterventionID, owner.FenceID = stop, "fence"
		}
		p.Bindings[launch] = ProviderBinding{
			Target: fleet.CapacityIdentity{
				LaunchID:   launch,
				ProviderID: box.Instance,
				Region:     box.Region,
				Name:       box.Name,
				Machine:    machine,
			},
			Owner:     owner,
			ReleaseID: "release-" + n, StopID: stop,
		}
		boundary.records[launch] = spotRecord{
			launch,
			"launch",
			[]spotEvent{
				{
					phaseIssuing,
					box.Region,
					box.Name,
					"",
					box.Token,
				},
				{phaseLaunched, box.Region, box.Name, box.Instance, box.Token},
				{phaseReady, box.Region, box.Name, box.Instance, ""},
			},
		}
		boundary.records[stop] = spotRecord{
			stop,
			"retire",
			[]spotEvent{
				{phaseRetiring, box.Region, box.Name, box.Instance, ""},
				{phaseTerminated, box.Region, box.Name, box.Instance, ""},
			},
		}
		for _, step := range []string{"budget", launch, "presence", stop, "absence", "bill"} {
			now = now.Add(time.Second)
			var r ProviderRead
			var err error
			switch step {
			case launch, stop:
				r, err = a.ReadProofOperation(t.Context(), step, boundary.records[step].Action)
				if step == stop && n == "1" {
					r.Loss = &owner
				}
			case "bill":
				r = ProviderRead{
					At: now,
					Bill: &InstanceBill{
						Region:    box.Region,
						Instance:  box.Instance,
						ReceiptID: "bill-" + n,
						BillableUsec: proto.Int64(
							60000000,
						),
						HourlyUSDMicros: proto.Int64(120000),
						ActualUSDMicros: proto.Int64(2000),
					},
				}
			default:
				boundary.report = spotSample{Limit: "3", Spent: "1.234567", Boxes: []spotBox{}}
				if step != "budget" {
					if step == "absence" {
						box.State = phaseTerminated
					}
					boundary.report.Boxes = append(boundary.report.Boxes, box)
				}
				r, err = a.ReadProofList(t.Context())
				if step == "budget" && err == nil {
					guard, guardErr := a.observation(*r.Sample, r.Fresh, fleet.CapacitySnapshot{}, "")
					if guardErr != nil {
						t.Fatal(guardErr)
					}
					r.Guard = &guard
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			r.LaunchID = launch
			p.Reads = append(p.Reads, r)
		}
	}
	return p
}

func observePrefix(t *testing.T, p ProviderPrefix) []*v1.ProofObservation {
	t.Helper()
	now := time.Unix(120, 0)
	sources := make(map[v1.ProofSource]fleetproof.ObservationProducer)
	for _, source := range []v1.ProofSource{policySource, v1.ProofSource_PROOF_SOURCE_COLLECTOR, v1.ProofSource_PROOF_SOURCE_ORIGIN, v1.ProofSource_PROOF_SOURCE_TEST_REPORT, v1.ProofSource_PROOF_SOURCE_DESTINATION} {
		sources[source] = func(_ context.Context, cut fleetproof.CollectionCut) (fleetproof.ObservationBatch, error) {
			return fleetproof.ObservationBatch{Cut: cut}, nil
		}
	}
	ports := ProofServicePorts{
		Producers: sources,
		Provider: &ProofProviderSources{Class: "gates", Provenance: v1.ProofProvenance_PROOF_PROVENANCE_SYNTHETIC,
			Read: func(context.Context, fleetproof.CollectionCut) (ProviderPrefix, error) { return p, nil }},
	}
	cuts := &proofCuts{
		cut:   p.Cut,
		fresh: fleet.Freshness{ObservedAt: now, ValidUntil: now.Add(time.Minute), Authenticated: true},
	}
	service := serviceCursor{
		clock:      heldClock{at: now},
		id:         p.Cut.ExerciseID,
		collection: cuts,
		producers:  ports.snapshotProducers(),
	}
	cursor, err := service.open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	c := enginehost.ProofController{
		Sources: cursor.Sources,
		Caller: func(context.Context) (enginehost.ProofCaller, error) {
			return enginehost.ProofCaller{LocalOperator: true, OutsideWork: true}, nil
		},
	}
	facts, err := c.Observe(t.Context(), p.Cut.ExerciseID)
	if err != nil {
		t.Fatal(err)
	}
	return facts
}

func TestFleetR12_ProofProviderSources(t *testing.T) {
	t.Run("lifecycle", func(t *testing.T) {
		facts := observePrefix(t, providerFixture(t))
		var order []string
		for i, o := range facts {
			if o.ReasonCode != "" || i > 0 && o.Observed.AsTime().Before(facts[i-1].Observed.AsTime()) {
				t.Fatal("invalid order or unresolved read", i, o.ReasonCode)
			}
			f := o.GetProvider()
			switch o.Source {
			case policySource:
				if !o.GetCost().GetBudgetAuthorized() || o.GetCost().GetBudgetRemainingUsdMicros() != 1765433 {
					t.Fatal("budget")
				}
				order = append(order, "budget")
			case billingSource:
				c := o.GetCost()
				if c.GetActualUsdMicros() != 2000 || c.GetBillableUsec() != 60000000 ||
					c.GetHourlyUsdMicros() != 120000 {
					t.Fatal("billing")
				}
				order = append(order, "bill")
			case providerSource:
				if f.GetUncertain() || !f.GetAuthorized() {
					t.Fatal("unverified provider")
				}
				if f.Action == "list" {
					if !f.GetListSucceeded() {
						t.Fatal("list failed")
					}
					if len(f.Instances) == 0 {
						order = append(order, "zero")
					} else {
						order = append(order, f.Instances[0].Machine.MachineId)
					}
				} else {
					order = append(order, f.Action+"/"+f.Receipt.ArtifactId)
				}
			default:
				t.Fatalf("unexpected provider fixture source %v", o.Source)
			}
		}
		want := []string{
			"zero",
			"budget",
			"launch/launch-1",
			"worker-1",
			"interrupt/stop-1",
			"zero",
			"bill",
			"zero",
			"budget",
			"launch/launch-2",
			"worker-2",
			"retire/stop-2",
			"zero",
			"bill",
		}
		if !slices.Equal(order, want) {
			t.Fatal(order)
		}
		t.Log("verified operation identities and source order", order)
	})
	t.Run("wrong-resource", func(t *testing.T) {
		p := providerFixture(t)
		p.Reads[5].Bill.Instance = "i-2"
		p.Reads[8].Class = "other"
		facts := observePrefix(t, p)
		if facts[6].GetCost().ActualUsdMicros != nil || facts[10].GetProvider().GetListSucceeded() {
			t.Fatal("accepted evidence from another resource or class")
		}
	})
	t.Run("unknown-bill", func(t *testing.T) {
		p := providerFixture(t)
		p.Reads[5].Bill = &InstanceBill{Region: "us-west-2", Instance: "i-1", ReceiptID: "pending"}
		o := observePrefix(t, p)[6]
		c := o.GetCost()
		if o.ReasonCode != "instance-billing-unavailable" || c.ActualUsdMicros != nil || c.BillableUsec != nil ||
			c.HourlyUsdMicros != nil {
			t.Fatal("invented cost")
		}
		t.Log(o.ReasonCode, "unknown charge, billable duration and rate")
	})
	for _, name := range []string{"stale-list", "empty-list", "external-arrival", "wrong-incarnation", "wrong-fence", "denied-guard"} {
		t.Run(name, func(t *testing.T) {
			p := providerFixture(t)
			switch name {
			case "stale-list":
				p.Reads[4].Fresh.ValidUntil = p.Reads[4].At
			case "empty-list":
				p.Reads[4].Sample.Boxes = []spotBox{}
			case "external-arrival":
				p.Reads[2].Sample.Boxes = append(
					p.Reads[2].Sample.Boxes,
					spotBox{
						Region:   "us-west-2",
						Instance: "foreign",
						Name:     "external",
						State:    "pending",
						Market:   "spot",
					},
				)
			case "wrong-incarnation":
				p.Bindings["launch-1"].Target.Machine.Incarnation = "us-west-2/other"
			case "wrong-fence":
				p.Reads[3].Loss.FenceID = "other"
			case "denied-guard":
				p.Reads[0].Guard.Permission = fleet.CapacityDenied
			}
			facts := observePrefix(t, p)
			switch name {
			case "external-arrival":
				rows := facts[3].GetProvider().Instances
				if len(rows) != 2 || !rows[1].GetPending() || !rows[1].GetUncertain() ||
					!facts[4].GetProvider().GetUncertain() {
					t.Fatal("lost external occupant")
				}
			case "wrong-incarnation":
				if !facts[2].GetProvider().GetUncertain() {
					t.Fatal("wrong machine")
				}
			case "wrong-fence":
				if !facts[4].GetProvider().GetUncertain() {
					t.Fatal("wrong intervention")
				}
			case "denied-guard":
				if facts[1].GetCost().GetBudgetAuthorized() || facts[2].GetProvider().GetAuthorized() {
					t.Fatal("positive balance granted permission")
				}
			default:
				if !facts[5].GetProvider().GetUncertain() || facts[6].GetCost().ActualUsdMicros != nil ||
					!facts[9].GetProvider().GetUncertain() {
					t.Fatal("unconfirmed disappearance")
				}
			}
		})
	}
	t.Run("delayed-billing", func(t *testing.T) {
		p := providerFixture(t)
		bill := p.Reads[5]
		p.Reads = slices.Delete(p.Reads, 5, 6)
		before := observePrefix(t, p)
		if len(before) != 13 || before[6].GetProvider() == nil {
			t.Fatal("premature bill")
		}
		bill.At = p.Reads[len(p.Reads)-1].At.Add(time.Second)
		p.Reads = append(p.Reads, bill)
		p.Cut.Generation++
		after := observePrefix(t, p)
		if after[13].InstanceId != "box-1" || after[13].GetCost().GetActualUsdMicros() != 2000 {
			t.Fatal("late bill lost")
		}
		t.Log("late bill joined to first incarnation after replacement retirement")
	})
	t.Run("restart", func(t *testing.T) {
		p := providerFixture(t)
		data, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		var restored ProviderPrefix
		if err = json.Unmarshal(data, &restored); err != nil {
			t.Fatal(err)
		}
		p.Reads = p.Reads[:5]
		restored.Cut.Generation++
		before, after := observePrefix(t, p), observePrefix(t, restored)
		if len(before) != 6 || len(after) != 14 ||
			!slices.EqualFunc(before, after[:6], func(a, b *v1.ProofObservation) bool { return proto.Equal(a, b) }) {
			t.Fatal("changed prefix")
		}
		t.Log("reopened stable prefix through affirmative absence before billing")
	})
}
