package enginehost

import (
	"context"
	"errors"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetproof"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

type interventionHost struct {
	*capacityScript
	op                      string
	effects                 int
	guarded, approved, lost bool
	probe                   func()
}

func (h *interventionHost) Command(ctx context.Context, call hostexec.CommandCall) ([]byte, error) {
	if slices.Equal(call.Argv, h.adapter.Class.List) {
		return h.capacityScript.Command(ctx, call)
	}
	h.effects++
	h.probe()
	head := h.head()
	if !h.guarded || !h.approved || head.Intervention != h.op || head.PlacementOpen ||
		!slices.Equal(call.Argv, []string{"private", "retire", h.box.Name, h.op, h.box.Region, h.box.ProviderID}) {
		h.t.Fatal("wrong coordinates, missing intent or unlocked effect")
	}
	if h.lost {
		return nil, context.DeadlineExceeded
	}
	h.box = fleet.CapacityIdentity{}
	return []byte{}, nil
}

func TestFleetR12_ProofIntervention(t *testing.T) {
	for _, name := range []string{"safe", "concurrent-work", "collection", "stale", "foreign", "lost-reply", "duplicate", "restart", "released-lookup", "missing-approval", "revoked-approval", "wrong-target", "exact-operation", "uncertain-absence", "callback", "changed-owner", "external-arrival", "uncertain-list", "missing-operator", "stale-approval", "destination-collection", "other-grant", "late-list"} {
		t.Run(name, func(t *testing.T) { exerciseIntervention(t, name) })
	}
}

func exerciseIntervention(t *testing.T, name string) {
	t.Helper()
	ctx := t.Context()
	s := newCapacityScript(t)
	s.apply(s.view(), fleet.CapacityLaunch)
	s.box.Machine.Incarnation = s.box.Region + "/" + s.box.ProviderID
	s.change = func(obs *fleet.CapacityObservation) {
		if obs.Presence == fleet.CapacityPresent && s.box.Machine != nil {
			obs.Provider.Instances[0].HourlyUSD = new(1.0)
			obs.Occupants = []string{s.box.Machine.Incarnation}
		}
	}
	s.apply(s.view(), fleet.CapacityReuse)
	target := fleetproof.Intervention{
		Occurrence:     fleetproof.Occurrence{ExerciseID: "exercise", WorkloadID: "loss", RequestID: "request"},
		InterventionID: "loss-one",
		GrantID:        "grant",
		HolderID:       "holder",
		LeaseID:        "lease",
		AttemptID:      "attempt",
		FenceID:        "list",
		Machine:        proto.CloneOf(s.box.Machine),
		InstanceID:     s.box.ProviderID,
	}
	h := &interventionHost{capacityScript: s, op: interventionKey(target)}
	l := s.adapter
	l.Class.Launch = []string{"private", "launch", l.Class.Name}
	l.Class.Retire = []string{"private", "retire"}
	l.Class.List = []string{"private", "list", l.Class.Name}
	l.Hosts = hostexec.Map{l.Class.Launcher: h}
	l.InterventionGuard = func(_ context.Context, op fleet.CapacityOperation, run func() error) error {
		if op.OperationID != h.op || !sameCapacity(op.Target, s.box) {
			t.Fatal("wrong guard operation")
		}
		h.guarded = true
		defer func() { h.guarded = false }()
		return run()
	}
	fresh := s.head().Observation.Provider.Freshness
	approval := ProofInterventionApproval{
		Target:     target,
		OperatorID: "operator",
		ApprovalID: "approval",
		Approved:   true,
		Disposable: true,
		Freshness:  fresh,
	}
	activity := ProofActivity{
		Running:         []fleet.AttemptFence{interventionOwner(target)},
		Complete:        true,
		CollectionClear: true,
		Freshness:       fresh,
	}
	op := NewProofIntervention(
		func(_ context.Context, _ fleetproof.Intervention, run func(ProofOperatorRead) error) error {
			h.approved = true
			defer func() { h.approved = false }()
			return run(func(context.Context) (ProofInterventionApproval, ProofActivity, error) {
				return approval, activity, nil
			})
		},
	)
	db := epicTestStore(t)
	l.control = s.control
	installation := ProofInstallation{Loss: op}
	installation = installation.bindIntervention(FleetAdapters{
		FleetInstallation: FleetInstallation{Store: db}, Provider: FleetProvider{Launcher: l},
	}, &grants.Broker{})
	bound, ok := installation.Loss.(*ProofIntervention)
	if !ok || bound.sole == nil || bound.fence == nil || bound == op {
		t.Fatal("missing controller binding")
	}
	// The live broker check is exercised with a ruled grant in grants.
	op = bound
	live := true
	op.sole = func(context.Context, fleet.CapacitySnapshot, fleet.AttemptFence) bool { return live }

	s.history.Occupancy.Uses = []fleet.CapacityUse{
		{
			Target:    s.box,
			RequestID: "request",
			GrantID:   "grant",
			LeaseID:   "lease",
			HolderID:  "holder",
			AttemptID: "attempt",
		},
	}
	h.probe = func() {
		blocked := make(chan bool)
		go func() {
			if s.control.mu.TryLock() {
				s.control.mu.Unlock()
				blocked <- false
				return
			}
			// A release of this grant must fail while unrelated writes make progress.
			blocked <- s.owners.Closed && db.EndGrant(ctx, target.GrantID) != nil && db.EndGrant(ctx, "unrelated") == nil
		}()
		if !<-blocked || !h.approved || !h.guarded {
			t.Fatal("placement or capacity decision escaped fence")
		}
	}
	want := 0
	switch name {
	case "late-list":
		before := s.change
		s.change = func(obs *fleet.CapacityObservation) {
			before(obs)
			if s.head().Intervention != "" {
				s.external = true
			}
		}
	case "missing-operator":
		op.operator = nil
	case "stale-approval":
		approval.Freshness.ValidUntil = s.now
	case "other-grant":
		s.history.Occupancy.Uses = append(
			s.history.Occupancy.Uses,
			fleet.CapacityUse{Target: s.box, GrantID: "another"},
		)
	case "destination-collection":
		activity.CollectionClear = false
	case "missing-approval":
		approval.ApprovalID = ""
	case "wrong-target":
		approval.Target.AttemptID = "different"
	case "collection":
		s.history.Occupancy.Uses[0].Collection = fleet.CollectionPending
	case "foreign":
		s.external = true
	case "uncertain-list":
		s.failList = true
	case "stale":
		activity.Freshness.ValidUntil = s.now
	case "callback", "changed-owner", "revoked-approval", "external-arrival", "concurrent-work":
	default:
		want = 1
	}
	h.lost = want == 1 && name != "safe"
	checks := 0
	check := func(current ProofOwnership) error {
		checks++
		h.probe()
		if !current.matches(target, s.now) {
			t.Fatal("incorrect ownership callback")
		}
		switch name {
		case "callback":
			return errors.New("denied")
		case "changed-owner":
			live = false
		case "revoked-approval":
			approval.Approved = false
		case "external-arrival":
			s.external = true
		case "concurrent-work":
			activity.Running = append(activity.Running, fleet.AttemptFence{})
		}
		return nil
	}
	fact, err := op.InterruptIf(ctx, target, check)
	if h.effects != want {
		t.Fatalf("effects=%d want=%d checks=%d err=%v", h.effects, want, checks, err)
	}
	if want == 0 {
		if err == nil || fact != nil {
			t.Fatal("unsafe success")
		}
		t.Log("unsafe effects=0")
		return
	}
	if checks != 1 || (err != nil) != h.lost || (fact == nil) != h.lost {
		t.Fatal("unexpected command result", err)
	}
	if h.lost {
		if _, lookupErr := op.LookupIntervention(ctx, target); lookupErr == nil {
			t.Fatal("live provider settled lost reply")
		}
	}
	if name == "duplicate" {
		if _, dupErr := op.InterruptIf(ctx, target, check); dupErr == nil || h.effects != 1 || checks != 1 {
			t.Fatal("ambiguous operation replayed while owner remained live")
		}
	}
	if name == "restart" {
		s.restart()
		op = NewProofIntervention(nil)
		op.control, op.launcher = s.control, l
	}
	if h.lost {
		h.confirmAbsence(name)
	}

	view := s.view()
	if view.Snapshot.Intervention != "" || len(view.Snapshot.Fenced) != 1 || s.accounts != 1 || len(s.woken) == 0 {
		t.Fatal("absence did not fence and hand off once")
	}
	live = false
	if name == "released-lookup" {
		s.history.Occupancy.Uses = nil
	}
	if name == "exact-operation" {
		before := s.change
		s.change = func(obs *fleet.CapacityObservation) { obs.CoveredOperation = "different" }
		if _, err := op.LookupIntervention(ctx, target); err == nil {
			t.Fatal("accepted wrong operation")
		}
		s.change = before
	}
	wrong := target
	wrong.FenceID = "different"
	if _, err := op.LookupIntervention(ctx, wrong); err == nil {
		t.Fatal("wrong target lookup")
	}
	recovered, err := op.LookupIntervention(ctx, target)
	if err != nil || recovered.GetIntervention().GetInterventionId() != target.InterventionID ||
		recovered.GetObservationId() != h.op ||
		!proto.Equal(recovered.GetMachine(), target.Machine) ||
		fact != nil && !proto.Equal(fact, recovered) {
		t.Fatal("lost exact correlation", err)
	}
	if _, err := op.InterruptIf(ctx, target, check); err == nil || h.effects != 1 || s.accounts != 1 {
		t.Fatal("replay")
	}
	t.Log(
		"authorized synthetic effects=1 exact coordinates and operation matched; unsafe effects=0 replays=0 placement fenced until confirmed absence; interrupted accounts=1",
	)
}

func (h *interventionHost) confirmAbsence(name string) {
	view := h.view()
	if !h.owners.Closed || view.Snapshot.Intervention != h.op || slices.Contains(view.Actions, fleet.CapacityReuse) {
		h.t.Fatal("occupied slot reopened")
	}
	if name == "uncertain-absence" {
		h.failList = true
		if h.view().Snapshot.Intervention == "" || h.accounts != 0 {
			h.t.Fatal("uncertain absence released")
		}
		h.failList = false
	}
	h.box = fleet.CapacityIdentity{}
}

func TestFleetR12_ActivityIdentity(t *testing.T) {
	target := fleetproof.Intervention{
		Occurrence:     fleetproof.Occurrence{ExerciseID: "exercise", WorkloadID: "workload", RequestID: "request"},
		InterventionID: "intervention", FenceID: "fence", LeaseID: "lease", GrantID: "grant",
		HolderID: "holder", AttemptID: "attempt", InstanceID: "i-owned",
		Machine: &fv.FleetMachine{MachineId: "machine", Incarnation: "us-west-2/i-owned"},
	}
	id, ok := ProofActivityIdentity(target)
	if !ok || id.OperationID != interventionKey(target) || id.ProviderIncarnation != "us-west-2/i-owned" ||
		id.MachineID != "machine" || id.InstanceID != "i-owned" || id.AttemptID != "attempt" {
		t.Fatalf("complete target not carried exactly: %+v %v", id, ok)
	}
	for name, mutate := range map[string]func(*fleetproof.Intervention){
		"no-machine":     func(x *fleetproof.Intervention) { x.Machine = nil },
		"no-incarnation": func(x *fleetproof.Intervention) { x.Machine = &fv.FleetMachine{MachineId: "machine"} },
		"no-workload":    func(x *fleetproof.Intervention) { x.WorkloadID = "" },
		"no-attempt":     func(x *fleetproof.Intervention) { x.AttemptID = "" },
	} {
		incomplete := target
		mutate(&incomplete)
		if _, ok := ProofActivityIdentity(incomplete); ok {
			t.Fatalf("%s accepted for exclusion", name)
		}
	}
}
