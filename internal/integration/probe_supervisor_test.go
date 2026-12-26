package integration_test

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// probed is what a request and its verdict have in common.
type probed struct {
	Phase     string `json:"phase"`
	Operation string `json:"operation"`
	Host      string `json:"host"`
	Package   string `json:"package"`
	Revision  string `json:"revision"`
	Deadline  int64  `json:"deadline"`
}

// predecessor is what the supervisor of a later host knows of the switch before its own.
type predecessor struct {
	Host      string `json:"host"`
	Operation string `json:"operation"`
	Outcome   string `json:"outcome"`
	Settled   int64  `json:"settled"`
	Seen      int64  `json:"seen"`
}

// supervisorRequest is what the fleet's supervisor writes to the one command that a host has configured.
type supervisorRequest struct {
	probed

	Rollout string        `json:"rollout"`
	Since   int64         `json:"since"`
	After   []predecessor `json:"after"`
}

type supervisorVerdict struct {
	probed

	Outcome  string `json:"outcome"`
	Detail   string `json:"detail"`
	Observed int64  `json:"observed"`
}

// request asks about the package of build on a host. A phase keeps its window however often it is asked.
func (f *probeFleet) request(phase, operation, host, build string) supervisorRequest {
	now := time.Now()
	return supervisorRequest{
		probed: probed{
			Phase: phase, Operation: operation, Host: host, Package: f.packages[build], Revision: build,
			Deadline: now.Add(2 * time.Minute).UnixMilli(),
		},
		Rollout: "rollout-1", Since: now.UnixMilli(), After: []predecessor{},
	}
}

// following asks for the controller's baseline after a healthy operation of the canary.
func (f *probeFleet) following(operation, canary string) supervisorRequest {
	q := f.request("baseline", operation, testHost, shippedBuild)
	q.After = []predecessor{{
		Host: probeCanary, Operation: canary, Outcome: "healthy", Settled: q.Since, Seen: q.Since,
	}}
	return q
}

// supervisorCommand is the command each host has configured. The canary's reaches the controller's host over a stand-in
// for ssh, which passes standard input and one command string. Nothing is kept on the canary.
func (f *probeFleet) supervisorCommand(t *testing.T, host string) *exec.Cmd {
	t.Helper()
	cmd := f.command(t, "supervise")
	if host == probeCanary {
		remote := exec.CommandContext(
			t.Context(), f.shell, "-c", `shift; cd / && exec sh -c "$*"`, "ssh", testHost, strings.Join(cmd.Args, " "),
		)
		remote.Env = cmd.Env
		return remote
	}
	return cmd
}

// ask is one call of a supervisor. It takes a verdict only from exit 0, for this request and observed in its window.
func (f *probeFleet) ask(t *testing.T, q supervisorRequest, env ...string) (v supervisorVerdict, missing string) {
	t.Helper()
	input, err := json.Marshal(q)
	if err != nil {
		t.Fatal(err)
	}
	cmd := f.supervisorCommand(t, q.Host)
	cmd.Env = append(slices.Clone(cmd.Env), env...)
	cmd.Stdin = strings.NewReader(string(input))
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, _ := cmd.Output()
	if code := cmd.ProcessState.ExitCode(); code != 0 {
		if len(out) != 0 {
			t.Fatalf("a refusal printed a verdict: %s", out)
		}
		return v, fmt.Sprintf("exit %d: %s", code, stderr.String())
	}
	if err = json.Unmarshal(out, &v); err != nil {
		return v, fmt.Sprintf("%v: %s", err, out)
	}
	if v.probed != q.probed || v.Observed < q.Since || v.Observed > q.Deadline {
		return v, fmt.Sprintf("another request's verdict: %s", out)
	}
	return v, ""
}

// missing checks that a request gets no verdict, for the reason given.
func (f *probeFleet) missing(t *testing.T, q supervisorRequest, why string, env ...string) {
	t.Helper()
	if v, missing := f.ask(t, q, env...); !strings.Contains(missing, "exit 2") || !strings.Contains(missing, why) {
		t.Fatalf("want no verdict because %q, got %+v %q", why, v, missing)
	}
}

// answers checks one call's outcome and what its detail says.
func (f *probeFleet) answers(t *testing.T, q supervisorRequest, outcome string, say ...string) supervisorVerdict {
	t.Helper()
	v, missing := f.ask(t, q)
	if missing != "" || v.Outcome != outcome {
		t.Fatalf("%s of %s: want %s, got %+v %s", q.Phase, q.Operation, outcome, v, missing)
	}
	for _, text := range say {
		if !strings.Contains(v.Detail, text) {
			t.Fatalf("%s of %s should say %q: %s", q.Phase, q.Operation, text, v.Detail)
		}
	}
	return v
}

