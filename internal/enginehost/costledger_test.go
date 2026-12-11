package enginehost

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// costLedgerFake is a GateCostLedger that keeps each process run it is given. err, when not nil, is what each write
// returns. granted holds the start of each live grant the fake reads, by grant id; a grant it does not hold is not live.
type costLedgerFake struct {
	err     error
	runs    []store.ProcessRun
	granted map[string]time.Time
}

// RecordProcessRun implements GateCostLedger for the fake: it keeps run under the next id, or returns err when it is set.
func (f *costLedgerFake) RecordProcessRun(_ context.Context, run store.ProcessRun) (int64, error) {
	f.runs = append(f.runs, run)
	if f.err != nil {
		return 0, f.err
	}
	return int64(len(f.runs)), nil
}

// GrantGranted implements GateCostLedger for the fake: it returns the start granted holds for id, and an error when
// the fake holds no such grant.
func (f *costLedgerFake) GrantGranted(_ context.Context, id string) (time.Time, error) {
	granted, ok := f.granted[id]
	if !ok {
		return time.Time{}, fmt.Errorf("grant %s is not live", id)
	}
	return granted, nil
}

// costedHost is a Host whose gates' exit records carry cost and memoryKills, as a holder in a scope's cgroup records
// them. A test gate runs in no scope, so its own record measures nothing.
type costedHost struct {
	hostexec.Host
	cost        *holder.GateCost
	memoryKills int
}

// Launch launches the gate on the Host it wraps, and returns its holder with the measured exit.
func (h costedHost) Launch(ctx context.Context, cfg hostexec.Launch) (hostexec.Held, error) {
	held, err := h.Host.Launch(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return costedHeld{Held: held, host: h}, nil
}

// costedHeld is a gate's holder, whose exit record is the holder's own with the cost and memory kills of its host.
type costedHeld struct {
	hostexec.Held
	host costedHost
}

// Exit returns the holder's exit record with the host's cost and memory kills.
func (h costedHeld) Exit() (hostexec.Exit, bool) {
	exit, ok := h.Held.Exit()
	if ok {
		exit.Cost = h.host.cost
		exit.MemoryKills = h.host.memoryKills
	}
	return exit, ok
}

// costLedgerHeldGate returns the gate run of a gate on host that waits until its release file exists, then exits 0.
// The file is created once the gate's holder is attached (launched), so the gate cannot end before Launch returns. A
// gate that ends at once can make Launch fail, and its exit is then read from its holder directory, which bypasses
// host.
func costLedgerHeldGate(t *testing.T, host hostexec.Host) gateRun {
	t.Helper()
	release := filepath.Join(t.TempDir(), "release")
	return gateRun{
		Host:     host,
		Argv:     []string{"/bin/sh", "-c", `until [ -e "$RELEASE" ]; do sleep 0.01; done; exit 0`},
		Dir:      t.TempDir(),
		Limit:    time.Hour,
		StateDir: gateShortStateDir(t),
		Environ:  gateEnv("RELEASE=" + release),
		launched: func() {
			if err := os.WriteFile(release, nil, 0o600); err != nil {
				t.Fatalf("release gate: %v", err)
			}
		},
	}
}

// costLedgerRequest returns the grant request of kind for a gate that runs argv in project orrery.
func costLedgerRequest(kind grants.Kind, argv []string) grants.Request {
	req := gateGrantRequest()
	req.Kind = kind
	req.Command = argv
	return req
}

// costLedgerEntry returns the process run of a gate the request req names, with cost, which is nil for a gate that
// measured none, and killed.
func costLedgerEntry(req grants.Request, cost *store.GateCost, killed bool) store.ProcessRun {
	return store.ProcessRun{
		Repository: req.Project, Kind: string(req.Kind), Argv: req.Command, Cost: cost, Killed: &killed,
		Grant: "grant-1",
	}
}

// requireCostLedgerEntry fails unless runs holds exactly one run, and it is want in the fields the cost ledger tests
// check: its kind, project, argv, cost and killed flag. The end time is checked to be set, and not compared, since a
// test reads no clock. The start, the run time, the workspace and the exit are not compared either: the gate's clock is
// the real one, and TestGateLedgerRecordsRunTime checks the run time with an injected clock.
func requireCostLedgerEntry(t *testing.T, runs []store.ProcessRun, want store.ProcessRun) {
	t.Helper()
	if len(runs) != 1 {
		t.Fatalf("ledger entries = %d, want 1", len(runs))
	}
	got := runs[0]
	if got.Ended.IsZero() {
		t.Fatal("ledger entry has no end time")
	}
	got.Started, got.Ended, got.RunUsec, got.Workspace, got.Exit = time.Time{}, time.Time{}, 0, "", nil
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ledger entry = %+v, want %+v", got, want)
	}
}

