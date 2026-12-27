package integration_test

import (
	"bytes"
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
	// The first window is left out, as by a supervisor that knows no windows. The verdict always names it.
	Window int `json:"window,omitzero"`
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

// window is the same request in another window, as after a decision. It keeps both bounds.
func (q supervisorRequest) window(n int) supervisorRequest {
	q.Window = n
	return q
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

// write is one call of a supervisor with this text as its request.
func (f *probeFleet) write(t *testing.T, host, input string, env ...string) (out, missing string) {
	t.Helper()
	cmd := f.supervisorCommand(t, host)
	cmd.Env = append(slices.Clone(cmd.Env), env...)
	cmd.Stdin = strings.NewReader(input)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	data, _ := cmd.Output()
	if code := cmd.ProcessState.ExitCode(); code != 0 {
		if len(data) != 0 {
			t.Fatalf("a refusal printed a verdict: %s", data)
		}
		return "", fmt.Sprintf("exit %d: %s", code, stderr.String())
	}
	return string(data), ""
}

// ask is one call of a supervisor. It takes a verdict only from exit 0, for this request and observed in its window.
func (f *probeFleet) ask(t *testing.T, q supervisorRequest, env ...string) (v supervisorVerdict, missing string) {
	t.Helper()
	input, err := json.Marshal(q)
	if err != nil {
		t.Fatal(err)
	}
	out, missing := f.write(t, q.Host, string(input), env...)
	if missing != "" {
		return v, missing
	}
	if err = json.Unmarshal([]byte(out), &v); err != nil {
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

// hideCanary leaves the canary's process running but unidentified, until the returned function shows it again.
func (f *probeFleet) hideCanary(t *testing.T) (show func()) {
	t.Helper()
	pid := filepath.Join(f.root, "canary.pid")
	if err := os.Rename(pid, pid+".away"); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if err := os.Rename(pid+".away", pid); err != nil {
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
	text, err := json.Marshal(base)
	if err != nil {
		t.Fatal(err)
	}
	for _, window := range []string{`-1`, `1.5`, `"1"`, `true`, `null`} {
		input := strings.Replace(string(text), "{", `{"window":`+window+`,`, 1)
		if out, missing := f.write(t, probeCanary, input); !strings.Contains(missing, "window") {
			t.Fatalf("window %s was answered: %s %s", window, out, missing)
		}
	}
	explicit := strings.Replace(string(text), "{", `{"window":0,`, 1)
	if out, missing := f.write(t, probeCanary, explicit); missing != "" || !strings.Contains(out, `"window": 0`) ||
		!strings.Contains(out, fmt.Sprintf(`"observed": %d`, first.Observed)) {
		t.Fatalf("a request without a window is about window 0: %s %s", out, missing)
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
	later = base
	later.Since++
	f.missing(t, later, "another request")
	f.missing(t, f.following("controller-1", "canary-1"), "needs a canary that passed")

	// The switched canary fails. The other host's operation hears of it as a failure, whatever
	// it was told.
	f.replaceCanary(t, shippedBuild)
	mend := f.breakRemote(t)
	broken := f.request("health", "canary-1", probeCanary, shippedBuild)
	failed := f.settles(t, broken, "failed", "remote command "+probeCanary)
	informed := f.following("controller-1", "canary-1")
	stopped := f.answers(t, informed, "failed",
		"canary-1", fmt.Sprint(failed.Observed), "remote command "+probeCanary)
	f.bound(t, informed, stopped)
	f.keeps(t, func() {
		// A known failure is no way around the plan for a window that has not begun.
		for why, change := range map[string]func(*supervisorRequest){
			"is not the plan's": func(q *supervisorRequest) { q.Package = f.packages[priorBuild] },
			"revision":          func(q *supervisorRequest) { q.Revision = priorBuild },
		} {
			q := informed.window(1)
			change(&q)
			f.missing(t, q, why)
		}
	})
	mend()
	// To verify again is another window, here with the same bounds. The old failure does not answer it, and it does not
	// change the old answer. Without a window it is the same request at another time.
	f.missing(t, f.request("health", "canary-1", probeCanary, shippedBuild), "another request")
	verified := f.settles(t, broken.window(2), "passed")
	if verified.Observed <= failed.Observed {
		t.Fatalf("a new window was answered with the old observation: %+v, then %+v", failed, verified)
	}
	// The canary works now. The controller's window still says what it was told.
	f.refusesVerdict(t, informed)
	f.bound(t, informed, stopped)
	if again := f.answers(t, broken.window(2), "passed"); again != verified {
		t.Fatalf("the second window's answer changed: %+v, then %+v", verified, again)
	}
	if again := f.answers(t, broken, "failed"); again != failed {
		t.Fatalf("the first window's answer changed: %+v, then %+v", failed, again)
	}
	f.missing(t, broken.window(1), "another request")
	one, two := f.sent(t, "canary", broken), f.sent(t, "canary", broken.window(2))
	if len(one) != 1 || len(two) != 1 || one[0] == two[0] {
		t.Fatalf("want one command of its own for each window: %v and %v", one, two)
	}

	// Restored is about the software from before the switch, and passes only when what failed after it works again.
	f.missing(t, f.request("restored", "canary-1", probeCanary, shippedBuild), "ran before")
	restored := f.request("restored", "canary-1", probeCanary, priorBuild)
	unrestored := f.settles(t, restored, "failed", "restored identity failed")
	f.replaceCanary(t, priorBuild)
	f.settles(t, restored.window(3), "passed", "restored identity passed")
	if again := f.answers(t, restored, "failed"); again != unrestored {
		t.Fatalf("the first restored answer changed: %+v, then %+v", unrestored, again)
	}
	resumed := f.request("baseline", "canary-2", probeCanary, shippedBuild)
	f.settles(t, resumed, "passed")
	f.replaceCanary(t, shippedBuild)
	mend = f.breakRemote(t)
	f.settles(t, f.request("health", "canary-2", probeCanary, shippedBuild), "failed")
	mend()
	// What ran before the switch stays what the first baseline saw. A later one neither replaces it with the switched
	// software nor stands in the way of a restoration.
	f.answers(t, resumed.window(1), "failed", "ran when this operation began")
	f.replaceCanary(t, priorBuild)
	f.settles(t, f.request("restored", "canary-2", probeCanary, priorBuild), "passed",
		"restored identity passed", "remote command "+probeCanary+" failed after the switch and now passed")
	f.settles(t, resumed.window(2), "passed")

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
	if sent := f.sent(t, "baseline", waiting); len(sent) != 1 {
		t.Fatalf("want one command across restarts, sent %v", sent)
	}
	f.replaceCanary(t, shippedBuild)
	switched := f.request("health", "canary-4", probeCanary, shippedBuild)
	f.settles(t, switched, "passed")
	// Shipping names the operation, rollout and window that it needs. Nothing else counts, and nothing is no failure.
	own := []string{"--operation=canary-4", "--rollout=rollout-1"}
	f.checks(t, "verdict pass\n", 0)
	f.checks(t, "verdict pass\n", 0, own...)
	f.checks(t, "", 0, append(own, "--window=1")...)
	f.checks(t, "", 0, "--operation=canary-2", "--rollout=rollout-1")
	f.checks(t, "", 0, "--operation=canary-4", "--rollout=rollout-2")
	f.checks(t, "together", 2, "--operation=canary-4")
	f.checks(t, "together", 2, "--window=1")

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
	// An undecided window is bound to its predecessor too.
	show := f.hideCanary(t)
	f.answers(t, before, "unknown", "process "+probeCanary)
	f.refusesOthers(t, before)
	show()
	kept := f.settles(t, before, "passed")
	f.refusesWindow(t, before)
	f.bound(t, before, kept)
	// The canary is verified again and fails. The controller's decided answer stays, and a resumed activation hears of
	// the failure. That answer stays too once the canary works again.
	mend = f.breakRemote(t)
	show = f.hideCanary(t)
	f.answers(t, switched.window(1), "unknown", "process "+probeCanary)
	f.refusesVerdict(t, before)
	f.bound(t, before, kept)
	show()
	f.settles(t, switched.window(1), "failed", "remote command "+probeCanary)
	mend()
	f.refusesVerdict(t, before)
	f.bound(t, before, kept)
	f.checks(t, "", 0, own...)
	f.checks(t, "verdict fail\n", 1, append(own, "--window=1")...)
	// An earlier window than the last one used cannot begin, though the failure is known.
	unsafe := f.answers(t, before.window(2), "failed", "canary-4")
	f.keeps(t, func() { f.missing(t, before.window(1), "another request") })
	f.settles(t, switched.window(2), "passed")
	f.refusesVerdict(t, before.window(2))
	f.bound(t, before.window(2), unsafe)
	f.settles(t, before.window(3), "passed", "outstanding", id)
	f.refusesVerdict(t, before)
	f.bound(t, before, kept)
	f.stopController(t)
	health := f.request("health", "controller-2", testHost, shippedBuild)
	// The orrery command waits for a controller that is down. A look that waited for each receipt would miss its return.
	down := f.answers(t, health, "unknown", "the controller does not answer")
	if took := time.Now().UnixMilli() - health.Since; took > 10_000 {
		t.Fatalf("a look at a stopped controller took %d ms", took)
	}
	f.missing(t, f.request("health", "controller-2", testHost, shippedBuild), "another request")
	// A decision during the wait begins another window. The one it follows keeps the last answer and is not looked at again.
	f.answers(t, health.window(3), "unknown", "the controller does not answer")
	if again := f.answers(t, health, "unknown"); again != down {
		t.Fatalf("a window that was followed by another looked again: %+v, then %+v", down, again)
	}
	health = health.window(3)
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
	// A later host can require a fresh canary pass after this controller's own pass.
	f.settles(t, f.request("health", "canary-4", probeCanary, shippedBuild).window(4), "passed")
	f.stopController(t)
}

// keeps checks that calls leave the record as it was, so they looked at nothing, sent nothing and began no attempt.
func (f *probeFleet) keeps(t *testing.T, calls func()) {
	t.Helper()
	before := f.recorded(t)
	calls()
	if after := f.recorded(t); !bytes.Equal(before, after) {
		t.Fatalf("the record changed from %s\nto %s", before, after)
	}
}

// refusal is a change to a window's request that the window must not answer. A shape refusal depends only on the
// request, so it is checked once. The others also depend on the window, and on the canary's latest verdict when they
// name the predecessor's outcome or operation.
type refusal struct {
	name   string
	shape  bool
	change func(*supervisorRequest)
}

func (f *probeFleet) refusals(told predecessor) []refusal {
	return []refusal{
		{"no predecessor", true, func(q *supervisorRequest) { q.After = nil }},
		{"two predecessors", true, func(q *supervisorRequest) { q.After = []predecessor{told, told} }},
		{"another host", true, func(q *supervisorRequest) { q.After[0].Host = testHost }},
		{"another operation", false, func(q *supervisorRequest) { q.After[0].Operation = "different" }},
		{"another outcome", false, func(q *supervisorRequest) { q.After[0].Outcome = "unknown" }},
		{"another deadline", false, func(q *supervisorRequest) { q.Deadline += 5_000 }},
		{"another beginning", false, func(q *supervisorRequest) { q.Since++ }},
		{"another package", false, func(q *supervisorRequest) { q.Package = f.packages[priorBuild] }},
		{"another revision", false, func(q *supervisorRequest) { q.Revision = priorBuild }},
	}
}

// refuses checks that the requests of the refusals picked for a window of the controller's baseline get no verdict.
func (f *probeFleet) refuses(t *testing.T, q supervisorRequest, pick func(refusal) bool) {
	t.Helper()
	told := q.After[0]
	f.keeps(t, func() {
		for _, r := range f.refusals(told) {
			if !pick(r) {
				continue
			}
			other := q
			other.After = []predecessor{told}
			r.change(&other)
			if v, missing := f.ask(t, other); !strings.Contains(missing, "exit 2") {
				t.Fatalf("%s: want no verdict, got %+v %q", r.name, v, missing)
			}
		}
	})
}

// refusesOthers checks every refusal for an undecided window of the controller's baseline, the request-shape cases too.
func (f *probeFleet) refusesOthers(t *testing.T, q supervisorRequest) {
	t.Helper()
	f.refuses(t, q, func(refusal) bool { return true })
}

// refusesWindow checks the refusals of a decided window that do not depend on the request's shape.
func (f *probeFleet) refusesWindow(t *testing.T, q supervisorRequest) {
	t.Helper()
	f.refuses(t, q, func(r refusal) bool { return !r.shape })
}

// refusesVerdict checks the refusals that depend on the predecessor's outcome or operation, after the canary changed.
func (f *probeFleet) refusesVerdict(t *testing.T, q supervisorRequest) {
	t.Helper()
	f.refuses(t, q, func(r refusal) bool { return r.name == "another operation" || r.name == "another outcome" })
}

// bound checks that a decided window of the controller's baseline answers its own request alone, always with the original
// answer. The refusals are checked separately. The supervisor reads its predecessor again before each call, so when it
// settled and was seen may differ.
func (f *probeFleet) bound(t *testing.T, q supervisorRequest, original supervisorVerdict) {
	t.Helper()
	f.keeps(t, func() {
		refreshed := q
		refreshed.After = slices.Clone(q.After)
		refreshed.After[0].Settled++
		refreshed.After[0].Seen += 1_000
		for _, same := range []supervisorRequest{q, refreshed} {
			if again := f.answers(t, same, original.Outcome); again != original {
				t.Fatalf("a decided window's answer changed: %+v, then %+v", original, again)
			}
		}
	})
}

// checks runs what a shipping policy runs, and wants this output and exit status.
func (f *probeFleet) checks(t *testing.T, want string, code int, args ...string) {
	t.Helper()
	cmd := f.command(t, "canary", append([]string{"--check"}, args...)...)
	out, _ := cmd.CombinedOutput()
	if cmd.ProcessState.ExitCode() != code || !strings.Contains(string(out), want) || want == "" && len(out) != 0 {
		t.Fatalf("check %v: want exit %d with %q, got %d: %s", args, code, want, cmd.ProcessState.ExitCode(), out)
	}
}

// recorded reads the one record in the directory.
func (f *probeFleet) recorded(t *testing.T) []byte {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(f.record, "*.json"))
	if err != nil || len(paths) != 1 {
		t.Fatalf("want one record: %v %v", paths, err)
	}
	data, err := os.ReadFile(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// sent names the commands that one window of an operation sent.
func (f *probeFleet) sent(t *testing.T, phase string, q supervisorRequest) []string {
	t.Helper()
	var record struct {
		Phases map[string][]struct {
			Request  supervisorRequest `json:"request"`
			Commands []struct {
				ID string `json:"id"`
			} `json:"commands"`
		} `json:"phases"`
	}
	if err := json.Unmarshal(f.recorded(t), &record); err != nil {
		t.Fatal(err)
	}
	var sent []string
	for _, attempt := range record.Phases[phase] {
		if attempt.Request.probed == q.probed {
			for _, command := range attempt.Commands {
				sent = append(sent, command.ID)
			}
		}
	}
	return sent
}
