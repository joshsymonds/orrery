package integration_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/store/pgtest"
)

// working starts a session whose turn stays open until its directory holds fakeclaude.release, on host or, when that is
// empty, on the controller's.
func (f *probeFleet) working(t *testing.T, name, host string) (id, dir string) {
	t.Helper()
	dir = f.sessionDir(t, name)
	args := []string{"session", "start"}
	if host != "" {
		args = append(args, "--host", host)
	}
	out := f.orrery(t, append(args, dir, "TRICKLEHELD")...)
	wantExit(t, out, 0)
	id = strings.TrimSpace(out.stdout)
	f.waitForBlock(t, id, "fake trickle 1.59")
	return id, dir
}

// finishedOnce checks the stored conversation and the provider's own log, neither of which the probe wrote.
func (f *probeFleet) finishedOnce(t *testing.T, id, dir string) {
	t.Helper()
	f.waitForHistory(t, id, turnDone)
	h := f.historyOf(t, id)
	last := assistantTexts(t, h, "fake trickle 1.60")
	if len(last) != 1 || completedTurns(h) != 1 || promptsWritten(t, dir, "TRICKLEHELD") != 1 {
		t.Fatalf(
			"%s: want its original result once, got %q in %d turns",
			id,
			last,
			completedTurns(h),
		)
	}
}

type runReceipt struct {
	Execution string `json:"execution"`
	Phase     string `json:"phase"`
	Output    string `json:"output"`
}

func (f *probeFleet) remoteCommand(t *testing.T, id string, args ...string) runReceipt {
	t.Helper()
	// Transfer the disposable project, including its configured environment.
	out := runCommandIn(t, f.repo, "orrery", "", f.env, append([]string{"run", "--id", id}, args...)...)
	wantExit(t, out, 0)
	var r runReceipt
	if err := json.Unmarshal([]byte(out.stdout), &r); err != nil {
		t.Fatalf("receipt %s: %v", out.stdout, err)
	}
	return r
}

// soon is a deadline by which a look that cannot succeed gives up.
func soon() string {
	return fmt.Sprintf("--deadline=%d", time.Now().Add(3*time.Second).Unix())
}

// The controller and its node are replaced by another package while two sessions, one of them on the other host, a
// remote command, a Director and an open Release are outstanding, and a third session completes with no controller there
// to see it. Everything keeps its identity, and each original result arrives once.
func TestProbeSessionContinuity(t *testing.T) {
	f := newProbeFleet(t)
	f.startController(t, priorBuild)
	f.startCanary(t, priorBuild)
	f.passes(t, "baseline")
	f.replaceCanary(t, shippedBuild)
	f.passes(t, "canary")

	f.repair(t)
	f.accept(t)
	director := f.ship(t)
	local, localDir := f.working(t, "local", "")
	placed, placedDir := f.working(t, "placed", probeCanary)
	concurrent, concurrentDir := f.working(t, "concurrent", "")
	held, count := f.gate(t, "held"), filepath.Join(f.root, "count")
	command := f.remoteCommand(t, "outstanding", "--host", probeCanary, "--async", "--",
		"sh", "-c", `echo ran >>"$1"; read line <"$2"; echo "$line"`, "sh", count, held)
	started := reached(t, held)

	snapshot := f.passes(t, "snapshot")
	if got := snapshot.claim(
		t,
		"commands",
	).Outstanding; !slices.Equal(
		got,
		[]string{command.Execution},
	) {
		t.Fatalf("outstanding commands %v, want %s", got, command.Execution)
	}

	f.stopController(t)
	stepReadoptTouch(t, filepath.Join(concurrentDir, "fakeclaude.release"))
	waitForOutput(
		t,
		filepath.Join(filepath.Dir(f.dbPath), "holders", concurrent),
		`"type":"result"`,
	)
	// Nothing answers here. That establishes neither health nor a loss, so it can support no restoration.
	outage := f.probe(t, "controller", "--attempt", "outage", soon())
	if outage.Verdict != "unknown" {
		t.Fatalf("an unreachable controller is unknown: %+v", outage)
	}
	f.startController(t, shippedBuild)
	f.finishedOnce(t, concurrent, concurrentDir)

	replaced := f.passes(t, "controller", "--attempt", "replaced")
	sessions := replaced.claim(t, "sessions")
	if !slices.Equal(sessions.Completed, []string{concurrent}) || len(sessions.Outstanding) != 3 ||
		!slices.Contains(
			sessions.Outstanding,
			local,
		) || !slices.Contains(sessions.Outstanding, placed) ||
		!slices.Contains(sessions.Outstanding, director.Session) {
		t.Fatalf("want one completion and three sessions at work: %+v", sessions)
	}
	if early := f.probe(t, "results", "--attempt", "early", soon()); early.Verdict != "unknown" {
		t.Fatalf("work that still runs has no result yet: %+v", early)
	}

	stepReadoptTouch(t, filepath.Join(localDir, "fakeclaude.release"))
	stepReadoptTouch(t, filepath.Join(placedDir, "fakeclaude.release"))
	answer(t, started, "original")
	director.act(t, "fulfilled", "fulfill", fields{
		"releases": []string{
			"fixed",
		},
		"explanation":  "Installed",
		"observations": []string{"green"},
	})
	director.finish(t, "done", "Delivered")
	results := f.passes(t, "results", "--attempt", "late")
	if got := results.claim(t, "sessions"); len(got.Completed) != 4 || len(got.Outstanding) != 0 {
		t.Fatalf("want every original result: %+v", got)
	}
	f.finishedOnce(t, local, localDir)
	f.finishedOnce(t, placed, placedDir)
	again := f.remoteCommand(t, "outstanding", "--await")
	if again.Execution != command.Execution || again.Output != "original\n" ||
		f.lines(t, "count") != 1 {
		t.Fatalf("want the original execution once: %+v", again)
	}
	if d := f.design(t, "list"); d.Delivered == nil || installs(d) != 1 {
		t.Fatalf("want the open Release fulfilled with its one receipt: %v", d.Releases)
	}
	f.repeatedResult(t, local)
	f.changedIdentity(t)
	f.stopController(t)
}

