package enginehost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/failtext"
	"github.com/joshsymonds/orrery/internal/store"
)

// stepTestRuns runs the test runs an agent gate's return asks for, each as a node check of the gate's step, waits for
// each to end, and reads the ones the step ran before. *NodeChecks satisfies it.
type stepTestRuns interface {
	Run(ctx context.Context, check store.NodeCheck) (store.NodeCheck, error)
	Await(ctx context.Context, id string) (store.NodeCheck, error)
	Stored(ctx context.Context, id string) (store.NodeCheck, bool, error)
}

// testRunRequestsKey is the key of the test runs an agent gate's return asks for, as the verdict schema spells it.
const testRunRequestsKey = "test_runner_requests"

// testRunShell is the shell each test run's command runs under, as `sh -c COMMAND`.
const testRunShell = "sh"

// testRunIDNamespace starts the parts every test run's check id hashes, so the ids are this package's.
const testRunIDNamespace = "orrery-gate-test-run"

// testRunIDLength is the length of a test run's check id: the 32 lowercase hex digits a node check id has.
const testRunIDLength = 32

// testRunRequest is one test run an agent gate's return asks for: the command to run, and the revision to run it at,
// empty for the revision the gate judges.
type testRunRequest struct {
	Command  string `json:"command"`
	Revision string `json:"revision"`
}

// testRun is one test run a round asked for: the request, the check that ran it, and earlier, set when the check is one
// an earlier round of the step ran, so nothing ran for it now: the runs of its command at its commit had already
// repeated one another's output (testRunRepeats).
type testRun struct {
	request testRunRequest
	check   store.NodeCheck
	earlier bool
}

// errTestRunsLeft reports test runs the step left for a restart: the run's context ended, or the node checks closed,
// while they ran. The step's end is not stored, so a restart settles it.
var errTestRunsLeft = errors.New("test runs left for a restart")

// testRunRequestsOf returns the test runs value, a schema-valid agent gate return, asks for, in order. A return that
// asks for none, or whose requests do not read, asks for none.
func testRunRequestsOf(value json.RawMessage) []testRunRequest {
	var fields map[string]json.RawMessage
	if json.Unmarshal(value, &fields) != nil {
		return nil
	}
	var requests []testRunRequest
	if json.Unmarshal(fields[testRunRequestsKey], &requests) != nil {
		return nil
	}
	return requests
}

// gateReturned ends an agent gate step on a return of round that passed its checks, or first carries out the test runs
// the return asks for. A return that asks for none ends by its verdict (endVerdict). Each run is a node check of the
// step, under an id derived from the step, the command, the commit it runs at and how many runs of that command at that
// commit came before it, so the gate may ask for a run again, to recheck a flaky test, and it runs again; once two runs
// of a command at a commit showed the same output (testRunRepeats), asking again runs nothing and the latest run
// stands. A return whose every run is such a run has nothing new to show the gate, whose output it has already been
// sent: it ends by its verdict, and a gate_failed end states that its runs were not run again. Any other return's runs
// run, and once each has ended the session is sent their output to judge again (testRunsPrompt). Words the owner sent
// while the runs ran were queued, as during a gate, and follow the output in the same prompt, which is then the
// owner's. A step with no node checks runs none and ends by its verdict, which says so. It reports whether the run goes
// on.
func (r *stepRun) gateReturned(
	ctx context.Context, round int, value json.RawMessage, status string, verdict verdictReturn,
) bool {
	requests := testRunRequestsOf(value)
	if len(requests) == 0 {
		r.endVerdict(ctx, status, verdict, "")
		return false
	}
	if r.checks == nil {
		r.endVerdict(ctx, status, verdict, "its test runs were not run: this engine runs no node checks")
		return false
	}
	runs, err := r.runTestRuns(ctx, round, requests)
	switch {
	case errors.Is(err, errTestRunsLeft):
		return false
	case err != nil:
		r.finish(ctx, stepLoopEndFailed, "", err.Error())
		return false
	}
	if !anyNewTestRun(runs) {
		r.endVerdict(ctx, status, verdict, repeatedTestRuns(runs))
		return false
	}
	prompt := StepPrompt{Text: testRunsPrompt(runs), Sender: store.PromptSenderEngine, Round: round}
	if words := r.takeAfterRound(); words != "" {
		prompt.Text, prompt.Sender = prompt.Text+"\n\n"+words, store.PromptSenderOwner
	}
	return r.continueWith(ctx, prompt)
}