// costLedgerEndedHolder writes the holder directory of a gate named name under stateDir as a holder that ended with
// exit leaves it.
func costLedgerEndedHolder(t *testing.T, stateDir, name string, exit holder.Exit) {
	t.Helper()
	dir := filepath.Join(stateDir, "holders", name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("create the holder directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "stdout-00000000000000000000"), nil, 0o600); err != nil {
		t.Fatalf("write the spool: %v", err)
	}
	if err := holder.WriteExit(filepath.Join(dir, holder.ExitName), exit); err != nil {
		t.Fatalf("write the exit record: %v", err)
	}
	if _, err := holder.OpenGone(dir, 0); err != nil {
		t.Fatalf("the fixture is not a holder's end: %v", err)
	}
}

// TestCostLedgerRecordedRequestCarriesItsKind checks that the grant request of each kind of gate names that kind: a
// capture, a node check or a step gate.
func TestCostLedgerRecordedRequestCarriesItsKind(t *testing.T) {
	t.Parallel()
	c := evidenceCaptureFor(t, &fakeGatePools{})
	// The pools file declares the default gate pool, which a request with no needs is granted from.
	home := t.TempDir()
	stepGateWriteFile(t, filepath.Join(home, "orrery", "pools.toml"), stepGatePoolsText(gates.DefaultPool))
	environ := []string{"XDG_CONFIG_HOME=" + home}
	n := NewNodeChecks(NodeChecksConfig{StateDir: t.TempDir(), Environ: environ})
	cases := []struct {
		name  string
		want  grants.Kind
		grant func(t *testing.T) (grants.Request, error)
	}{
		{
			name: "capture",
			want: grants.KindCapture,
			grant: func(t *testing.T) (grants.Request, error) {
				t.Helper()
				return c.captureGrantRequest(t.Context(), t.TempDir(), "capture-1", evidenceCaptureItem())
			},
		},
		{
			name: "node check",
			want: grants.KindNodeCheck,
			grant: func(t *testing.T) (grants.Request, error) {
				t.Helper()
				check := store.NodeCheck{ID: "check-1", Argv: []string{"/bin/true"}}
				return n.request(t.Context(), hostexec.NewLocal(), "local", t.TempDir(), check)
			},
		},
		{
			name: "step gate",
			want: grants.KindStepGate,
			grant: func(t *testing.T) (grants.Request, error) {
				t.Helper()
				return stepGrant(t.Context(), "local", hostexec.NewLocal(), t.TempDir(), "unit", []string{"/bin/true"},
					nil, stepGetenv(environ))
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req, err := tc.grant(t)
			if err != nil {
				t.Fatalf("grant request: %v", err)
			}
			if req.Kind != tc.want {
				t.Errorf("request Kind = %q, want %q", req.Kind, tc.want)
			}
		})
	}
}

// TestCostLedgerRecordedGateEndEntersItsRun checks that a gate reattached after its holder ended enters its run in the
// ledger whatever its record measured: killed at its limit, killed by its scope's memory cap, or neither. A record that
// measured no cost enters its run with no cost.
func TestCostLedgerRecordedGateEndEntersItsRun(t *testing.T) {
	t.Parallel()
	argv := []string{"/bin/sh", "-c", "exit 0"}
	cases := []struct {
		name   string
		exit   holder.Exit
		cost   *store.GateCost
		killed bool
	}{
		{
			name: "ended with its cost",
			exit: holder.Exit{Reason: holder.ReasonExited, Code: 0, Cost: gateCostKeptHolderCost()},
			cost: gateCostKeptWant(),
		},
		{
			name: "killed at its limit",
			exit: holder.Exit{
				Reason: holder.ReasonLimit,
				Code:   -1,
				Signal: "killed",
				Cost:   gateCostKeptHolderCost(),
			},
			cost:   gateCostKeptWant(),
			killed: true,
		},
		{
			name: "killed by its scope's memory cap",
			exit: holder.Exit{
				Reason: holder.ReasonExited, Code: -1, Signal: "killed", Cost: gateCostKeptHolderCost(), MemoryKills: 2,
			},
			cost:   gateCostKeptWant(),
			killed: true,
		},
		{
			name: "record without a cost",
			exit: holder.Exit{Reason: holder.ReasonExited, Code: 0},
		},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			stateDir := gateShortStateDir(t)
			name := fmt.Sprintf("cost-ledger-%d", i)
			costLedgerEndedHolder(t, stateDir, name, tc.exit)
			req := costLedgerRequest(grants.KindCapture, argv)
			ledger := &costLedgerFake{}
			run := gateRun{
				Host: gateTestHost(), Argv: argv, Dir: t.TempDir(), Limit: time.Minute, Name: name,
				StateDir: stateDir, Environ: gateEnv(), Ledger: gateLedger{ledger: ledger},
			}
			if _, err := readoptGrantedGate(t.Context(), &fakeGatePools{}, req, run, "grant-1"); err != nil {
				t.Fatalf("readoptGrantedGate: %v", err)
			}
			requireCostLedgerEntry(t, ledger.runs, costLedgerEntry(req, tc.cost, tc.killed))
		})
	}
}

