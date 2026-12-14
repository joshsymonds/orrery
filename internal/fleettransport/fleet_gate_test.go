package fleettransport

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"

	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/releasestep"
)

func TestFleetR9_GateEnvironment(t *testing.T) {
	fx := fixtureSource(t, "")
	t.Run("explicit-base-and-declared-report", func(t *testing.T) {
		fx.execution.Source.Gate = &wire.Gate{StepBase: fx.base, Report: "report"}
		ws, _ := fx.transfer(t)
		vars, err := sandboxVariables(map[string]string{"TOOL": "pinned"}, ws.Plan.Manifest)
		if err != nil || vars[gateBase] != fx.base || vars[gateReport] != "/reports/report" ||
			vars["TOOL"] != "pinned" ||
			vars["SSH_AUTH_SOCK"] != "" {
			t.Fatalf("gate environment: %v", err)
		}
		if _, err = sandboxVariables(map[string]string{gateBase: "override"}, ws.Plan.Manifest); err == nil {
			t.Fatal("base override accepted")
		}
		ws.Plan.Manifest.Gate.Report = "undeclared"
		if _, err = sandboxVariables(nil, ws.Plan.Manifest); err == nil {
			t.Fatal("undeclared report accepted")
		}
	})
	t.Run("missing-base-keeps-real-comparison", func(t *testing.T) {
		fx.execution.Source.Gate = &wire.Gate{}
		ws, blobs := fx.transfer(t)
		vars, err := sandboxVariables(nil, ws.Plan.Manifest)
		if _, ok := vars[gateBase]; ok || err != nil {
			t.Fatalf("origin/main became a step start: %v", err)
		}
		installed, err := NewInstaller().Install(t.Context(), ws, blobs)
		sourceOK(t, err)
		if got := sourceGit(t, installed.Tree, "merge-base", "HEAD", "origin/main"); got != fx.base {
			t.Fatalf("comparison = %s", got)
		}
	})
	t.Run("release-postcondition-and-no-op", func(t *testing.T) {
		t.Chdir(fx.repo)
		fx.execution.Source.Gate = &wire.Gate{ReleaseCheck: []string{"test", "-f", "satisfied"}}
		ws, _ := fx.transfer(t)
		m := ws.Plan.Manifest
		m.Argv = []string{"touch", "effect"}
		argv, err := sandboxArgv(m)
		sourceOK(t, err)
		var facts bytes.Buffer
		if code := releasestep.Main(
			t.Context(),
			argv[2:],
			&facts,
			&facts,
		); code != 1 ||
			!strings.Contains(facts.String(), "after run") {
			t.Fatalf("failed postcondition ignored: %d %s", code, &facts)
		}
		sourceOK(t, os.Remove("effect"))
		sourceOK(t, os.WriteFile("satisfied", nil, 0o600))
		facts.Reset()
		if code := releasestep.Main(
			t.Context(),
			argv[2:],
			&facts,
			&facts,
		); code != 0 ||
			!strings.Contains(facts.String(), "run was not run") {
			t.Fatalf("no-op: %d %s", code, &facts)
		}
		if _, err = os.Stat("effect"); !os.IsNotExist(err) {
			t.Fatal("ran despite satisfied postcondition")
		}
	})
}

// The handoff supplies only the existing connection, after the controller
// has persisted its exact intent. All traffic still passes through fd 4.
type gateOwner struct{ run *paperRun }

func (h gateOwner) ConnectOwner(ctx context.Context, connection OwnerConnection) (*os.File, error) {
	if !matchesGrant(connection.Grant, connection.Fence) || connection.Grant.Attempt.RecordId != h.run.key.AttemptID {
		return nil, ErrFrame
	}
	return h.run.session(ctx, connection.Endpoint)
}

type replayLog struct {
	Observer
	text map[wire.Channel]string
}

func (log *replayLog) Progress(_ context.Context, _ *wire.Fence, chunk *wire.Progress) error {
	if int64(len(log.text[chunk.Channel])) != chunk.Offset {
		return ErrFrame
	}
	log.text[chunk.Channel] += string(chunk.Redacted)
	return nil
}

func TestFleetR9_ManagedTransport(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	kit := makePaper(t)
	t.Run("destination-limit", func(t *testing.T) {
		run := kit.start(t)
		timer := gateClock{paperClock: paperClock{run.controllerRig}, limit: make(chan time.Time, 1)}
		runtime, ok := run.destination.Runtime.(*ScopeRuntime)
		if !ok {
			t.Fatal("missing scope runtime")
		}
		runtime.clock = timer
		run.exec.Source.Gate = &wire.Gate{LimitNanos: int64(time.Minute), StepBase: run.base}
		run.exercise(t, "execution", func() { timer.limit <- timer.Now().Add(time.Minute) })
		committed, err := run.controller.ReadResult(t.Context(), run.key)
		run.check(err)
		if !committed.Receipt.TimedOut || committed.Receipt.Result.ExitStatus != nil {
			t.Fatal("lost the scoped limit or fabricated a normal exit")
		}
	})
	run := kit.start(t)
	run.config.LocalSession = nil
	run.config.Owner = gateOwner{run}
	published := 0
	run.config.Publish = func(ctx context.Context, batch fleet.Append, report Report) error {
		if !matchesGrant(run.exec.Grant, report.Fence) || !report.Residue ||
			batch.Records[1].GetResult().GetExitStatus() != 75 {
			return ErrFrame
		}
		published++
		return run.Store.AppendFleetRecords(ctx, batch)
	}
	run.exec.Source.Gate = &wire.Gate{StepBase: run.base, Report: "report"}
	var err error
	run.controller, err = NewExecutor(run.config)
	run.check(err)
	run.exercise(t, "execution", func() { run.check(run.finishCommand(t.Context())) })
	if published != 1 {
		t.Fatalf("settlement proposals = %d", published)
	}
	log := &replayLog{text: make(map[wire.Channel]string)}
	run.check(run.controller.ReplayResult(t.Context(), run.key, log))
	if log.text[wire.Channel_CHANNEL_STDOUT] != "started:[redacted]\nbase="+run.base+"\n" ||
		log.text[wire.Channel_CHANNEL_STDERR] != "end" {
		t.Fatalf("committed streams: %v", log.text)
	}
	t.Log(
		"managed owner handoff: one settlement; replayed hashed, redacted stdout and unterminated stderr from offset zero",
	)
}

type gateClock struct {
	paperClock
	limit chan time.Time
}

func (c gateClock) After(d time.Duration) <-chan time.Time {
	if d == time.Minute {
		return c.limit
	}
	return nil
}