// runTestRuns runs the test runs of round, each requests' entry as a node check of the step (testRunFor), and returns
// them in order once each that this round started has ended. A run whose output had already repeated is taken as it is
// stored. While the runs run, the loop is in its gate stage and takes no owner action, as a writing step's gate does,
// and the time they take is added to the start the agent gate's limit counts from, so the gate's limit counts only its
// own turns; each run has the gate's limit as its own. A run that cannot be stored is an error. It returns an error
// matching errTestRunsLeft when ctx ends or the node checks close while it waits.
func (r *stepRun) runTestRuns(ctx context.Context, round int, requests []testRunRequest) ([]testRun, error) {
	path := testRunPath(r.id, round)
	runs := make([]testRun, 0, len(requests))
	for _, request := range requests {
		run, err := r.testRunFor(ctx, path, request)
		if err != nil {
			return nil, testRunError(ctx, fmt.Errorf("run test run %q of step %s: %w", request.Command, r.id, err))
		}
		runs = append(runs, run)
	}
	if !anyNewTestRun(runs) {
		return runs, nil
	}
	from := r.now()
	r.setStage(store.StepStageGate)
	r.saveLoop(ctx)
	r.beginGate()
	defer r.endGate()
	for i := range runs {
		if runs[i].earlier {
			continue
		}
		ended, err := r.checks.Await(ctx, runs[i].check.ID)
		if err != nil {
			return nil, testRunError(ctx, fmt.Errorf("await test run %q of step %s: %w",
				runs[i].request.Command, r.id, err))
		}
		runs[i].check = ended
	}
	r.excludeFromGateLimit(r.now().Sub(from))
	return runs, nil
}

// testRunError returns err, matching errTestRunsLeft as well when ctx has ended or the node checks have closed.
func testRunError(ctx context.Context, err error) error {
	if ctx.Err() != nil || errors.Is(err, errNodeChecksClosed) {
		return errors.Join(errTestRunsLeft, err)
	}
	return err
}

// testRunFor returns the test run of request in the round at path. The runs of its command at its commit the step
// stored before are read in order, under the ids testRunID numbers them by. When the newest was started by this round,
// which a restart in the middle of a round finds, it is this round's run. When the newest showed the same output as an
// earlier one (testRunRepeats), running the command again would show it again, so the newest stands as an earlier
// round's run and nothing runs. Otherwise the next run of the command starts.
func (r *stepRun) testRunFor(ctx context.Context, path string, request testRunRequest) (testRun, error) {
	check := r.testRunCheck(ctx, path, request)
	var stored []store.NodeCheck
	for n := 0; ; n++ {
		id := testRunID(r.id, request.Command, check.Revision, n)
		earlier, found, err := r.checks.Stored(ctx, id)
		if err != nil {
			return testRun{}, fmt.Errorf("read test run %s: %w", id, err)
		}
		if !found {
			break
		}
		stored = append(stored, earlier)
	}
	if k := len(stored); k > 0 && (stored[k-1].Path == path || testRunRepeats(stored)) {
		return testRun{request: request, check: stored[k-1], earlier: stored[k-1].Path != path}, nil
	}
	check.ID = testRunID(r.id, request.Command, check.Revision, len(stored))
	started, err := r.checks.Run(ctx, check)
	if err != nil {
		return testRun{}, fmt.Errorf("start test run %s: %w", check.ID, err)
	}
	return testRun{request: request, check: started}, nil
}

