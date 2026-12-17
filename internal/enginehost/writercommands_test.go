package enginehost

import (
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestWriterCommandHistory(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newCommandFixture(t, nil, "")
	dir := stepGitTestRepo(t)
	for _, step := range []store.StepAdd{
		{ID: commandCaller, Role: "implementer", Epic: "example", Task: "T1", Workspace: dir},
		{ID: "other", Role: "implementer", Epic: "example", Task: "T2", Workspace: dir},
		{ID: "judge", Role: "orchestrator", Epic: "example", Task: "T1", Workspace: dir},
	} {
		if err := f.st.ApplyEngine(ctx, []store.EngineOp{step}, fixedClock()); err != nil {
			t.Fatal(err)
		}
	}
	access := (&MachineReads{Store: f.st}).SignalAccess(f.st)
	read := func(session, role string) []*v1.SignalDetail {
		t.Helper()
		out, err := access.Metrics(
			ctx,
			SignalScope{Session: session, Role: role, Project: dir},
			&v1.CommandMetricsRequest{Part: "writer"},
		)
		if err != nil {
			t.Fatal(err)
		}
		return out.Details
	}
	add := func() store.CommandRun {
		return f.add([]string{"secret-env"}, []string{"test", "--token", "secret-value"}, dir, dir)
	}
	first := add()
	if rows := read(commandCaller, "implementer"); len(rows) != 1 || !strings.Contains(rows[0].Text, "queued") {
		t.Fatal(rows)
	}
	if rows := read("other", "implementer"); len(rows) != 0 {
		t.Fatal(rows)
	}
	start := func(run store.CommandRun) string {
		t.Helper()
		if err := f.runs.startOf(run, &commandQueue{})(ctx, "grant", "holder"); err != nil {
			t.Fatal(err)
		}
		rows := read(commandCaller, "implementer")
		if len(rows) == 0 || !strings.Contains(rows[0].Text, "running") ||
			strings.Contains(rows[0].String(), "secret-") ||
			rows[0].Source == "" ||
			rows[0].Source == "unknown" {
			t.Fatal(rows)
		}
		return rows[0].Source
	}
	finish := func(run store.CommandRun, state string) {
		t.Helper()
		if err := f.st.RecordCommandEnd(
			ctx,
			run.ID,
			store.CommandEnd{State: state, Exit: 3, Stdout: []byte("secret-output"), Ended: commandTestTime()},
		); err != nil {
			t.Fatal(err)
		}
	}
	initial := start(first)
	finish(first, commandExited)
	second := add()
	stepGitTestWrite(t, dir, "README", "edited\n")
	edited := start(second)
	if initial == edited {
		t.Fatal("queued edit invisible")
	}
	finish(second, commandLost)
	rows := read("judge", "orchestrator")
	if len(rows) != 2 || !strings.Contains(rows[0].Text, "lost") || strings.Contains(rows[0].Text, "exit") ||
		!strings.Contains(rows[1].Text, "exit 3") ||
		strings.Contains(rows[1].String(), "secret-") {
		t.Fatal(rows)
	}
	stepGitTestWrite(t, dir, "fakeclaude.ignored", "irrelevant")
	if start(add()) != edited {
		t.Fatal("ignored file changed source")
	}
	stepGitTestWrite(t, dir, "new file", "first")
	untracked := start(add())
	stepGitTestWrite(t, dir, "new file", "second")
	if untracked == edited || start(add()) == untracked {
		t.Fatal("untracked change invisible")
	}
}

func TestWriterHistoryRestart(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newCommandFixture(t, nil, "")
	dir := stepGitTestRepo(t)
	step := store.StepAdd{ID: commandCaller, Role: "implementer", Epic: "example", Task: "T9", Workspace: dir}
	if err := f.st.ApplyEngine(ctx, []store.EngineOp{step}, fixedClock()); err != nil {
		t.Fatal(err)
	}
	run := f.add([]string{"test"}, []string{"test"}, dir, dir)
	if err := f.runs.startOf(run, &commandQueue{})(ctx, "", ""); err != nil {
		t.Fatal(err)
	}
	before := f.stored(run)
	stepGitTestWrite(t, dir, "README", "after launch")
	restarted := NewCommandRuns(f.runs.cfg)
	if err := restarted.resumeRun(ctx, before); err != nil {
		t.Fatal(err)
	}
	access := (&MachineReads{Store: f.st}).SignalAccess(f.st)
	scope := SignalScope{Session: commandCaller, Role: "implementer", Project: dir}
	q := &v1.CommandMetricsRequest{Part: "writer"}
	out, err := access.Metrics(ctx, scope, q)
	if err != nil || len(out.Details) != 1 {
		t.Fatalf("history %v, %v", out, err)
	}
	got := out.Details[0]
	if before.SourceStamp == "" || got.Source != before.SourceStamp || !strings.HasPrefix(got.Text, "lost ") {
		t.Fatal(got)
	}
	q.Grant = "some-other-grant"
	if _, err = access.Metrics(ctx, scope, q); err == nil {
		t.Fatal("accepted conflicting selector")
	}
	q.Grant = ""
	scope.Role = "reviewer"
	if _, err = access.Metrics(ctx, scope, q); err == nil {
		t.Fatal("accepted unrelated role")
	}
}

func TestConversationCommandSource(t *testing.T) {
	f := newCommandFixture(t, nil, "")
	dir := stepGitTestRepo(t)
	head := strings.TrimSpace(stepGitTestRun(t, dir, "rev-parse", "HEAD"))
	err := f.st.ApplyEngine(
		t.Context(),
		[]store.EngineOp{store.EngineAdd{ID: commandCaller, Host: commandHostName, State: "working", Dir: dir}},
		fixedClock(),
	)
	if err != nil {
		t.Fatal(err)
	}
	sample := func() string {
		t.Helper()
		run := f.add([]string{"/bin/true"}, []string{"/bin/true"}, dir, dir)
		if err := f.runs.startOf(run, &commandQueue{})(t.Context(), "grant", "holder"); err != nil {
			t.Fatal(err)
		}
		return f.stored(run).SourceStamp
	}
	if got := sample(); got != "source HEAD="+head+" dirty=false" {
		t.Errorf("clean %q", got)
	}
	stepGitTestWrite(t, dir, "private-file", "private-content")
	if got := sample(); got != "source HEAD="+head+" dirty=true" {
		t.Errorf("untracked %q", got)
	}
}