// TestCostLedgerRecordedLiveGateEntersItsRun checks that a gate that ends on its own while it runs enters its run in
// the ledger, with its measured cost when it measured one, killed when its scope's memory cap killed a process, and not
// killed otherwise.
func TestCostLedgerRecordedLiveGateEntersItsRun(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		host   costedHost
		cost   *store.GateCost
		killed bool
	}{
		{name: "ended with its cost", host: costedHost{cost: gateCostKeptHolderCost()}, cost: gateCostKeptWant()},
		{
			name:   "memory cap killed a process",
			host:   costedHost{cost: gateCostKeptHolderCost(), memoryKills: 1},
			cost:   gateCostKeptWant(),
			killed: true,
		},
		{name: "no measured cost", host: costedHost{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			host := tc.host
			host.Host = gateTestHost()
			run := costLedgerHeldGate(t, host)
			req := costLedgerRequest(grants.KindNodeCheck, run.Argv)
			ledger := &costLedgerFake{}
			run.Ledger = gateLedger{ledger: ledger}
			result, err := runGrantedGate(t.Context(), &fakeGatePools{}, req, run)
			if err != nil {
				t.Fatalf("runGrantedGate: %v", err)
			}
			if result.Exit != 0 {
				t.Fatalf("Exit = %d, want the gate's exit 0", result.Exit)
			}
			requireCostLedgerEntry(t, ledger.runs, costLedgerEntry(req, tc.cost, tc.killed))
		})
	}
}

// TestCostLedgerRecordedFailedWriteKeepsOutcome checks that a gate whose run cannot be entered in the ledger still ends
// with its result and no error, and that the failed write is logged.
func TestCostLedgerRecordedFailedWriteKeepsOutcome(t *testing.T) {
	t.Parallel()
	host := costedHost{Host: gateTestHost(), cost: gateCostKeptHolderCost()}
	run := costLedgerHeldGate(t, host)
	req := costLedgerRequest(grants.KindStepGate, run.Argv)
	ledger := &costLedgerFake{err: errors.New("ledger closed")}
	var logs bytes.Buffer
	run.Ledger = gateLedger{ledger: ledger, logger: slog.New(slog.NewTextHandler(&logs, nil))}
	result, err := runGrantedGate(t.Context(), &fakeGatePools{}, req, run)
	if err != nil {
		t.Fatalf("runGrantedGate with a failed ledger write: %v", err)
	}
	requireGateCostKept(t, "gate", result.Cost, gateCostKeptWant())
	if len(ledger.runs) != 1 {
		t.Fatalf("ledger writes = %d, want the one attempt", len(ledger.runs))
	}
	if !strings.Contains(logs.String(), "gate run not recorded") {
		t.Errorf("log = %q, want the failed write logged", logs.String())
	}
}