// repeatedResult is the control for "once". It stores the end of the original turn a second time.
func (f *probeFleet) repeatedResult(t *testing.T, id string) {
	t.Helper()
	db := pgtest.Admin(t, f.dbPath)
	defer db.Close()
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		"SELECT orrery_internal.begin_write()",
		`INSERT INTO events (session_id, kind, at, payload, answered) SELECT session_id, kind, at, payload, answered
		 FROM events WHERE kind = 'engine_turn_ended' AND session_id = '` + id + "'",
		"SELECT orrery_internal.finish_write()",
	} {
		if _, err = tx.ExecContext(t.Context(), query); err != nil {
			t.Fatal(err)
		}
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	report := f.probe(t, "results", "--attempt", "repeated")
	if lost := report.claim(t, "sessions").Lost; report.Verdict != "fail" || len(lost) != 1 ||
		!strings.Contains(lost[0], "more than once") {
		t.Fatalf("a repeated result passed: %+v", report)
	}
}

// changedIdentity is the control for the store and the Release. It takes a copy of the evidence in which the snapshot
// saw another database and another receipt for the same write, and asks whether the running controller continues it.
func (f *probeFleet) changedIdentity(t *testing.T) {
	t.Helper()
	data, err := os.ReadFile(f.record)
	if err != nil {
		t.Fatal(err)
	}
	receipt := f.design(t, "list").Releases[0].Attempts[0].OperationId
	system := storeSystem(t, f.dbPath)
	changed := strings.NewReplacer(`"`+receipt+`"`, `"another-receipt"`, `"`+system+`"`, `"another-system"`).
		Replace(string(data))
	original := f.record
	f.record += ".changed"
	defer func() { f.record = original }()
	writeFile(t, f.record, changed, 0o600)
	report := f.probe(t, "controller", "--attempt", "changed")
	if releases := report.claim(t, "releases"); report.Verdict != "fail" ||
		!strings.Contains(report.claim(t, "store").Detail, "another store") ||
		!strings.Contains(
			releases.Detail,
			"changed or is gone",
		) || !strings.Contains(releases.Detail, "again") {
		t.Fatalf("another store or receipt passed: %+v", report)
	}
}

