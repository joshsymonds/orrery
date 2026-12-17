package enginehost

import (
	"context"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
)

func TestWardenLiveDemand(t *testing.T) {
	ctx, at := t.Context(), commandStartTime()
	st := epicTestStore(t)
	scope := SignalScope{Session: "writer", Project: "paper"}
	for _, id := range []string{"abandoned", "unresolved", "queued"} {
		req := signalSubmission(
			scope.Session,
			"writer",
			scope.Project,
			"linux",
			[]string{"/bin/tool"},
			at,
			&fleetv1.FleetDimensions{CpuCores: proto.Float64(1)},
		)
		req.RequestId, req.Argv = id, []string{"/bin/tool"}
		fleet.Size(req)
		r4Check(t, st.Submit(ctx, req))
		if id == "unresolved" {
			course := r4Course(t, st, grants.KindCommand, id, "")
			r4Check(t, course.run.signals.begin(ctx, grants.Grant{ID: "old"}, at))
		}
	}
	broker := &retryBroker{cut: grants.SignalSnapshot{At: at,
		Waiting: []grants.BoardWait{{Request: "queued", Project: scope.Project, Since: at}},
		Running: []grants.BoardRun{{Grant: "live", Project: scope.Project, Since: at, Machine: "worker"}}}}
	reads := &MachineReads{Store: st, Broker: broker, Now: commandStartTime}
	access := reads.SignalAccess(st)
	page, err := access.Board(ctx, scope, &v1.WardenBoardRequest{})
	r4Check(t, err)
	preview := JudgeView(judgeCut(ctx, &broker.cut, "", "", nil))
	if !strings.Contains(preview, "waiting=1 running=1") || page.Counts["waiting"] != 1 || page.Counts["running"] != 1 {
		t.Errorf("preview %s vs tool %v", preview, page.Counts)
	}
	for _, id := range []string{"abandoned", "unresolved"} {
		detail, readErr := access.Board(ctx, scope, &v1.WardenBoardRequest{Request: id})
		r4Check(t, readErr)
		if len(detail.Entries) != 1 || detail.Entries[0].State != "journal" {
			t.Errorf("unconfirmed demand %s: %v", id, detail.Counts)
		}
	}
}

type offeredPressure struct{ *memberLab }

func (*offeredPressure) SignalSnapshot(ctx context.Context) (grants.SignalSnapshot, error) {
	return grants.SignalSnapshot{Machines: []grants.FleetBoardMachine{{Name: "a"}, {Name: "b"}, {Name: "worker"}},
		Samples: map[string]*fleetv1.FleetSample{"worker": {Source: "direct"}}}, ctx.Err()
}

func TestWardenOfferedPressure(t *testing.T) {
	f := newFleetWardenTest(t, "")
	lab := &memberLab{f.broker, make(chan []grants.MemberDecision, 1)}
	f.warden.cfg.Broker = &offeredPressure{lab}
	f.wake(grants.FleetWakeMember)
	id := <-f.steps.starts
	prompt := f.steps.stepStarts()[0].Prompt
	f.steps.end(
		id,
		wardenDoneRow(
			`{"status":"done","decisions":[{"offerId":"req_X7V62L","choice":"wait","place":0,"seconds":17,"reason":"busy"}]}`,
		),
	)
	if !strings.Contains(prompt, "Machine: worker source=direct") {
		t.Fatal("sole offered worker missing from pressure preview")
	}
}
