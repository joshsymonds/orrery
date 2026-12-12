package enginehost

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/store"
)

// guidanceOwnerText is the owner's guidance file in the tests.
const guidanceOwnerText = "Prefer small, reviewed changes.\n"

// guidancePrompt is the prompt a test's step starts with, which the section is added to.
const guidancePrompt = "Rule on the change."

// guidanceWanted is guidancePrompt with the section the owner's guidance file of the tests adds, as a judging step's
// prompt ends with it: a blank line, the heading, the engine line, a blank line and the file's text.
const guidanceWanted = guidancePrompt + "\n\n## Your owner's priorities\n" + guidanceLine + "\n\n" + guidanceOwnerText

// guidanceLog is the log a fixture's Steps writes to. Its writes are locked, since the Steps' loops log from their own
// goroutines.
type guidanceLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

// Write appends p to the log.
func (l *guidanceLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

// String returns what the log holds.
func (l *guidanceLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// guidanceFixture is a Steps over a real store and writer, with fake sessions. Its judge is a fake claude that answers
// met and writes each call's input to judgeDir, and its logs are written to logs.
type guidanceFixture struct {
	steps    *Steps
	sessions *stepStartSessions
	store    *store.Store
	judgeDir string
	logs     *guidanceLog
}

// newGuidanceFixture returns a fixture whose Steps starts its steps on fake sessions and judges them with its fake
// claude. It is closed at cleanup.
func newGuidanceFixture(t *testing.T) *guidanceFixture {
	t.Helper()
	s, _ := openStore(t)
	writer := NewWriter(WriterConfig{Applier: s})
	startRun(t, writer)
	judgeDir := haikuDir(t)
	logs := &guidanceLog{}
	sessions := &stepStartSessions{writer: writer}
	judge := haikuFake{stdout: stepReadoptMetLine}
	steps := NewSteps(StepsConfig{
		Sessions:     sessions,
		Store:        s,
		Writer:       writer,
		Worktrees:    t.TempDir(),
		Environ:      []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()},
		Logger:       slog.New(slog.NewTextHandler(logs, nil)),
		Haiku:        NewHaiku(HaikuConfig{Claude: haikuWriteFake(t, judgeDir, judge), Environ: haikuEnviron()}),
		GateStateDir: gateShortStateDir(t),
	})
	t.Cleanup(steps.Close)
	return &guidanceFixture{steps: steps, sessions: sessions, store: s, judgeDir: judgeDir, logs: logs}
}

// started returns the step StartStep was called with under id. The test fails if there is none.
func (f *guidanceFixture) started(t *testing.T, id string) StepSession {
	t.Helper()
	f.sessions.mu.Lock()
	defer f.sessions.mu.Unlock()
	for _, step := range f.sessions.started {
		if step.ID == id {
			return step
		}
	}
	t.Fatalf("StartStep was not called for step %s", id)
	return StepSession{}
}

// row returns the stored row of the step under id. The test fails if it cannot be read.
func (f *guidanceFixture) row(t *testing.T, id string) store.StepRow {
	t.Helper()
	row, err := f.steps.Status(t.Context(), id)
	if err != nil {
		t.Fatalf("Status of step %s: %v", id, err)
	}
	return row
}

// guidanceRepo returns a repository with an origin remote whose tracking ref refs/remotes/origin/main holds the commit
// that files add to the base commit, or the base commit itself when files is nil. With record true,
// refs/remotes/origin/HEAD names that tracking ref, so main is origin's recorded default branch.
func guidanceRepo(t *testing.T, files map[string]string, record bool) string {
	t.Helper()
	repo := stepGitTestRepo(t)
	origin := t.TempDir()
	stepGitTestRun(t, origin, "init", "-q", "--bare")
	stepGitTestRun(t, repo, "remote", "add", "origin", origin)
	tip := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	if files != nil {
		tip = guidanceCommit(t, repo, files)
	}
	stepGitTestRun(t, repo, "update-ref", "refs/remotes/origin/main", tip)
	if record {
		stepGitTestRun(t, repo, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	}
	return repo
}

// guidanceCommit returns a commit that holds files over repo's HEAD. It is made on a detached worktree, so repo's own
// checkout stays where it is.
func guidanceCommit(t *testing.T, repo string, files map[string]string) string {
	t.Helper()
	return stepGitTestCommit(t, stepWorktreeTestAddLinked(t, repo), files)
}

// guidanceSymlinkCommit returns a commit over repo's HEAD whose guidance path is a symlink, which a read refuses as
// not a regular file.
func guidanceSymlinkCommit(t *testing.T, repo string) string {
	t.Helper()
	linked := stepWorktreeTestAddLinked(t, repo)
	if err := os.MkdirAll(filepath.Join(linked, ".orrery"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../README", filepath.Join(linked, guidancePath)); err != nil {
		t.Fatal(err)
	}
	stepGitTestRun(t, linked, "add", guidancePath)
	stepGitTestRun(t, linked, "commit", "-q", "-m", "symlink guidance")
	return stepGitTestRun(t, linked, "rev-parse", "HEAD")
}

// guidanceMove points origin's tracking ref of repo at commit, as a fetch does.
func guidanceMove(t *testing.T, repo, commit string) {
	t.Helper()
	stepGitTestRun(t, repo, "update-ref", "refs/remotes/origin/main", commit)
}

// guidanceStart returns a read-only start of repo at revision, under role, with guidancePrompt. It has a purpose, so no
// purpose call is made.
func guidanceStart(repo, revision, role string) StepStart {
	return StepStart{
		Agent:     "reviewer",
		Prompt:    guidancePrompt,
		Schema:    stepLoopSchema,
		Workspace: repo,
		Revision:  revision,
		ReadOnly:  true,
		Role:      role,
		Purpose:   "owner guidance",
		DoneValue: stepLoopDone,
	}
}

// guidanceStartAt starts start on f and checks its session prompt and its stored prompt are both want.
func guidanceStartAt(t *testing.T, f *guidanceFixture, start StepStart, want string) string {
	t.Helper()
	id, err := f.steps.Start(t.Context(), start)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if got := f.started(t, id).Prompt; got != want {
		t.Errorf("session prompt = %q, want %q", got, want)
	}
	if got := f.row(t, id).Prompt; got != want {
		t.Errorf("stored prompt = %q, want %q", got, want)
	}
	return id
}

func TestOwnerGuidance_ExceptionalRulingAtBaseEndsPromptWithSection(t *testing.T) {
	t.Parallel()
	repo := guidanceRepo(t, map[string]string{guidancePath: guidanceOwnerText}, true)
	base := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	f := newGuidanceFixture(t)

	guidanceStartAt(t, f, guidanceStart(repo, base, "exceptional-ruling"), guidanceWanted)
}

func TestOwnerGuidance_TrackingRefWinsOverStepCommit(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		files map[string]string
	}{
		{name: "step commit holds other text", files: map[string]string{guidancePath: "Ship on Fridays.\n"}},
		{name: "step commit holds no file", files: map[string]string{"NOTES": "nothing here\n"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo := guidanceRepo(t, map[string]string{guidancePath: guidanceOwnerText}, true)
			revision := guidanceCommit(t, repo, tc.files)
			f := newGuidanceFixture(t)

			guidanceStartAt(t, f, guidanceStart(repo, revision, "exceptional-ruling"),
				guidanceWanted)
		})
	}
}

func TestOwnerGuidance_MovedTrackingRefReachesNextStepOfEpic(t *testing.T) {
	t.Parallel()
	repo := guidanceRepo(t, map[string]string{guidancePath: "Ship small.\n"}, true)
	f := newGuidanceFixture(t)
	start := guidanceStart(repo, "", "planner")
	start.Epic = "orrery-0668c87/owner-guidance"
	wantFirst := guidancePrompt + "\n\n## Your owner's priorities\n" + guidanceLine + "\n\nShip small.\n"
	first := guidanceStartAt(t, f, start, wantFirst)

	guidanceMove(t, repo, guidanceCommit(t, repo, map[string]string{guidancePath: "Ship boldly.\n"}))
	second, err := f.steps.Start(t.Context(), start)
	if err != nil {
		t.Fatalf("Start of the next step: %v", err)
	}
	want := guidancePrompt + "\n\n## Your owner's priorities\n" + guidanceLine + "\n\nShip boldly.\n"
	if got := f.started(t, second).Prompt; got != want {
		t.Errorf("next step's session prompt = %q, want %q", got, want)
	}
	if got := f.row(t, first).Prompt; !strings.Contains(got, "Ship small.") {
		t.Errorf("first step's stored prompt = %q, want the text it read", got)
	}
}

func TestOwnerGuidance_SectionUnderJudgingRoles(t *testing.T) {
	t.Parallel()
	for _, role := range []string{"planner", "triage", "task-integrator", "a-role-the-engine-does-not-know"} {
		t.Run(role, func(t *testing.T) {
			t.Parallel()
			repo := guidanceRepo(t, map[string]string{guidancePath: guidanceOwnerText}, true)
			f := newGuidanceFixture(t)

			guidanceStartAt(t, f, guidanceStart(repo, "", role), guidanceWanted)
		})
	}
}

func TestOwnerGuidance_NoSectionUnderDoingRoles(t *testing.T) {
	t.Parallel()
	for _, role := range []string{
		"implementer", "agent-node", "release-step", "test-runner", "evidence-gatherer", "",
	} {
		t.Run("role "+role, func(t *testing.T) {
			t.Parallel()
			repo := guidanceRepo(t, map[string]string{guidancePath: guidanceOwnerText}, true)
			f := newGuidanceFixture(t)

			guidanceStartAt(t, f, guidanceStart(repo, "", role), guidancePrompt)
		})
	}
}

func TestOwnerGuidance_NoSectionWithoutGuidance(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		files  map[string]string
		record bool
	}{
		{name: "no file", files: nil, record: true},
		{name: "empty file", files: map[string]string{guidancePath: ""}, record: true},
		{name: "no recorded default branch", files: map[string]string{guidancePath: guidanceOwnerText}, record: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo := guidanceRepo(t, tc.files, tc.record)
			f := newGuidanceFixture(t)

			guidanceStartAt(t, f, guidanceStart(repo, "", "planner"), guidancePrompt)
		})
	}
}