func storeSystem(t *testing.T, path string) string {
	t.Helper()
	db := pgtest.Admin(t, path)
	defer db.Close()
	var id string
	if err := db.QueryRowContext(t.Context(), "SELECT system_identifier::text FROM pg_control_system()").
		Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func (f *probeFleet) killHolder(t *testing.T, id string) {
	t.Helper()
	pid := holderPID(t, filepath.Join(filepath.Dir(f.dbPath), "holders", id))
	if err := unix.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitProcessExited(t, pid)
}

// The holder of a working session dies while the controller is replaced. The new controller runs fresh remote commands
// and even resumes the session, whose state then reads as if nothing had happened. The original work is lost all the same,
// and restoring the earlier controller does not bring it back.
func TestProbeLostHolder(t *testing.T) {
	f := newProbeFleet(t)
	f.startController(t, priorBuild)
	f.startCanary(t, priorBuild)
	f.settles(t, f.request("baseline", "canary-1", probeCanary, shippedBuild), "passed")
	f.replaceCanary(t, shippedBuild)
	f.settles(t, f.request("health", "canary-1", probeCanary, shippedBuild), "passed")
	// Work that is lost between an activation and its resumption is a loss too. A fresh snapshot does not hide it.
	early, _ := f.working(t, "early", "")
	resumed := f.following("controller-0", "canary-1")
	f.settles(t, resumed, "passed")
	f.killHolder(t, early)
	f.settles(t, resumed.window(1), "failed", "sessions", early)

	id, dir := f.working(t, "local", "")
	kept, _ := f.working(t, "kept", "")
	f.settles(t, f.following("controller-1", "canary-1"), "passed")

	f.stopController(t)
	f.killHolder(t, id)
	f.startController(t, shippedBuild)

	fresh := f.remoteCommand(t, "fresh", "--host", probeCanary, "--await", "--", "echo", "fresh")
	if fresh.Phase != "passed" || fresh.Output != "fresh\n" {
		t.Fatalf("the control needs a working remote command: %+v", fresh)
	}
	f.waitForHistory(
		t,
		id,
		func(h store.EngineHistory) bool { return hasEvent(h, "engine_prompt", "Resume working.") },
	)
	health := f.request("health", "controller-1", testHost, shippedBuild)
	lost := f.settles(t, health, "failed", "sessions", id, "lost")
	if again := f.answers(t, health, "failed"); again != lost {
		t.Fatalf("a known loss must keep its original observation: %+v, then %+v", lost, again)
	}
	verified := f.settles(t, health.window(1), "failed", "sessions", id)
	if verified.Observed <= lost.Observed {
		t.Fatalf(
			"a new window was answered with the old observation: %+v, then %+v",
			lost,
			verified,
		)
	}
	for _, attempt := range []string{"first", "first", "second"} {
		report := f.probe(t, "controller", "--attempt", attempt)
		sessions := report.claim(t, "sessions")
		if report.Verdict != "fail" || len(sessions.Lost) != 1 ||
			!strings.Contains(sessions.Lost[0], id) ||
			!slices.Equal(sessions.Outstanding, []string{kept}) {
			t.Fatalf("a lost session passed: %+v", report)
		}
	}
	if out := f.command(t, "results"); out.Run() == nil || out.ProcessState.ExitCode() != 2 {
		t.Fatalf("results follow a failed controller phase: %d", out.ProcessState.ExitCode())
	}
	t.Logf("%s in %s reads %s", id, dir, f.historyOf(t, id).State)
	f.stopController(t)
	f.startController(t, priorBuild)
	f.settles(t, f.request("restored", "controller-1", testHost, priorBuild), "failed",
		"restored identity passed", "sessions failed after the switch and now failed", id)
	f.stopController(t)
}

// probeReleaseLosses runs the probe's release_losses on two views of one Design, as the snapshot and the later look
// recorded them, and returns what it reports. The probe is a script without an extension, so it is loaded from its path.
func probeReleaseLosses(t *testing.T, old, now map[string]any) []string {
	t.Helper()
	path, err := filepath.Abs(probePath)
	if err != nil {
		t.Fatal(err)
	}
	before, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	after, err := json.Marshal(now)
	if err != nil {
		t.Fatal(err)
	}
	const load = `
import importlib.machinery, importlib.util, json, sys
sys.dont_write_bytecode = True
loader = importlib.machinery.SourceFileLoader("orrery_probe", sys.argv[1])
spec = importlib.util.spec_from_loader("orrery_probe", loader)
probe = importlib.util.module_from_spec(spec)
loader.exec_module(probe)
print(json.dumps(list(probe.release_losses(json.loads(sys.argv[2]), json.loads(sys.argv[3])))))
`
	out, err := exec.Command("python3", "-I", "-c", load, path, string(before), string(after)).
		Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			t.Fatalf("release_losses: %v: %s", err, exit.Stderr)
		}
		t.Fatal(err)
	}
	var lost []string
	if err := json.Unmarshal(out, &lost); err != nil {
		t.Fatalf("release_losses answered %q: %v", out, err)
	}
	return lost
}

