package enginehost

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/store"
)

// No process: model an attach failure with and without a durable exit.
type incidentHost struct {
	hostexec.Host
	recorded bool
}

func (incidentHost) Launch(context.Context, hostexec.Launch) (hostexec.Held, error) {
	return nil, context.DeadlineExceeded
}

func (incidentHost) Reattach(context.Context, string, string) (hostexec.Held, error) {
	return nil, hostexec.ErrGone
}

func (incidentHost) Stop(context.Context, string) error { return nil }

func (h incidentHost) ExitRecord(string) (hostexec.Exit, bool) {
	return hostexec.Exit{Code: store.EnvironmentExit, Reason: hostexec.ReasonExited}, h.recorded
}

func (incidentHost) Git(context.Context, hostexec.GitCall) ([]byte, error) { return []byte{}, nil }
func (incidentHost) Clear(context.Context, string) error                   { return nil }
func (incidentHost) KillLeftovers(string) error                            { return nil }

func TestFleetR8_LossHandoff(t *testing.T) {
	place := lostInstance()
	broker := newLostFleet([]hosts.Class{fleetTestClass()}, place, place)
	control := newRulingControl()
	var wakes []grants.FleetWake
	loss := &MachineLoss{Broker: broker, Managed: &CapacityIncidents{
		Slot: control.head.Slot, Class: place.Class, Control: control,
		Manages: func(name string) bool { return name == place.Machine },
		Wake:    func(_ context.Context, wake grants.FleetWake) { wakes = append(wakes, wake) },
	}}
	run := gateRun{Name: "link", Argv: []string{"/synthetic"}, Dir: t.TempDir(), StateDir: t.TempDir(),
		Lost: loss, Ledger: gateLedger{now: func() time.Time { return control.now }}}
	req := lostRequest(lostRoutes(place.Class))
	run.Host = incidentHost{Host: hostexec.NewLocal()}
	control.failRead = true
	if _, err := runGrantedGate(t.Context(), broker, req, run); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("link error was lost: %v", err)
	}
	control.failRead = false
	run.Host = incidentHost{Host: hostexec.NewLocal(), recorded: true}
	result, err := runGrantedGate(t.Context(), broker, req, run)
	if err != nil || result.Exit != store.EnvironmentExit || result.grant != "grant-2" {
		t.Fatalf("exit was replaced or replayed: %+v %v", result, err)
	}
	// Both legacy chains interpret a bare 75 as an instruction to rerun.
	capture := evidenceCapture{host: run.Host}.end(t.Context(), run.Dir, evidence.Item{}, &result, "")
	check := new(NodeChecks).end(t.Context(), run.Host, "paper", run.Dir, &result, "")
	if capture.NotCaptured == "" || check.NotRun != capture.NotCaptured || capture.Exit != -1 || check.Exit != -1 {
		t.Fatalf("automatic rerun signal escaped: %+v %+v", capture, check)
	}
	if err = loss.MachineGone(t.Context(), place.Machine, "late names-only report"); err != nil {
		t.Fatal(err)
	}
	if len(control.checks) != 3 || len(wakes) != 3 || len(broker.queuedRequests()) != 2 ||
		len(broker.goneMachines())+len(broker.stopsSent())+len(broker.lostReports())+len(control.applied) != 0 {
		t.Fatalf("unexpected loss path: checks=%+v wakes=%v", control.checks, wakes)
	}
	for i, grant := range []string{"grant-1", "grant-2", ""} {
		check := control.checks[i]
		use := check.Incident
		if check.Slot != control.head.Slot || use == nil || use.Target.Name != place.Machine ||
			use.Target.Machine != nil ||
			use.GrantID != grant || !use.EffectUncertain ||
			check.Reason != string(wakes[i].Reasons[0]) {
			t.Fatalf("hint lost or upgraded to identity: %+v", check)
		}
	}
	run.Host = incidentHost{Host: hostexec.NewLocal()}
	req.Kind = grants.KindCapture
	missing, err := readoptGrantedGate(t.Context(), broker, req, run, "old-grant")
	if err != nil || missing.Exit != -1 || missing.capacityHandoff == "" || len(control.checks) != 4 ||
		control.checks[3].Incident.GrantID != "old-grant" || control.checks[3].Incident.Target.Machine != nil {
		t.Fatalf("unresolved restored attempt became replayable: %+v %v", missing, err)
	}
	t.Logf(
		"link failure, exit 75, late disappearance -> reconciliation + Warden %v; no stop, no automatic replay",
		wakes,
	)
}