func TestOwnerGuidance_FailedReadIsLoggedAndStartsWithPrompt(t *testing.T) {
	t.Parallel()
	repo := guidanceRepo(t, nil, true)
	symlink := guidanceSymlinkCommit(t, repo)
	guidanceMove(t, repo, symlink)
	f := newGuidanceFixture(t)

	id, err := f.steps.Start(t.Context(), guidanceStart(repo, "", "planner"))
	if err != nil {
		t.Fatalf("Start with an unreadable guidance file: %v", err)
	}
	if got := f.started(t, id).Prompt; got != guidancePrompt {
		t.Errorf("session prompt = %q, want the prompt as given", got)
	}
	if got := f.row(t, id).Prompt; got != guidancePrompt {
		t.Errorf("stored prompt = %q, want the prompt as given", got)
	}
	logged := f.logs.String()
	for _, want := range []string{"level=WARN", "read owner guidance", "step=" + id, "not a regular file"} {
		if !strings.Contains(logged, want) {
			t.Errorf("log does not contain %q:\n%s", want, logged)
		}
	}
}

// guidanceCheckJudgeInput fails the test unless the input the fake judge of dir was called with carries prompt as its
// task and no guidance section.
func guidanceCheckJudgeInput(t *testing.T, dir, prompt string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "stdin"))
	if err != nil {
		t.Fatalf("read the judge's input: %v", err)
	}
	input := string(raw)
	if want := "<task>\n" + prompt + "\n</task>"; !strings.Contains(input, want) {
		t.Errorf("judge input does not carry the step's prompt %q:\n%s", want, input)
	}
	if strings.Contains(input, guidanceOwnerText) || strings.Contains(input, "## Your owner's priorities") {
		t.Errorf("judge input carries the guidance section:\n%s", input)
	}
}