// probeDesign is the view of one Design that the probe keeps: its version and its Releases.
func probeDesign(version int, releases ...map[string]any) map[string]any {
	if releases == nil {
		releases = []map[string]any{}
	}
	return map[string]any{"version": version, "releases": releases}
}

// probeRelease is one Release of that view. Its effects are the receipts that it recorded.
func probeRelease(
	candidate, batch string,
	released bool,
	effects ...map[string]any,
) map[string]any {
	if effects == nil {
		effects = []map[string]any{}
	}
	return map[string]any{
		"candidate": candidate,
		"batch":     batch,
		"released":  released,
		"effects":   effects,
	}
}

// probeEffect is one receipt of a Release: the write of one destination under one operation.
func probeEffect(operation, destination, digest string) map[string]any {
	return map[string]any{"operationId": operation, "destination": destination, "digest": digest,
		"confirmed": true, "changed": true, "rollback": false}
}

// A Release that is withdrawn after the snapshot is not a loss when it never wrote anything: the engine withdraws those in
// normal work. A Release with a receipt that goes is still a loss, as is a receipt that changes.
func TestProbeWithdrawnReleaseIsNotLoss(t *testing.T) {
	idle := probeDesign(3, probeRelease("c1", "b1", false))
	if lost := probeReleaseLosses(t, idle, probeDesign(3)); len(lost) != 0 {
		t.Fatalf("a Release that wrote nothing and was withdrawn is lost: %q", lost)
	}
	written := probeDesign(
		3,
		probeRelease("c2", "b2", true, probeEffect("op2", "git-ref:main", "S")),
	)
	for _, batch := range []string{"b2", "reassigned"} {
		reopened := probeDesign(4, probeRelease("c2", batch, false, probeEffect("op2", "git-ref:main", "S")))
		if lost := probeReleaseLosses(t, written, reopened); len(lost) > 0 {
			t.Errorf("reopening with identical receipts: %v", lost)
		}
	}
	lost := probeReleaseLosses(t, written, probeDesign(3))
	if len(lost) != 1 || !strings.Contains(lost[0], "c2 is gone") {
		t.Fatalf("a withdrawn Release with a receipt is not reported: %q", lost)
	}
}

// One transition with two changes writes two receipts under one operation. Each must match its own receipt, so an
// unchanged view has no loss, while a changed or missing one is still reported.
func TestProbeMultiEffectReceiptsKeepTheirIdentity(t *testing.T) {
	effects := []map[string]any{
		probeEffect("op1", "git-ref:main", "S"),
		probeEffect("op1", "git-ref:v1", "S"),
	}
	old := probeDesign(1, probeRelease("c1", "b1", true, effects...))
	if lost := probeReleaseLosses(
		t,
		old,
		probeDesign(1, probeRelease("c1", "b1", true, effects...)),
	); len(
		lost,
	) != 0 {
		t.Fatalf("an unchanged two-change receipt is lost: %q", lost)
	}
	changed := []map[string]any{
		probeEffect("op1", "git-ref:main", "S"),
		probeEffect("op1", "git-ref:v1", "other"),
	}
	if lost := probeReleaseLosses(
		t,
		old,
		probeDesign(1, probeRelease("c1", "b1", true, changed...)),
	); len(
		lost,
	) != 1 ||
		!strings.Contains(lost[0], "receipt op1 of Release c1 changed") {
		t.Fatalf("a changed second receipt is not reported: %q", lost)
	}
	missing := []map[string]any{probeEffect("op1", "git-ref:main", "S")}
	if lost := probeReleaseLosses(
		t,
		old,
		probeDesign(1, probeRelease("c1", "b1", true, missing...)),
	); len(
		lost,
	) != 1 ||
		!strings.Contains(lost[0], "receipt op1 of Release c1 changed or is gone") {
		t.Fatalf("a missing second receipt is not reported: %q", lost)
	}
}