// settles asks as a supervisor does: again while the answer is unknown, until the original deadline.
func (f *probeFleet) settles(t *testing.T, q supervisorRequest, outcome string, say ...string) supervisorVerdict {
	t.Helper()
	waitUntil(t, func() bool {
		v, missing := f.ask(t, q)
		if missing != "" {
			t.Fatalf("%s of %s: %s", q.Phase, q.Operation, missing)
		}
		return v.Outcome != "unknown" || time.Now().UnixMilli() >= q.Deadline
	})
	return f.answers(t, q, outcome, say...)
}

// breakRemote makes the disposable remote command fail on the canary until the returned function mends it.
func (f *probeFleet) breakRemote(t *testing.T) (mend func()) {
	t.Helper()
	tool := filepath.Join(f.root, "destination", "bin", "sha256sum")
	writeFile(t, tool, "#!"+f.shell+"\nexit 9\n", 0o700)
	return func() {
		t.Helper()
		if err := os.Remove(tool); err != nil {
			t.Fatal(err)
		}
	}
}

func (f *probeFleet) signalCanary(t *testing.T, signal syscall.Signal) {
	t.Helper()
	if err := f.remote.cmd.Process.Signal(signal); err != nil {
		t.Fatal(err)
	}
}

// Two host operations of one rollout are supervised through one configured command each. The supervisor knows only the
// fleet's contract. Every call is a process of its own, so each repeated call is also a restart.
func TestProbeSupervised(t *testing.T) {
	f := newProbeFleet(t)
	f.record = filepath.Join(f.root, "records")
	if err := os.Mkdir(f.record, 0o700); err != nil {
		t.Fatal(err)
	}
	f.startController(t, priorBuild)
	f.startCanary(t, priorBuild)

	// What a request may not do: name what the plan does not, skip its baseline, move its deadline or come from a session.
	base := f.request("baseline", "canary-1", probeCanary, shippedBuild)
	for why, change := range map[string]func(*supervisorRequest){
		"is not the plan's":        func(q *supervisorRequest) { q.Package = f.packages[priorBuild] },
		"revision":                 func(q *supervisorRequest) { q.Revision = priorBuild },
		"neither the canary":       func(q *supervisorRequest) { q.Host = "elsewhere" },
		"needs a baseline":         func(q *supervisorRequest) { q.Phase = "health" },
		"before anything was seen": func(q *supervisorRequest) { q.Operation, q.Since, q.Deadline = "expired", 1, 2 },
	} {
		q := base
		change(&q)
		f.missing(t, q, why)
	}
	first := f.settles(t, base, "passed")
	if again := f.answers(t, base, "passed"); again != first {
		t.Fatalf("a repeated request must return the original observation: %+v, then %+v", first, again)
	}
	f.withPlan(t, "session", nil, func() { f.missing(t, base, "as the owner", "ORRERY_SESSION=example") })
	// A wrong package is known before a read that never returns, and is reported while the supervisor still listens.
	hanging := []string{f.shell, "-c", `case $0 in *MainPID*) exec sleep 300 ;; *) exec sh -c "$0" ;; esac`}
	f.withPlan(t, "hanging", fields{"revision": nextBuild, "shell": hanging}, func() {
		q := base
		q.Revision, q.Deadline = nextBuild, time.Now().Add(20*time.Second).UnixMilli()
		f.answers(t, q, "failed", "records revision "+shippedBuild)
		if time.Now().UnixMilli() >= q.Deadline {
			t.Fatal("a known failure was reported after the deadline")
		}
	})
	later := base
	later.Deadline += 60_000
	f.missing(t, later, "another request")
	f.missing(t, f.following("controller-1", "canary-1"), "needs a canary that passed")

	// The switched canary fails. The other host's operation hears of it as a failure, whatever
	// it was told.
	f.replaceCanary(t, shippedBuild)
	mend := f.breakRemote(t)
	broken := f.request("health", "canary-1", probeCanary, shippedBuild)
	failed := f.settles(t, broken, "failed", "remote command "+probeCanary)
	f.answers(t, f.following("controller-1", "canary-1"), "failed",
		"canary-1", fmt.Sprint(failed.Observed), "remote command "+probeCanary)
	mend()
	// To verify again is another window. The old failure does not answer it, and it does not change the old answer.
	f.settles(t, f.request("health", "canary-1", probeCanary, shippedBuild), "passed")
	if again := f.answers(t, broken, "failed"); again != failed {
		t.Fatalf("the first window's answer changed: %+v, then %+v", failed, again)
	}

	// Restored is about the software from before the switch, and passes only when what failed after it works again.
	f.missing(t, f.request("restored", "canary-1", probeCanary, shippedBuild), "ran before")
	f.settles(t, f.request("restored", "canary-1", probeCanary, priorBuild), "failed", "restored identity failed")
	f.replaceCanary(t, priorBuild)
	f.settles(t, f.request("baseline", "canary-2", probeCanary, shippedBuild), "passed")
	f.replaceCanary(t, shippedBuild)
	mend = f.breakRemote(t)
	f.settles(t, f.request("health", "canary-2", probeCanary, shippedBuild), "failed")
	mend()
	f.replaceCanary(t, priorBuild)
	f.settles(t, f.request("restored", "canary-2", probeCanary, priorBuild), "passed",
		"restored identity passed", "remote command "+probeCanary+" failed after the switch and now passed")

	// A canary that does not answer is unknown, for good once the deadline passed.
	f.signalCanary(t, syscall.SIGSTOP)
	silent := f.request("baseline", "canary-3", probeCanary, shippedBuild)
	silent.Deadline = silent.Since + 5_000
	f.answers(t, silent, "unknown", "remote command "+probeCanary)
	waitUntil(t, func() bool { return time.Now().UnixMilli() > silent.Deadline })
	last := f.answers(t, silent, "unknown")
	// Within the deadline the next call finds the command that the earlier one sent.
	waiting := f.request("baseline", "canary-4", probeCanary, shippedBuild)
	f.answers(t, waiting, "unknown", "remote command "+probeCanary)
	f.answers(t, waiting, "unknown", "remote command "+probeCanary)
	f.signalCanary(t, syscall.SIGCONT)
	if again := f.answers(t, silent, "unknown"); again != last {
		t.Fatalf("an expired request looked again: %+v, then %+v", last, again)
	}
	f.settles(t, waiting, "passed")
	if n := f.sent(t, "baseline", "canary-4"); n != 1 {
		t.Fatalf("want one command across restarts, sent %d", n)
	}
	f.replaceCanary(t, shippedBuild)
	f.settles(t, f.request("health", "canary-4", probeCanary, shippedBuild), "passed")
	check := f.command(t, "canary", "--check")
	if out, err := check.CombinedOutput(); err != nil || string(out) != "verdict pass\n" {
		t.Fatalf("Shipping reads the supervised verdict: %v: %s", err, out)
	}

	// The controller's operation has another identity. It takes the canary's evidence from this rollout's record alone.
	id, dir := f.working(t, "local", "")
	before := f.following("controller-2", "canary-4")
	for why, change := range map[string]func(*supervisorRequest){
		"after must name":              func(q *supervisorRequest) { q.After = nil },
		"none for operation canary-2":  func(q *supervisorRequest) { q.After[0].Operation = "canary-2" },
		"none for operation canary-4":  func(q *supervisorRequest) { q.Rollout = "rollout-2" },
		"is unknown to its supervisor": func(q *supervisorRequest) { q.After[0].Outcome = "unknown" },
	} {
		q := f.following("controller-2", "canary-4")
		change(&q)
		f.missing(t, q, why)
	}
	f.withPlan(t, "unrelated", nil, func() { f.missing(t, before, "needs a canary that passed") })
	f.withPlan(t, "records", fields{"revision": nextBuild}, func() {
		f.record = filepath.Join(f.root, "records")
		f.missing(t, before, "needs a canary that passed")
	})
	kept := f.settles(t, before, "passed")
	f.stopController(t)
	health := f.request("health", "controller-2", testHost, shippedBuild)
	// The orrery command waits for a controller that is down. A look that waited for each receipt would miss its return.
	f.answers(t, health, "unknown", "the controller does not answer")
	if took := time.Now().UnixMilli() - health.Since; took > 10_000 {
		t.Fatalf("a look at a stopped controller took %d ms", took)
	}
	f.missing(t, f.request("health", "controller-2", testHost, shippedBuild), "another request")
	f.startController(t, shippedBuild)
	healthy := f.settles(t, health, "passed", "outstanding", id)
	// The reply was lost and the supervisor restarted. The snapshot is still the one from before the switch.
	if again := f.answers(t, health, "passed"); again != healthy {
		t.Fatalf("a repeated request must return the original observation: %+v, then %+v", healthy, again)
	}
	if again := f.answers(t, before, "passed"); again != kept {
		t.Fatalf("the snapshot was taken again after the switch: %+v, then %+v", kept, again)
	}

	stepReadoptTouch(t, filepath.Join(dir, "fakeclaude.release"))
	results := f.passes(t, "results")
	if got := results.claim(t, "sessions").Completed; !slices.Equal(got, []string{id}) {
		t.Fatalf("want the original result of %s: %v", id, got)
	}
	f.finishedOnce(t, id, dir)
	f.stopController(t)
}

// sent counts the commands that an operation's attempt sent, from the one record in the directory.
func (f *probeFleet) sent(t *testing.T, phase, operation string) int {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(f.record, "*.json"))
	if err != nil || len(paths) != 1 {
		t.Fatalf("want one record: %v %v", paths, err)
	}
	data, err := os.ReadFile(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	var record struct {
		Phases map[string][]struct {
			Name     string            `json:"name"`
			Commands []json.RawMessage `json:"commands"`
		} `json:"phases"`
	}
	if err = json.Unmarshal(data, &record); err != nil {
		t.Fatal(err)
	}
	for _, attempt := range record.Phases[phase] {
		if strings.HasPrefix(attempt.Name, operation+"@") {
			return len(attempt.Commands)
		}
	}
	return 0
}