func TestOwnerGuidance_JudgeInputOfStartedStepOmitsSection(t *testing.T) {
	t.Parallel()
	repo := guidanceRepo(t, map[string]string{guidancePath: guidanceOwnerText}, true)
	f := newGuidanceFixture(t)
	id, err := f.steps.Start(t.Context(), guidanceStart(repo, "", "exceptional-ruling"))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	f.started(t, id).Observer.Return(session.TurnEnded{StructuredOutput: json.RawMessage(`{"status":"DONE"}`)})
	waitUntil(t, engineOf(f.steps), "step "+id+" to end", func() bool {
		row, err := f.steps.Status(t.Context(), id)
		return err == nil && row.End != ""
	})

	guidanceCheckJudgeInput(t, f.judgeDir, guidancePrompt)
}

func TestOwnerGuidance_JudgeInputOfReadoptedStepOmitsSection(t *testing.T) {
	t.Parallel()
	repo := guidanceRepo(t, map[string]string{guidancePath: guidanceOwnerText}, true)
	f := newGuidanceFixture(t)
	id, err := f.steps.Start(t.Context(), guidanceStart(repo, "", "exceptional-ruling"))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	row := f.row(t, id)
	if want := guidanceWanted; row.Prompt != want {
		t.Fatalf("stored prompt = %q, want %q", row.Prompt, want)
	}

	run, err := f.steps.readoptRun(t.Context(), row)
	if err != nil {
		t.Fatalf("readoptRun: %v", err)
	}
	met, _, err := run.judgeCall(t.Context(), json.RawMessage(`{"status":"DONE"}`), "", nil, nil)
	if err != nil {
		t.Fatalf("judgeCall of the re-adopted step: %v", err)
	}
	if !met {
		t.Fatal("judgeCall of the re-adopted step found the return unmet, want the fake judge's met")
	}
	guidanceCheckJudgeInput(t, f.judgeDir, guidancePrompt)
}
