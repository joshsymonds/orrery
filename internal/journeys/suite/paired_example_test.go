package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleetpb "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
)

// The Engineer commits its CLI example alone and runs it on that commit before it starts either contributor. Each fact
// is recorded once.
const (
	examplePrefix   = "example-"
	exampleWritten  = "example-written"  // Engineer: its commit of the example and nothing else.
	exampleFailed   = "example-failed"   // Engineer: the receipt command_result gave it, an exampleReceipt.
	exampleRecorded = "example-recorded" // Director: every run the controller holds of that command, []exampleRun.
	exampleObserved = "example-observed" // Observer: the published example commit, its parent and its paths.
	exampleLineage  = "example-lineage"  // Observer: every authored commit between the base and the assembled one.
	examplePassed   = "example-passed"   // Observer: the released candidate whose package check passed the example.
)

// exampleReceipt is the controller's own account of the Engineer's command: its id, the physical request and the one
// admitted attempt, with the output it retained.
type exampleReceipt struct {
	ID      string `json:"id"`
	Request string `json:"request"`
	Attempt string `json:"attempt"`
	Machine string `json:"machine"`
	Outcome string `json:"outcome"`
	State   string `json:"state"`
	Exit    int32  `json:"exit"`
	Stdout  string `json:"stdout"`
}

// exampleRun is one run command_metrics lists for the example's exact argv in the project.
type exampleRun struct {
	Request  string `json:"request"`
	Attempt  string `json:"attempt"`
	Grant    string `json:"grant"`
	Host     string `json:"host"`
	Machine  string `json:"machine"`
	HowEnded string `json:"howEnded"`
	Exit     int32  `json:"exit"`
}

// exampleArgv prints the revision and any uncommitted path before it runs the example, so the output the controller
// retains names the tree it came from.
func exampleArgv() []string {
	return []string{
		"/bin/bash", "-ec", "git rev-parse HEAD\ngit status --porcelain\nexec go test -count=1 -v -run '^Example$' .",
	}
}

// exampleFailure is the whole of a failed example's output: the clean revision it ran on, then the one Example
// printing the old greeting. A build failure or another test's failure does not match.
var exampleFailure = regexp.MustCompile(`^([0-9a-f]{40})\n=== RUN   Example\n--- FAIL: Example \([0-9.]+s\)\n` +
	`got:\nbefore\nwant:\nhello\nFAIL\nFAIL\t` + regexp.QuoteMeta(pairedModuleName) + `\t[0-9.]+s\nFAIL\n$`)

// failExample commits the CLI example alone, runs it on that commit through the Engineer's own command tools and
// returns the commit. It records the receipt as given: testFirst judges it.
func failExample(t *turn) (string, error) {
	if _, err := t.call([]byte(fanoutExample), "tee", "-a", "--", workflow.TestFile); err != nil {
		return "", err
	}
	for _, args := range [][]string{
		{"add", "--", workflow.TestFile}, {"commit", "-qm", "Show the greeting from the command line"},
	} {
		if _, err := fanoutGit(t, args...); err != nil {
			return "", err
		}
	}
	out, err := fanoutGit(t, "rev-parse", "--show-toplevel", "HEAD")
	dir, commit, ok := strings.Cut(out, "\n")
	if err != nil || !ok {
		return "", errors.New("the Engineer's example has no commit")
	}
	moveFact(t, exampleWritten, commit)
	out, err = delegatedTool(t, "command_start", map[string]any{"argv": exampleArgv(), "dir": dir, "limit": 60})
	if err != nil {
		return "", err
	}
	var started, ended struct {
		ID string `json:"id"`
	}
	if err = json.Unmarshal([]byte(out), &started); err != nil || started.ID == "" {
		return "", errors.New("command_start returned no command")
	}
	query := map[string]any{"id": started.ID}
	if out, err = delegatedTool(t, "command_wait", query); err != nil {
		return "", err
	}
	if err = json.Unmarshal([]byte(out), &ended); err != nil || ended.ID != started.ID {
		return "", errors.New("command_wait answered for another command")
	}
	if out, err = delegatedTool(t, "command_result", query); err != nil {
		return "", err
	}
	var result enginev1.ReadCommandResponse
	if err = protojson.Unmarshal([]byte(out), &result); err != nil {
		return "", fmt.Errorf("command_result: %w", err)
	}
	attempts := result.GetAccounting().GetAttempts()
	if result.GetId() != started.ID || result.Exit == nil || len(attempts) != 1 {
		return "", errors.New("the example has no single finished run")
	}
	raw, err := json.Marshal(exampleReceipt{
		ID: result.GetId(), Request: result.GetAccounting().GetPhysicalRequest(),
		Attempt: attempts[0].GetAttemptId(), Machine: attempts[0].GetMachine(),
		Outcome: attempts[0].GetOutcome().String(), State: result.GetState(), Exit: result.GetExit(),
		Stdout: result.GetStdout(),
	})
	if err != nil {
		return "", err
	}
	outcome := "ok"
	if result.GetExit() != 0 {
		outcome = "failed"
	}
	t.rec.Emit(journeys.Event{Source: "observer", Kind: journeys.Proof, Name: exampleFailed, Role: t.role,
		Attempt: t.Attempt, Outcome: outcome, Data: raw})
	return commit, nil
}

