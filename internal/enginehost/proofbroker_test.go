package enginehost

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/proof"
)

func newProofBrokerFixture(t *testing.T) *physicalFixture {
	t.Helper()
	st, _ := openStore(t)
	f, _ := proofWithBroker(t, grants.Config{Store: st, Now: commandTestTime})
	return f
}

func proofWithBroker(t *testing.T, cfg grants.Config) (*physicalFixture, *grants.Broker) {
	t.Helper()
	f := newPhysicalFixture(t)
	cfg.Host = "origin"
	cfg.Sample = func(context.Context, string) (grants.HostState, error) {
		return grants.HostState{PressureRead: true, MemTotal: 8 << 30, MemAvailable: 8 << 30, CPUs: 4}, nil
	}
	cfg.AfterFunc = func(time.Duration, func()) func() bool { return func() bool { return true } }
	broker := grants.NewBroker(cfg)
	t.Cleanup(broker.Close)
	ctx := t.Context()
	if err := broker.Restore(ctx); err != nil {
		t.Fatal(err)
	}
	f.executor.Captures.captures.pools = broker
	f.executor.Captures.captures.ledger = cfg.Store
	home := stepGetenv(f.executor.Captures.captures.environ)("XDG_CONFIG_HOME")
	stepGateWriteFile(
		t,
		filepath.Join(home, "orrery", "pools.toml"),
		strings.NewReplacer("test-host", "origin", `"status"`, `"true"`, `"wake"`, `"true"`, `"admit"`, `"true"`).
			Replace(stepGatePoolsText("gate")),
	)
	return f, broker
}

func TestProofBrokerPlacement(t *testing.T) {
	f := newProofBrokerFixture(t)
	ctx := t.Context()
	work := f.work("ordinary")
	result := f.execute(ctx, work)
	if result.err != nil {
		t.Fatal(result.err)
	}
	saved := f.saved[work.Fence]
	if saved.Broker == nil || !saved.authorized() || result.record.Actor != "broker" ||
		result.record.GetObservation().Coverage.Basis != saved.Initial.Capture || f.calls.Load() != 1 {
		t.Fatalf("ordinary broker placement %+v, observation %v", saved, result.record)
	}
	work.Attempt = result.end.Attempt
	saved.Broker.Members[0].Host = "elsewhere"
	if _, err := f.executor.Launch(ctx, f.auth, work); !errors.Is(err, proof.ErrStale) || f.calls.Load() != 1 {
		t.Fatalf("changed placement admitted: %v", err)
	}
}

func TestProofBrokerReclaim(t *testing.T) {
	t.Parallel()
	cores := 2.0
	held := grants.Grant{ID: "grant", Members: []grants.Member{{Host: "origin", Pool: "gate", Name: "worker"}},
		Provenance: &fleetv1.FleetProvenance{Sizing: &fleetv1.FleetDimensions{CpuCores: &cores}}}
	var course gateCourse
	course.run.work.proof = &physicalCheck{saved: ProofPlacement{Broker: brokerCheckpoint(held)}}
	if err := course.acceptReclaimed(held, held.ID); err != nil {
		t.Fatalf("ordinary grant with sizing: %v", err)
	}
	held.Fleet = &grants.Reservation{}
	if !errors.Is(course.acceptReclaimed(held, held.ID), errGateLost) {
		t.Fatal("accepted changed admission authority")
	}
	held.Fleet = nil
	held.Members[0].Host = "elsewhere"
	if !errors.Is(course.acceptReclaimed(held, held.ID), errGateLost) {
		t.Fatal("accepted changed host")
	}
}

func TestProofBrokerRestart(t *testing.T) {
	for _, key := range []string{"INVOCATION_ID", "SYSTEMD_EXEC_PID", "JOURNAL_STREAM", "CHECK_MODE"} {
		t.Run(key, func(t *testing.T) {
			f := newProofBrokerFixture(t)
			ctx := t.Context()
			captures := f.executor.Captures
			captures.captures.environ = withEnv(captures.captures.environ, key, "before")
			if key == "CHECK_MODE" {
				f.spec.Environment = []string{"INVOCATION_ID=explicit"}
			}
			work := f.work("restart")
			attempt, err := f.executor.Launch(ctx, f.auth, work)
			if err != nil {
				t.Fatal(err)
			}
			<-f.executor.active[attempt.Capture].done
			launch := <-f.started
			if !slices.Contains(captures.captures.environ, key+"=before") {
				t.Fatal("modified the shared controller environment")
			}
			if slices.Contains(launch.Env, key+"=before") != (key == "CHECK_MODE") {
				t.Fatalf("unexpected inheritance of %s", key)
			}
			if key == "CHECK_MODE" && !slices.Contains(launch.Env, "INVOCATION_ID=explicit") {
				t.Fatal("lost an explicit proof input")
			}
			// The holder exited while the controller was down. Only the
			// placement and the host's exit and report survive the restart.
			exit := managedExit()
			f.record = &exit
			f.executor = &ProofPhysical{Store: f, Captures: captures}
			captures.captures.environ = withEnv(captures.captures.environ, key, "after")
			work.Attempt = attempt
			result := f.execute(ctx, work)
			if f.calls.Load() != 1 {
				t.Fatal("restart launched another check")
			}
			if key == "CHECK_MODE" {
				if !errors.Is(result.err, errGateLost) || result.record != nil {
					t.Fatalf("changed proof environment accepted: %v", result.err)
				}
				return
			}
			if result.err != nil {
				t.Fatal(result.err)
			}
			if result.record.GetObservation().GetCoverage().GetBasis() != attempt.Capture {
				t.Fatal("missing original observation")
			}
		})
	}
}
