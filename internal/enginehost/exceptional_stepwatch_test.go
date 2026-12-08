package enginehost

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
)

// exceptionalStepStore is a StepStore whose only read is CommandRuns. It returns the seeded runs in the repository and with
// the command key it is asked for, in the order they are seeded, which is newest first, up to limit. It returns fail
// instead when fail is set.
type exceptionalStepStore struct {
	StepStore
	runs []store.ProcessRun
	fail error
}

// CommandRuns returns the seeded runs of repository with commandKey, up to limit, or fail.
func (s *exceptionalStepStore) CommandRuns(
	_ context.Context, repository, commandKey string, limit int,
) ([]store.ProcessRun, error) {
	if s.fail != nil {
		return nil, s.fail
	}
	var runs []store.ProcessRun
	for _, run := range s.runs {
		if run.Repository == repository && run.CommandKey == commandKey && len(runs) < limit {
			runs = append(runs, run)
		}
	}
	return runs, nil
}

// exceptionalRunOf returns a finished implementer command run of command in repository and dir, which started started
// after watchEpoch and ran for ran, on machine, with exit and killed.
func exceptionalRunOf(
	repository, command, dir, machine string, started, ran time.Duration, exit int, killed bool,
) store.ProcessRun {
	return store.ProcessRun{
		Kind: store.ProcessRunImplementerCommand, Repository: repository, Command: command,
		CommandKey: store.CommandKey([]string{command}, dir), Workspace: dir,
		Started: watchAt(started), Ended: watchAt(started + ran), RunUsec: ran.Microseconds(),
		Exit: &exit, Killed: &killed, Machine: machine,
	}
}

// exceptionalMonitorInput makes one monitor call of a step configured by cfg, at a clock reading three minutes after its
// start. When input is not empty, the step's Bash call with that input is open from its start, so it has run three
// minutes at the call. It returns the input the monitor was given.
func exceptionalMonitorInput(t *testing.T, cfg stepRunConfig, input string) string {
	t.Helper()
	clock := &watchLoopClock{at: watchEpoch()}
	haiku := watchEvidenceProgressing(1)
	r := watchEvidenceRun(clock, haiku, cfg)
	w := r.watch
	w.event(watchAt(0), session.Started{})
	if input != "" {
		watchEvidenceOpen(w, 0, "a", input)
	}
	clock.set(3 * time.Minute)
	return watchEvidenceCall(t, r, haiku)
}

// A monitor call for a step with an open long `go test ./...` call shows that command's earlier runs in the step's
// repository, newest first, and not another repository's run of it or another command's run.
func TestExceptionalRunChoicesStepWatchCommandHistory(t *testing.T) {
	t.Parallel()
	const dir = "/work/orrery"
	const goTest = "go test ./..."
	fake := &exceptionalStepStore{runs: []store.ProcessRun{
		exceptionalRunOf("orrery", "go vet ./...", dir, "vermissian", -2*time.Minute, time.Minute, 0, false),
		exceptionalRunOf("other", goTest, "/work/other", "other-box", -5*time.Minute, time.Minute, 0, false),
		exceptionalRunOf("orrery", goTest, dir, "vermissian", -10*time.Minute, 2*time.Minute, 0, false),
		exceptionalRunOf("orrery", goTest, dir, "vermissian", -30*time.Minute, 90*time.Second, 1, true),
	}}
	cfg := stepRunConfig{store: fake, dir: dir, grant: grants.Request{Project: "orrery"}}
	input := exceptionalMonitorInput(t, cfg, `{"command":"go test ./..."}`)
	watchLoopWantContains(t, input, "<command_history>\n"+
		`Command "go test ./..." has run 3m0s. Its earlier runs in orrery, newest first:`+"\n"+
		"13m0s ago, kind implementer command: ran 2m0s, exit 0, killed false, on machine vermissian.\n"+
		"33m0s ago, kind implementer command: ran 1m30s, exit 1, killed true, on machine vermissian.\n"+
		"</command_history>")
}

// A monitor call for a long command with no earlier run in the step's repository says it has none.
func TestExceptionalRunChoicesStepWatchNoHistoryForNewCommand(t *testing.T) {
	t.Parallel()
	const dir = "/work/orrery"
	fake := &exceptionalStepStore{runs: []store.ProcessRun{
		exceptionalRunOf("orrery", "go test ./...", dir, "vermissian", -10*time.Minute, 2*time.Minute, 0, false),
		exceptionalRunOf("other", "go build ./...", "/work/other", "other-box", -5*time.Minute, time.Minute, 0, false),
	}}
	cfg := stepRunConfig{store: fake, dir: dir, grant: grants.Request{Project: "orrery"}}
	input := exceptionalMonitorInput(t, cfg, `{"command":"go build ./..."}`)
	want := "<command_history>\nCommand \"go build ./...\" has run 3m0s. It has no earlier run in orrery.\n" +
		"</command_history>"
	watchLoopWantContains(t, input, want)
}

// The history is not available for a step with no store or whose repository is not known yet, and a failed read says why.
// A step with no open long Bash call says so, and a monitor call is still made in each case.
func TestExceptionalRunChoicesStepWatchHistoryWhenUnavailable(t *testing.T) {
	t.Parallel()
	const dir = "/work/orrery"
	grant := grants.Request{Project: "orrery"}
	for _, tc := range []struct {
		name  string
		cfg   stepRunConfig
		input string
		want  string
	}{
		{
			name:  "no store",
			cfg:   stepRunConfig{dir: dir, grant: grant},
			input: `{"command":"go test ./..."}`,
			want:  "The command history is not available: the step has no store.",
		},
		{
			name: "repository not known yet",
			cfg: stepRunConfig{
				store: &exceptionalStepStore{}, dir: dir, grant: grant,
				hostState: func(context.Context) (stepHostState, error) { return stepHostState{}, nil },
			},
			input: `{"command":"go test ./..."}`,
			want:  "The command history is not available: the step's repository is not known yet.",
		},
		{
			name:  "read fails",
			cfg:   stepRunConfig{store: &exceptionalStepStore{fail: errors.New("run history unreachable")}, dir: dir, grant: grant},
			input: `{"command":"go test ./..."}`,
			want: `Command "go test ./..." has run 3m0s. Its earlier runs in orrery could not be read: ` +
				"run history unreachable.",
		},
		{
			name: "no open long Bash call",
			cfg:  stepRunConfig{store: &exceptionalStepStore{}, dir: dir, grant: grant},
			want: "No open main-conversation Bash call has run past 2m0s.",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			input := exceptionalMonitorInput(t, tc.cfg, tc.input)
			watchLoopWantContains(t, input, "<command_history>\n"+tc.want+"\n</command_history>")
		})
	}
}