// recordedExample has the Director read the controller's record of the example's command, apart from the Engineer that
// ran it.
func recordedExample(t *turn, repo string) error {
	input, err := protojson.Marshal(&enginev1.CommandMetricsRequest{Argv: exampleArgv(), Project: repo, Count: 100})
	if err != nil {
		return err
	}
	out, err := t.call(input, ordinaryOrrery, "tool", "command_metrics")
	if err != nil {
		return fmt.Errorf("command_metrics: %w", err)
	}
	var res enginev1.CommandMetricsResponse
	if err = (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(out, &res); err != nil {
		return fmt.Errorf("command_metrics: %w", err)
	}
	page := res.GetPage()
	if !slices.Equal(res.GetArgv(), exampleArgv()) || page.GetNextCursor() != "" || page.GetOmitted() != 0 {
		return errors.New("incomplete record of the example's command")
	}
	runs := make([]exampleRun, 0, len(res.GetRuns()))
	for _, r := range res.GetRuns() {
		runs = append(runs, exampleRun{
			Request: r.GetRequest(), Attempt: r.GetAttempt(), Grant: r.GetGrant(), Host: r.GetHost(),
			Machine: r.GetMachine(), HowEnded: r.GetHowEnded(), Exit: r.GetExit(),
		})
	}
	raw, err := json.Marshal(runs)
	if err != nil {
		return err
	}
	moveFact(t, exampleRecorded, string(raw))
	return nil
}

// observeExample reads the published history after every participant is done: what the example's commit changed, that
// the assembled commit's authored history is the example and the two contributions, and that the package gate's own
// tests, listed by name, pass the unchanged example on the released candidate.
func (d *delivery) observeExample(ctx context.Context, rec journeys.Recorder) (err error) {
	events := rec.Snapshot()
	example, written := movedHead(events, exampleWritten), movedHead(events, pairedWritten)
	candidate, err := approvedCandidate(events)
	if err != nil || example == "" || written == "" {
		return errors.New("no example to observe")
	}
	read := func(args ...string) string {
		out, readErr := originGit(ctx, args...)
		err = errors.Join(err, readErr)
		return string(out)
	}
	parents := strings.TrimSpace(read("show", "-s", "--format=%P", example))
	paths := strings.Fields(read("diff-tree", "--no-commit-id", "--name-only", "--no-renames", "-r", example))
	authored := strings.Fields(read("rev-list", "--no-merges", *d.initial.Load()+".."+written))
	want := d.files[workflow.TestFile] + fanoutExample
	kept := read("show", example+":"+workflow.TestFile) == want && read("show", candidate+":"+workflow.TestFile) == want
	if err != nil {
		return err
	}
	if !kept {
		return errors.New("the released example is not the one that failed")
	}
	rec.Emit(wakeFact(exampleObserved, delegatedContribution(example, parents, paths...)))
	slices.Sort(authored)
	rec.Emit(wakeFact(exampleLineage, strings.Join(authored, " ")))

	dir, err := os.MkdirTemp(findingHome, "example-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	git, checkout := findingGitHost(), filepath.Join(dir, "checkout")
	if _, err = git.Git(ctx, hostexec.GitCall{Dir: dir, Remote: true, Args: []string{
		"clone", "-q", "--no-local", "--no-checkout", "--template=", "--", filepath.Join(findingHome, "origin.git"),
		checkout,
	}}); err != nil {
		return errors.New("cannot clone the private destination")
	}
	if _, err = fanoutGitIn(ctx, git, checkout, "checkout", "-q", "--detach", candidate); err != nil {
		return err
	}
	out, err := hostexec.NewLocal().Command(ctx, hostexec.CommandCall{
		Dir: checkout, Argv: []string{"/work/bin/real-go", "test", "-count=1", "-v", "./..."},
	})
	if err != nil || !strings.Contains(string(out), "\n--- PASS: Example (") {
		return errors.New("the released candidate does not pass the example")
	}
	rec.Emit(wakeFact(examplePassed, candidate))
	return nil
}

// testFirst holds when the Engineer's own commit of the example alone, directly on the agreed base, failed once on the
// controller for printing the old greeting, and the Engineer had that receipt before either contributor's process
// existed. The Director's reading of the controller's record must name the same single attempt. The assembled commit
// must then hold exactly the example and both contributions, and the released candidate must pass the example.
func testFirst(events []journeys.Event) bool {
	at := map[string]int{}
	for i, e := range events {
		if !strings.HasPrefix(e.Name, examplePrefix) {
			continue
		}
		want := "ok"
		if e.Name == exampleFailed {
			want = "failed"
		}
		if _, repeated := at[e.Name]; repeated || e.Source != "observer" || e.Kind != journeys.Proof ||
			e.Outcome != want {
			return false
		}
		at[e.Name] = i
	}
	names := []string{exampleWritten, exampleFailed, exampleRecorded, exampleObserved, exampleLineage, examplePassed}
	for _, name := range names {
		if _, ok := at[name]; !ok {
			return false
		}
	}
	candidate, err := approvedCandidate(events)
	base, example := movedHead(events, pairedBase), movedHead(events, exampleWritten)
	if err != nil || len(at) != len(names) || base == "" || example == "" || movedHead(events, pairedWritten) == "" {
		return false
	}
	named := func(name string) int {
		return slices.IndexFunc(events, func(e journeys.Event) bool { return e.Name == name })
	}
	written, failed, recorded := events[at[exampleWritten]], events[at[exampleFailed]], events[at[exampleRecorded]]
	engineer := events[named(pairedWritten)].Attempt
	if engineer == "" || written.Attempt != engineer || failed.Attempt != engineer ||
		recorded.Role != "director" || recorded.Attempt == "" || recorded.Attempt == engineer ||
		named(pairedBase) > at[exampleWritten] || at[exampleWritten] > at[exampleFailed] {
		return false
	}
	authored := []string{example}
	contributor := map[string]bool{}
	for _, r := range pairedRepairs() {
		started, held := named(delegatedStarted+r.name), named(delegatedHeld+r.name)
		if started < at[exampleFailed] || held < at[exampleFailed] {
			return false
		}
		contributor[events[held].Attempt] = true
		authored = append(authored, movedHead(events, delegatedCommit+r.name))
	}
	processes := 0
	for i, e := range events {
		if e.Source == "peer" && e.Kind == journeys.Process && e.Phase == "start" && contributor[e.Attempt] {
			if i < at[exampleFailed] {
				return false
			}
			processes++
		}
	}
	slices.Sort(authored)
	return processes == len(pairedRepairs()) && exampleFailedOnce(failed.Data, recorded.Data, example) &&
		string(events[at[exampleObserved]].Data) == delegatedContribution(example, base, workflow.TestFile) &&
		string(events[at[exampleLineage]].Data) == strings.Join(authored, " ") &&
		string(events[at[examplePassed]].Data) == candidate
}

// exampleFailedOnce holds when the Engineer's receipt is one attempt on the controller that exited 1 on commit with the
// old greeting, and the controller's record holds that attempt and no other.
func exampleFailedOnce(receipt, record []byte, commit string) bool {
	var r exampleReceipt
	var runs []exampleRun
	if json.Unmarshal(receipt, &r) != nil || json.Unmarshal(record, &runs) != nil {
		return false
	}
	output := exampleFailure.FindStringSubmatch(r.Stdout)
	return len(output) == 2 && output[1] == commit && r.ID != "" && r.Request == r.ID && r.Attempt != "" &&
		r.Machine == remoteOrigin && r.State == "exited" && r.Exit == 1 &&
		r.Outcome == fleetpb.FleetOutcome_FLEET_OUTCOME_FAILED.String() &&
		len(runs) == 1 && runs[0].Grant != "" && runs[0] == exampleRun{
		Request: r.Request, Attempt: r.Attempt, Grant: runs[0].Grant, Host: remoteOrigin, Machine: remoteOrigin,
		HowEnded: "failed", Exit: 1,
	}
}

const exampleOutput = "=== RUN   Example\n--- FAIL: Example (0.00s)\ngot:\nbefore\nwant:\nhello\nFAIL\n" +
	"FAIL\tjourney.local/greeting\t0.002s\nFAIL\n"

func exampleFact(t *testing.T, name, role, attempt string, data any) journeys.Event {
	t.Helper()
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	e := wakeFact(name, string(raw))
	e.Role, e.Attempt = role, attempt
	return e
}

func exampleModel(attempt string) journeys.Event {
	return journeys.Event{
		Source: "peer", Kind: journeys.Process, Name: "model", Phase: "start", Role: workflow.Writer, Attempt: attempt,
	}
}

// exampleTrace is delegatedTrace with both contributors' processes and the readings of the example's one failure.
func exampleTrace(t *testing.T) []journeys.Event {
	t.Helper()
	trace := delegatedTrace()
	example, base := fanoutCommit("9"), string(trace[0].Data)
	failed := exampleFact(t, exampleFailed, workflow.Writer, "writer", exampleReceipt{
		ID: "c7", Request: "c7", Attempt: "c7/1", Machine: "controller", State: "exited", Exit: 1,
		Outcome: fleetpb.FleetOutcome_FLEET_OUTCOME_FAILED.String(), Stdout: example + "\n" + exampleOutput,
	})
	failed.Outcome = "failed"
	start := slices.IndexFunc(trace, func(e journeys.Event) bool { return e.Name == exampleWritten }) + 1
	return slices.Concat(trace[:start], []journeys.Event{failed, exampleModel("first"), exampleModel("second")},
		trace[start:], []journeys.Event{
			wakeFact(exampleObserved, delegatedContribution(example, base, workflow.TestFile)),
			wakeFact(exampleLineage, strings.Join([]string{example, fanoutCommit("b"), fanoutCommit("c")}, " ")),
			wakeFact(examplePassed, wakeCandidate),
			exampleFact(t, exampleRecorded, "director", "director", []exampleRun{{
				Request: "c7", Attempt: "c7/1", Grant: "grant-1", Host: "controller", Machine: "controller",
				HowEnded: "failed", Exit: 1,
			}}),
		})
}

func TestDeliveryPairedDelegatedExampleFirst(t *testing.T) {
	t.Parallel()
	if good := exampleTrace(t); !testFirst(good) || !delegatedContributions(good) || !mutuallyRepaired(good) {
		t.Fatal("rejected an example that failed before its contributors started")
	}
	for i, e := range exampleTrace(t) {
		if !strings.HasPrefix(e.Name, examplePrefix) {
			continue
		}
		if testFirst(slices.Delete(exampleTrace(t), i, i+1)) {
			t.Errorf("accepted a delivery without %s", e.Name)
		}
		if testFirst(append(exampleTrace(t), e)) {
			t.Errorf("accepted a repeated %s", e.Name)
		}
	}
	at := func(events []journeys.Event, name, attempt string) int {
		i := slices.IndexFunc(events, func(e journeys.Event) bool {
			return e.Name == name && (attempt == "" || e.Attempt == attempt)
		})
		if i < 0 {
			t.Fatalf("no %s", name)
		}
		return i
	}
	type edit = func([]journeys.Event) []journeys.Event
	set := func(name string, change func(*journeys.Event)) edit {
		return func(events []journeys.Event) []journeys.Event {
			change(&events[at(events, name, "")])
			return events
		}
	}
	data := func(name, value string) edit {
		return set(name, func(e *journeys.Event) { e.Data = []byte(value) })
	}
	receipt := func(change func(*exampleReceipt)) edit {
		return set(exampleFailed, func(e *journeys.Event) {
			var r exampleReceipt
			if err := json.Unmarshal(e.Data, &r); err != nil {
				t.Fatal(err)
			}
			change(&r)
			e.Data = exampleFact(t, exampleFailed, "", "", r).Data
		})
	}
	printed := func(before, after string) edit {
		return receipt(func(r *exampleReceipt) {
			changed := strings.Replace(r.Stdout, before, after, 1)
			if changed == r.Stdout {
				t.Fatalf("the output has no %q", before)
			}
			r.Stdout = changed
		})
	}
	runs := func(rs ...exampleRun) edit {
		return data(exampleRecorded, string(exampleFact(t, "", "", "", rs).Data))
	}
	first := func(name, attempt, later string) edit {
		return func(events []journeys.Event) []journeys.Event {
			i := at(events, name, attempt)
			e := events[i]
			events = slices.Delete(events, i, i+1)
			return slices.Insert(events, at(events, later, ""), e)
		}
	}
	base, example := string(exampleTrace(t)[0].Data), fanoutCommit("9")
	ran := exampleRun{
		Request: "c7", Attempt: "c7/1", Grant: "grant-1", Host: "controller", Machine: "controller",
		HowEnded: "failed", Exit: 1,
	}
	another, passed, ungranted := ran, ran, ran
	another.Request, another.Attempt, passed.HowEnded, passed.Exit, ungranted.Grant = "c8", "c8/1", "exited", 0, ""
	for name, change := range map[string]edit{
		"contributor started before the failure":  first("delegated-started-opening", "", exampleFailed),
		"contributor process before the failure":  first("model", "second", exampleFailed),
		"failure before the example was written":  first(exampleFailed, "", exampleWritten),
		"example written before the agreed base":  first(exampleWritten, "", pairedBase),
		"example written by a contributor":        set(exampleWritten, func(e *journeys.Event) { e.Attempt = "first" }),
		"failure read by a contributor":           set(exampleFailed, func(e *journeys.Event) { e.Attempt = "first" }),
		"failure recorded as a success":           set(exampleFailed, func(e *journeys.Event) { e.Outcome = "ok" }),
		"participant's own evidence":              set(exampleObserved, func(e *journeys.Event) { e.Source = "peer" }),
		"no command id":                           receipt(func(r *exampleReceipt) { r.ID = "" }),
		"another physical request":                receipt(func(r *exampleReceipt) { r.Request = "c6" }),
		"no admitted attempt":                     receipt(func(r *exampleReceipt) { r.Attempt = "" }),
		"a contributor's machine":                 receipt(func(r *exampleReceipt) { r.Machine = "worker-a" }),
		"passing exit":                            receipt(func(r *exampleReceipt) { r.Exit = 0 }),
		"killed command":                          receipt(func(r *exampleReceipt) { r.State = "timed_out" }),
		"successful attempt":                      receipt(func(r *exampleReceipt) { r.Outcome = "FLEET_OUTCOME_SUCCEEDED" }),
		"no output":                               receipt(func(r *exampleReceipt) { r.Stdout = "" }),
		"run on the base":                         printed(example, base),
		"uncommitted files":                       printed("=== RUN", " M greeting_test.go\n=== RUN"),
		"another test failed":                     printed("--- FAIL: Example", "--- FAIL: TestGreeting"),
		"another greeting":                        printed("got:\nbefore", "got:\nhelore"),
		"build failure":                           printed(exampleOutput, "FAIL\tjourney.local/greeting [build failed]\n"),
		"receipt the controller does not hold":    runs(another),
		"controller recorded success":             runs(passed),
		"run without a grant":                     runs(ungranted),
		"a second run":                            runs(ran, another),
		"no recorded run":                         runs(),
		"the Engineer's own readback":             set(exampleRecorded, func(e *journeys.Event) { e.Attempt = "writer" }),
		"production edit beside the example":      data(exampleObserved, delegatedContribution(example, base, "greeting_test.go", "opening.go")),
		"example built on a contribution":         data(exampleObserved, delegatedContribution(example, fanoutCommit("b"), "greeting_test.go")),
		"assembled without the example":           data(exampleLineage, fanoutCommit("b")+" "+fanoutCommit("c")),
		"another authored commit in the assembly": data(exampleLineage, strings.Join([]string{example, fanoutCommit("a"), fanoutCommit("b"), fanoutCommit("c")}, " ")),
		"example passed on another revision":      data(examplePassed, fanoutCommit("e")),
	} {
		if testFirst(change(exampleTrace(t))) {
			t.Errorf("accepted: %s", name)
		}
	}
}