// testRunRepeats reports whether the newest of runs, the stored runs of one command at one commit in order, showed the
// same output as an earlier one: both ended, and they did not run for the same reason, read without its numbers, ids and
// scratch paths (failtext.Normalize), since a reason names the run's own worktree, or ran past their limit alike,
// with the same exit and the same failure signature (store.CheckSign). Their numbers, timings, ids and the order of
// their output do not tell them apart, so a deterministic run repeats on its first rerun and a flaky one runs again
// until it shows an outcome it showed before.
func testRunRepeats(runs []store.NodeCheck) bool {
	newest := runs[len(runs)-1]
	if newest.State != store.NodeEnded {
		return false
	}
	return slices.ContainsFunc(runs[:len(runs)-1], func(earlier store.NodeCheck) bool {
		sameNotRun := failtext.Normalize(earlier.NotRun) == failtext.Normalize(newest.NotRun)
		return earlier.State == store.NodeEnded && sameNotRun &&
			earlier.TimedOut == newest.TimedOut &&
			earlier.Exit == newest.Exit &&
			store.CheckSign(earlier) == store.CheckSign(newest)
	})
}

// excludeFromGateLimit moves the start an agent gate's limit counts from on by spent, the time the engine spent on the
// gate's test runs. The loop state stores the moved start with the next write.
func (r *stepRun) excludeFromGateLimit(spent time.Duration) {
	from := r.started
	if !r.gateFrom.IsZero() {
		from = r.gateFrom
	}
	r.gateFrom = from.Add(spent)
}

// testRunCheck returns the node check that runs request for the step, in round's path: `sh -c COMMAND` at the root of a
// fresh worktree at the commit request.Revision names, or at the step's own commit when it names none, which the node
// checks run in its sandbox (NodeChecks.sandboxOf), within the gate's limit, under one member of the default gate pool, with the id of the first run of the command at that commit
// (testRunFor numbers the rest). The check belongs to the step alone: it names no epic, so it is no row of the epic's
// and moves none of the epic's revisions, and the verifiers that read it read it by its step. A revision that does not
// resolve, or a request with no command, is a check that did not run, with the reason.
func (r *stepRun) testRunCheck(ctx context.Context, path string, request testRunRequest) store.NodeCheck {
	revision, notRun := r.start, ""
	if request.Revision != "" {
		resolved, err := stepGitResolve(ctx, r.host, r.dir, request.Revision)
		if err != nil {
			revision, notRun = request.Revision, fmt.Sprintf("revision %s does not resolve: %v", request.Revision, err)
		} else {
			revision = resolved
		}
	}
	if strings.TrimSpace(request.Command) == "" {
		notRun = "the request names no command"
	}
	return store.NodeCheck{
		ID: testRunID(r.id, request.Command, revision, 0), Step: r.id, Path: path, Revision: revision,
		Argv: []string{testRunShell, "-c", request.Command}, Limit: int64(r.agentGate.Limit / time.Second),
		NotRun: notRun,
	}
}

// testRunPath returns the path of the checks round of the step id asks for: `step <id> round <round>`.
func testRunPath(id string, round int) string {
	return fmt.Sprintf("step %s round %d", id, round)
}

// testRunID returns the id of run n, counted from 0, of the check that runs command at revision for the step id: the
// first 32 hex digits of the SHA-256 of the namespace, the step id, the command, the revision and n, joined with NUL
// bytes. The nth run of the same request at the same commit in any round of the step gives the same id.
func testRunID(step, command, revision string, n int) string {
	sum := sha256.Sum256([]byte(strings.Join(
		[]string{testRunIDNamespace, step, command, revision, strconv.Itoa(n)}, "\x00")))
	return hex.EncodeToString(sum[:])[:testRunIDLength]
}

// anyNewTestRun reports whether one of runs is not a check an earlier round ran.
func anyNewTestRun(runs []testRun) bool {
	for _, run := range runs {
		if !run.earlier {
			return true
		}
	}
	return false
}

