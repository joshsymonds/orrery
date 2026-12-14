package fleettransport

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
)

// The child acknowledges each signal only *after* writing its output. It
// survives both graces, requiring escalation to the exact reserved scope.
const dumpChild = `#!%s -I
import os, signal
os.write(3,b'{"child-pid":1}\n')
def handle(sig, frame):
    if sig == signal.SIGQUIT:
        os.write(2,b'stack:INK-CANARY\n')
    with open('hold','wb') as ack:
        ack.write(bytes([sig]))
signal.signal(signal.SIGQUIT,handle)
signal.signal(signal.SIGTERM,handle)
os.write(1,b'started:INK-CANARY\n')
while True: signal.pause()
`

type dumpService struct {
	paperServices
	signals chan unix.Signal
}

func (m dumpService) open(ref groupRef) (processGroup, error) {
	g, err := m.paperServices.open(ref)
	if err != nil {
		return g, err
	}
	g.signal = func(sig unix.Signal) error {
		m.mu.Lock()
		defer m.mu.Unlock()
		process := m.groups[ref.Path].cmd.Process
		if err := process.Signal(sig); err != nil {
			return err
		}
		m.signals <- sig
		return nil
	}
	return g, nil
}

type dumpClock struct {
	paperClock
	grace chan time.Time
}

func (c dumpClock) After(d time.Duration) <-chan time.Time {
	if d == holder.DefaultGrace {
		return c.grace
	}
	return nil
}

func TestFleetR9_ScopedDump(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	kit := makePaper(t)
	python, err := exec.LookPath("python3")
	sourceOK(t, err)
	runtimeWrite(t, filepath.Join(kit.tool.LockedSource, "bin/fixture"), fmt.Sprintf(dumpChild, python), 0o755)
	kit.tool.ClosureSHA256, err = MeasureClosure(t.Context(), kit.tool.LockedSource, kit.tool)
	sourceOK(t, err)
	t.Run("permitted", func(t *testing.T) { exerciseDump(t, kit, true) })
	t.Run("forbidden", func(t *testing.T) {
		declaration := filepath.Join(kit.repo, fleet.DeclarationPath)
		denied := strings.NewReplacer(`,"core.dump"`, ``, `dump="return"`, `dump="deny"`).
			Replace(string(routeFile(t, declaration)))
		runtimeWrite(t, declaration, denied, 0o600)
		sourceGit(t, kit.repo, "commit", "-m", "forbid dump", "--", fleet.DeclarationPath)
		kit.installed = sourceGit(t, kit.repo, "rev-parse", "HEAD")
		sourceGit(t, kit.repo, "update-ref", fleet.InstalledRef, kit.installed)
		kit.execution.Binding.Selection.InstalledCommit = kit.installed
		exerciseDump(t, kit, false)
	})
}

func exerciseDump(t *testing.T, kit paperKit, allow bool) {
	t.Helper()
	ctx := t.Context()
	p := kit.start(t)
	if !allow {
		p.access.Candidate.Outputs = nil
	}
	control := dumpService{p.manager, make(chan unix.Signal, 2)}
	clock := dumpClock{paperClock{p.controllerRig}, make(chan time.Time, 2)}
	runner := NewRuntime(Hooks{Clock: clock})
	runner.manager = control
	p.destination.Runtime = runner
	startOwner(t, p, false)
	live := disconnectOwner(t, p)
	unrelated := exec.CommandContext(ctx, "sh", "-c", "read -r value && test \"$value\" = alive")
	input, err := unrelated.StdinPipe()
	p.check(err)
	p.check(unrelated.Start())
	defer input.Close()
	stale := live.Scope
	stale.Incarnation = "replacement"
	if runner.stopOwned(ctx, stale, true) == nil {
		t.Fatal("signaled unowned incarnation")
	}
	hold, err := os.OpenFile(filepath.Join(live.Root, checkout, "hold"), os.O_RDWR, 0)
	p.check(err)
	defer hold.Close()
	stopped := make(chan outcome, 1)
	go func() { r, err := p.controller.Cancel(ctx, p.key); stopped <- outcome{r, err} }()
	want := []unix.Signal{unix.SIGTERM}
	if allow {
		want = slices.Insert(want, 0, unix.SIGQUIT)
	}
	for _, sig := range want {
		select {
		case early := <-stopped:
			t.Fatalf("no grace for %s: %+v", sig, early)
		case got := <-control.signals:
			if got != sig {
				t.Fatalf("got %s want %s", got, sig)
			}
		}
		var ack [1]byte
		_, err = io.ReadFull(hold, ack[:])
		p.check(err)
		if unix.Signal(ack[0]) != sig {
			t.Fatal("wrong child signal")
		}
		clock.grace <- clock.Now()
	}
	result := <-stopped
	p.check(result.err)
	_, err = io.WriteString(input, "alive\n")
	p.check(errors.Join(err, unrelated.Wait()))
	commit, err := p.controller.ReadResult(ctx, p.key)
	p.check(err)
	after := p.loadOwner()
	if !after.Status.CancelRequested || !sameScope(live.Scope, after.Scope) ||
		!proto.Equal(commit.Receipt, after.Receipt) ||
		result.report.Cleanup == nil ||
		commit.Receipt.Stderr.SizeBytes != 0 ||
		commit.Receipt.Result.Outcome != fv.FleetOutcome_FLEET_OUTCOME_INTERRUPTED {
		t.Fatal("missing cancel, failed sealing or dump escaped in stderr")
	}
	artifacts := commit.Receipt.Artifacts
	if !allow {
		if len(artifacts) != 0 || len(commit.Result.Evidence) != 0 {
			t.Fatal("forbidden dump returned")
		}
		t.Log(
			"forbidden dump withheld: no QUIT, no artifact or evidence; TERM then scoped kill, unrelated process survived",
		)
		return
	}
	if len(artifacts) != 1 || !artifacts[0].Output.Dump || artifacts[0].Output.Path != "core.dump" {
		t.Fatal("missing dump")
	}
	ref := artifacts[0].Evidence
	reader, err := p.controller.OpenResult(ctx, p.key, ref.ArtifactId)
	p.check(err)
	data, err := io.ReadAll(reader)
	p.check(errors.Join(err, reader.Close()))
	if string(data) != "stack:[redacted]\n" || ref.Sha256 != fixtureHash(string(data)) ||
		!hasJournalEvidence(commit.Result.Evidence, ref) {
		t.Fatal("unsealed or unredacted stack")
	}
	t.Logf(
		"permitted dump returned before scoped TERM and kill: verified QUIT, sealed redacted evidence %s, stale incarnation refused, unrelated process survived",
		ref.Sha256,
	)
}