// repeatedTestRuns is the reason a return whose every test run had already repeated its output adds to its verdict:
// that they were not run again, and why, naming each command and the commit it ran at.
func repeatedTestRuns(runs []testRun) string {
	named := make([]string, 0, len(runs))
	for _, run := range runs {
		named = append(named, fmt.Sprintf("%q at %s", run.request.Command, run.check.Revision))
	}
	return "it asked again for test runs whose runs at the same commits had already shown the same output twice, so " +
		"they were not run again: " + strings.Join(named, ", ")
}

// testRunsPrompt is the prompt that sends the session the output of its round's test runs: what ran and how, then each
// run in order as testRunLines renders it, a run an earlier round ran marked as such, then the instruction to judge
// again with them.
func testRunsPrompt(runs []testRun) string {
	lines := []string{
		"Orrery ran the test runs your return asked for, each as `sh -c COMMAND` at the root of a fresh worktree at " +
			"its revision, in its sandbox: a systemd user service that sees its worktree, the repository, the " +
			"toolchain and a cache of its own and nothing else of the home directories or /run, with its own /tmp, " +
			"no network but its own loopback and no other process, and a Go module its cache lacks fails at once. " +
			"systemd-run's own lines open and close each run's stderr, and a run whose sandbox could not be set up " +
			"says so there. Their output follows.",
	}
	for i, run := range runs {
		lines = append(lines, "")
		lines = append(lines, testRunLines(i+1, run.check)...)
		if run.earlier {
			lines = append(lines, "Runs of this command at this commit had already shown the same output twice, so "+
				"it was not run again; this is its newest output.")
		}
	}
	lines = append(lines, "",
		"Judge every assertion again with this output, and return your whole verdict again. To recheck a flaky "+
			"result, ask for the same test run again: it runs again, until two of its runs at the same revision "+
			"show the same output, numbers, timings and ids aside. After that it is not run again, and a return "+
			"whose every test run is such a run is taken as your verdict.")
	return strings.Join(lines, "\n")
}

// GateRunLines renders the test runs an agent gate's step ran, checks, the node checks of that step, in order, each as
// testRunLines renders it. It is empty when there are none.
func GateRunLines(checks []store.NodeCheck) []string {
	lines := make([]string, 0, len(checks)*3)
	for i, check := range checks {
		lines = append(lines, testRunLines(i+1, check)...)
	}
	return lines
}

// testRunLines renders the test run check as the nth of its round: its command and revision, how it ended, and its key
// lines and its stdout and stderr tails, each under its heading when it is not empty.
func testRunLines(n int, check store.NodeCheck) []string {
	lines := []string{
		fmt.Sprintf("Test run %d: %s", n, testRunCommand(check.Argv)),
		"Revision: " + check.Revision,
		testRunEnd(check),
	}
	if len(check.KeyLines) > 0 {
		lines = append(lines, "Key lines:")
		lines = append(lines, check.KeyLines...)
	}
	for _, stream := range []struct{ label, text string }{
		{"Stdout (newest bytes):", check.Stdout}, {"Stderr (newest bytes):", check.Stderr},
	} {
		if strings.TrimSpace(stream.text) != "" {
			lines = append(lines, stream.label, strings.TrimRight(stream.text, "\n"))
		}
	}
	return lines
}

// testRunCommand returns the command of a test run's argv: the command `sh -c` runs, or the argv joined with spaces
// when it is not such an argv.
func testRunCommand(argv []string) string {
	if len(argv) == 3 && argv[0] == testRunShell && argv[1] == "-c" {
		return argv[2]
	}
	return strings.Join(argv, " ")
}

// testRunEnd renders how a test run check ended: that it did not run and why, that it has not ended, that a ruling
// stopped it and why, that it ran past its limit and was killed, or its exit status.
func testRunEnd(check store.NodeCheck) string {
	switch {
	case check.NotRun != "":
		return "Did not run: " + check.NotRun
	case check.State != store.NodeEnded:
		return "Has not ended: it was left running for orreryd's next restart."
	case check.Stopped != "":
		return check.StoppedLine()
	case check.TimedOut:
		return fmt.Sprintf("Ran past its limit of %d seconds and was killed.", check.Limit)
	}
	return fmt.Sprintf("Exit: %d", check.Exit)
}
