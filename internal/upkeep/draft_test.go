package upkeep_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/upkeep"
)

// draftProject is the project file a drafting prompt must carry: a marker the test looks for in the prompt.
const draftProject = "# orrery-upkeep-draft-project\n[release]\nthen = \"ship it\"\n"

// draftStep is a 32-hex step id a running draft of a readopt test is stored under.
const draftStep = "0123456789abcdef0123456789abcdef"

// fakeSteps stands in for the steps under the pass. It keeps each step the pass starts, and the subscription it makes to
// each step, so a test ends a step by offering its row to that subscription.
type fakeSteps struct {
	mu     sync.Mutex
	starts []enginehost.StepStart
	subs   []*enginehost.StepSubscription
}

func (f *fakeSteps) Start(_ context.Context, start enginehost.StepStart) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts = append(f.starts, start)
	return start.ID, nil
}

func (f *fakeSteps) Subscribe(_ context.Context, ids []string) (*enginehost.StepSubscription, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	sub := enginehost.NewStepSubscription(ids)
	f.subs = append(f.subs, sub)
	return sub, nil
}

// started returns the steps the pass started, oldest first.
func (f *fakeSteps) started() []enginehost.StepStart {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.starts)
}

// subscription returns the subscription the pass made to the i-th step it started.
func (f *fakeSteps) subscription(t *testing.T, i int) *enginehost.StepSubscription {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if i >= len(f.subs) {
		t.Fatalf("subscriptions = %d, want more than %d", len(f.subs), i)
	}
	return f.subs[i]
}

// fakeEpics stands in for the enginehost UpkeepEpics under the pass. Check refuses every contract with lines. Start
// keeps each upkeep epic the pass makes, and when records is set it records the epic's items as UpkeepEpics does.
type fakeEpics struct {
	mu      sync.Mutex
	base    string
	lines   []string
	epic    string
	records *store.Store
	checked []*v1.EpicContract
	starts  []enginehost.UpkeepStart
}

func (f *fakeEpics) Base(context.Context, string) (string, error) {
	return f.base, nil
}

func (f *fakeEpics) Check(_ context.Context, _ string, contract *v1.EpicContract) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.checked = append(f.checked, contract)
	return slices.Clone(f.lines)
}

func (f *fakeEpics) Start(ctx context.Context, start enginehost.UpkeepStart) (string, error) {
	f.mu.Lock()
	f.starts = append(f.starts, start)
	f.mu.Unlock()
	if f.records != nil {
		at := time.Unix(1_700_000_600, 0)
		if err := f.records.RecordUpkeepEpic(
			ctx, f.epic, start.Repository, start.Authorization, start.Items, at,
		); err != nil {
			return "", err
		}
	}
	return f.epic, nil
}

// upkeepStarts returns the upkeep epics the fake made, oldest first.
func (f *fakeEpics) upkeepStarts() []enginehost.UpkeepStart {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.starts)
}

// checkedTitles returns the title of each contract Check was asked about, oldest first.
func (f *fakeEpics) checkedTitles() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	titles := make([]string, 0, len(f.checked))
	for _, contract := range f.checked {
		titles = append(titles, contract.GetTitle())
	}
	return titles
}

// gitRun runs git with args in dir and returns its stdout, failing the test when git fails.
func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v in %s: %v", args, dir, err)
	}
	return string(out)
}

// draftRepo makes a git repository whose one commit holds draftProject as .orrery/project.toml. It returns the
// repository's path and that commit.
func draftRepo(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	gitRun(t, dir, "init", "-q")
	if err := os.Mkdir(filepath.Join(dir, ".orrery"), 0o700); err != nil {
		t.Fatalf("make .orrery: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".orrery", "project.toml"), []byte(draftProject), 0o600); err != nil {
		t.Fatalf("write project.toml: %v", err)
	}
	gitRun(t, dir, "add", ".")
	gitRun(t, dir, "-c", "user.name=orrery", "-c", "user.email=orrery@example.com", "-c", "commit.gpgsign=false",
		"commit", "-q", "-m", "project")
	return dir, strings.TrimSpace(gitRun(t, dir, "rev-parse", "HEAD"))
}

// roleEnv returns the environment a drafting pass reads its role file through. The role file names planner's agent, and
// names no upkeep agent, so a drafting step runs under the planner's.
func roleEnv(t *testing.T) func(string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "orrery"), 0o700); err != nil {
		t.Fatalf("make role directory: %v", err)
	}
	path := filepath.Join(dir, "orrery", "roles.toml")
	if err := os.WriteFile(path, []byte("planner = \"drafter-test\"\n"), 0o600); err != nil {
		t.Fatalf("write role file: %v", err)
	}
	return func(key string) string {
		if key == "XDG_CONFIG_HOME" {
			return dir
		}
		return ""
	}
}

// grantFor grants repository the upkeep authorization the drafting tests run under, and returns it.
func grantFor(t *testing.T, s *store.Store, repository string) store.UpkeepAuthorization {
	t.Helper()
	auth, err := s.GrantUpkeep(t.Context(), repository, "Keep the ledger clear", time.Unix(1_700_000_400, 0))
	if err != nil {
		t.Fatalf("GrantUpkeep %s: %v", repository, err)
	}
	return auth
}

// newDraftPass returns the drafting pass over s, steps and epics, reading its role file through roleEnv and its clock
// from clk.
func newDraftPass(t *testing.T, s *store.Store, steps *fakeSteps, epics *fakeEpics, clk *fakeClock) *upkeep.Pass {
	t.Helper()
	return upkeep.NewPass(upkeep.PassConfig{
		Store: s, Steps: steps, Epics: epics, Getenv: roleEnv(t), Now: clk.now,
	})
}

// contractReturn returns a done return that drafts an epic titled "Upkeep fix", fixing items.
func contractReturn(t *testing.T, items ...int64) string {
	t.Helper()
	value, err := json.Marshal(map[string]any{
		"status":    "done",
		"contract":  map[string]any{"title": "Upkeep fix"},
		"items":     items,
		"set_aside": []any{},
	})
	if err != nil {
		t.Fatalf("encode return: %v", err)
	}
	return string(value)
}

// endRow returns the row of step as it ends with end and result.
func endRow(step, end, result, reason string) store.StepRow {
	return store.StepRow{ID: step, End: end, Result: result, Reason: reason}
}

// TestUpkeepDriverStartsEpic_StartsOneDraft checks that a live grant with open items starts exactly one read-only drafting
// step, whose prompt holds each open item with its occurrences and the repository's project file, and that the draft
// holds the slot while it runs.
func TestUpkeepDriverStartsEpic_StartsOneDraft(t *testing.T) {
	repo, base := draftRepo(t)
	s, _ := openNoticeStore(t)
	clk := &fakeClock{at: time.Unix(1_700_000_500, 0)}
	grantFor(t, s, repo)
	createLedger(t, s, repo)
	recordFailure(t, s, "TestAlpha", "gate-alpha", 1_700_000_100)
	recordFailure(t, s, "TestAlpha", "gate-alpha-again", 1_700_000_200)
	recordFailure(t, s, "TestBeta", "gate-beta", 1_700_000_300)
	ids := itemIDs(t, s, repo)
	steps := &fakeSteps{}
	epics := &fakeEpics{base: base}
	pass := newDraftPass(t, s, steps, epics, clk)

	pass.Once(t.Context())

	started := steps.started()
	if len(started) != 1 {
		t.Fatalf("drafting steps started = %d, want exactly 1", len(started))
	}
	start := started[0]
	if !start.ReadOnly {
		t.Errorf("drafting step is not read-only")
	}
	if start.Workspace != repo || start.Revision != base {
		t.Errorf("drafting step runs in %s at %s, want %s at %s", start.Workspace, start.Revision, repo, base)
	}
	if start.Schema != upkeep.DraftSchema {
		t.Errorf("drafting step schema is not the drafting schema")
	}
	if start.Agent != "drafter-test" {
		t.Errorf("drafting step agent = %q, want the planner's agent drafter-test", start.Agent)
	}
	if len(start.ID) != 32 {
		t.Errorf("drafting step id %q is not 32 hex digits", start.ID)
	}
	for _, name := range []string{"TestAlpha", "TestBeta"} {
		want := fmt.Sprintf("### Item %d", ids[name])
		if !strings.Contains(start.Prompt, want) {
			t.Errorf("prompt does not list %s as %q", name, want)
		}
	}
	for _, want := range []string{
		"2 occurrences", "key lines of gate-alpha", "key lines of gate-alpha-again", "key lines of gate-beta",
		"Fix each item at its cause", draftProject,
	} {
		if !strings.Contains(start.Prompt, want) {
			t.Errorf("prompt does not carry %q", want)
		}
	}
	if start.ReturnCheck == nil {
		t.Errorf("drafting step has no return check")
	}

	pass.Once(t.Context())
	if n := len(steps.started()); n != 1 {
		t.Errorf("drafting steps started = %d after a second pass, want 1 while the draft runs", n)
	}
}

// TestUpkeepDriverStartsEpic_NoStepWithoutGrantItemsOrSlot checks that no drafting step starts with no live grant, with no
// open item, or with the repository's slot held by a running draft.
func TestUpkeepDriverStartsEpic_NoStepWithoutGrantItemsOrSlot(t *testing.T) {
	t.Run("no grant", func(t *testing.T) {
		s, _ := openNoticeStore(t)
		repo := t.TempDir()
		createLedger(t, s, repo)
		recordFailure(t, s, "TestAlpha", "gate-alpha", 1_700_000_100)
		steps := &fakeSteps{}
		pass := newDraftPass(t, s, steps, &fakeEpics{}, &fakeClock{at: time.Unix(1_700_000_500, 0)})

		pass.Once(t.Context())

		if n := len(steps.started()); n != 0 {
			t.Errorf("drafting steps started = %d with no grant, want 0", n)
		}
	})
	t.Run("no open item", func(t *testing.T) {
		repo, base := draftRepo(t)
		s, _ := openNoticeStore(t)
		grantFor(t, s, repo)
		createLedger(t, s, repo)
		steps := &fakeSteps{}
		pass := newDraftPass(t, s, steps, &fakeEpics{base: base}, &fakeClock{at: time.Unix(1_700_000_500, 0)})

		pass.Once(t.Context())

		if n := len(steps.started()); n != 0 {
			t.Errorf("drafting steps started = %d with no open item, want 0", n)
		}
	})
	t.Run("slot held", func(t *testing.T) {
		repo, base := draftRepo(t)
		s, _ := openNoticeStore(t)
		auth := grantFor(t, s, repo)
		createLedger(t, s, repo)
		recordFailure(t, s, "TestAlpha", "gate-alpha", 1_700_000_100)
		clk := &fakeClock{at: time.Unix(1_700_000_500, 0)}
		if err := s.StartUpkeepDraft(t.Context(), store.UpkeepDraft{
			Step: draftStep, Repository: repo, Authorization: auth.ID, Mark: "1:1", Started: clk.now(),
		}); err != nil {
			t.Fatalf("StartUpkeepDraft: %v", err)
		}
		steps := &fakeSteps{}
		pass := newDraftPass(t, s, steps, &fakeEpics{base: base}, clk)

		pass.Once(t.Context())

		if n := len(steps.started()); n != 0 {
			t.Errorf("drafting steps started = %d with the slot held, want 0", n)
		}
	})
}

// TestUpkeepDriverStartsEpic_ReturnCheckRunsProposeChecks checks that the return check of a drafting step runs the
// contract's propose checks, so a refused contract's lines are the step's return check failure, and that an item the
// step was not offered is a line too.
func TestUpkeepDriverStartsEpic_ReturnCheckRunsProposeChecks(t *testing.T) {
	repo, base := draftRepo(t)
	s, _ := openNoticeStore(t)
	grantFor(t, s, repo)
	createLedger(t, s, repo)
	recordFailure(t, s, "TestAlpha", "gate-alpha", 1_700_000_100)
	id := itemIDs(t, s, repo)["TestAlpha"]
	steps := &fakeSteps{}
	refusal := "checks: the check does not run"
	epics := &fakeEpics{base: base, lines: []string{refusal}}
	pass := newDraftPass(t, s, steps, epics, &fakeClock{at: time.Unix(1_700_000_500, 0)})
	pass.Once(t.Context())
	started := steps.started()
	if len(started) != 1 || started[0].ReturnCheck == nil {
		t.Fatalf("want one drafting step with a return check, got %d", len(started))
	}
	check := started[0].ReturnCheck

	got := check(json.RawMessage(contractReturn(t, id)))
	if !slices.Equal(got, []string{refusal}) {
		t.Errorf("return check lines = %q, want the refused contract's lines %q", got, []string{refusal})
	}
	if titles := epics.checkedTitles(); !slices.Equal(titles, []string{"Upkeep fix"}) {
		t.Errorf("Check was asked about contracts %q, want the returned contract", titles)
	}

	got = check(json.RawMessage(contractReturn(t, id, 999)))
	if len(got) != 2 || !strings.Contains(got[0], "item 999") || got[1] != refusal {
		t.Errorf("return check lines with an item not offered = %q, want its line then the refusal", got)
	}
}

// TestUpkeepDriverStartsEpic_FailedDraftWaitsForLedger checks that a draft whose step ends with no passing contract is
// recorded failed with why, that a notice names it, and that no new step starts until the ledger mark moves.
func TestUpkeepDriverStartsEpic_FailedDraftWaitsForLedger(t *testing.T) {
	repo, base := draftRepo(t)
	s, _ := openNoticeStore(t)
	grantFor(t, s, repo)
	createLedger(t, s, repo)
	recordFailure(t, s, "TestAlpha", "gate-alpha", 1_700_000_100)
	steps := &fakeSteps{}
	pass := newDraftPass(t, s, steps, &fakeEpics{base: base}, &fakeClock{at: time.Unix(1_700_000_500, 0)})
	pass.Once(t.Context())
	started := steps.started()
	if len(started) != 1 {
		t.Fatalf("drafting steps started = %d, want 1", len(started))
	}
	const why = "the step's loop stopped it"

	steps.subscription(t, 0).Offer(endRow(started[0].ID, "failed", "", why))
	pass.Wait()

	last, ok, err := s.LastUpkeepDraft(t.Context(), repo)
	if err != nil || !ok {
		t.Fatalf("LastUpkeepDraft = %v, %v; want the draft", ok, err)
	}
	if last.Outcome != store.UpkeepDraftFailed || !strings.Contains(last.Why, why) {
		t.Errorf("draft outcome %q why %q, want failed naming %q", last.Outcome, last.Why, why)
	}
	notices, err := s.UpkeepNotices(t.Context())
	if err != nil {
		t.Fatalf("UpkeepNotices: %v", err)
	}
	var notified bool
	for _, notice := range notices {
		if notice.Kind == store.UpkeepNoticeDraftFailed && strings.Contains(notice.Text, why) {
			notified = true
		}
	}
	if !notified {
		t.Errorf("no draft_failed notice names %q in %+v", why, notices)
	}

	pass.Once(t.Context())
	if n := len(steps.started()); n != 1 {
		t.Errorf("drafting steps started = %d at the same mark, want 1", n)
	}

	recordFailure(t, s, "TestAlpha", "gate-alpha-again", 1_700_000_200)
	pass.Once(t.Context())
	if n := len(steps.started()); n != 2 {
		t.Errorf("drafting steps started = %d after the mark moved, want 2", n)
	}
}

// TestUpkeepDriverStartsEpic_RevokedDuringDraftStoresNothing checks that a passing return whose grant was revoked while
// the step ran stores no epic, ends the draft none, and names the revoke.
func TestUpkeepDriverStartsEpic_RevokedDuringDraftStoresNothing(t *testing.T) {
	repo, base := draftRepo(t)
	s, _ := openNoticeStore(t)
	grantFor(t, s, repo)
	createLedger(t, s, repo)
	recordFailure(t, s, "TestAlpha", "gate-alpha", 1_700_000_100)
	id := itemIDs(t, s, repo)["TestAlpha"]
	steps := &fakeSteps{}
	epics := &fakeEpics{base: base, epic: noticeEpic}
	clk := &fakeClock{at: time.Unix(1_700_000_500, 0)}
	pass := newDraftPass(t, s, steps, epics, clk)
	pass.Once(t.Context())
	started := steps.started()
	if len(started) != 1 {
		t.Fatalf("drafting steps started = %d, want 1", len(started))
	}
	const words = "stop upkeep now"
	if _, err := s.RevokeUpkeep(t.Context(), repo, words, clk.now()); err != nil {
		t.Fatalf("RevokeUpkeep: %v", err)
	}

	steps.subscription(t, 0).Offer(endRow(started[0].ID, "done", contractReturn(t, id), ""))
	pass.Wait()

	if n := len(epics.upkeepStarts()); n != 0 {
		t.Errorf("upkeep epics started = %d after a revoke, want 0", n)
	}
	last, ok, err := s.LastUpkeepDraft(t.Context(), repo)
	if err != nil || !ok {
		t.Fatalf("LastUpkeepDraft = %v, %v; want the draft", ok, err)
	}
	if last.Outcome != store.UpkeepDraftNone || !strings.Contains(last.Why, words) {
		t.Errorf("draft outcome %q why %q, want none naming the revoke %q", last.Outcome, last.Why, words)
	}
	authorizations, err := s.UpkeepAuthorizations(t.Context())
	if err != nil {
		t.Fatalf("UpkeepAuthorizations: %v", err)
	}
	for _, authorization := range authorizations {
		if len(authorization.Epics) != 0 {
			t.Errorf("authorization %d holds epics %+v after a revoke, want none",
				authorization.ID, authorization.Epics)
		}
	}
}

// TestUpkeepDriverStartsEpic_PassingReturnCreatesEpic checks that a passing return makes its upkeep epic: Start gets the
// contract, the authorization's id and words and the returned items, and the items become fixing.
func TestUpkeepDriverStartsEpic_PassingReturnCreatesEpic(t *testing.T) {
	repo, base := draftRepo(t)
	s, _ := openNoticeStore(t)
	auth := grantFor(t, s, repo)
	createLedger(t, s, repo)
	recordFailure(t, s, "TestAlpha", "gate-alpha", 1_700_000_100)
	id := itemIDs(t, s, repo)["TestAlpha"]
	steps := &fakeSteps{}
	epics := &fakeEpics{base: base, epic: noticeEpic, records: s}
	pass := newDraftPass(t, s, steps, epics, &fakeClock{at: time.Unix(1_700_000_500, 0)})
	pass.Once(t.Context())
	started := steps.started()
	if len(started) != 1 {
		t.Fatalf("drafting steps started = %d, want 1", len(started))
	}

	steps.subscription(t, 0).Offer(endRow(started[0].ID, "done", contractReturn(t, id), ""))
	pass.Wait()

	starts := epics.upkeepStarts()
	if len(starts) != 1 {
		t.Fatalf("upkeep epics started = %d, want 1", len(starts))
	}
	got := starts[0]
	if got.Repository != repo || got.Authorization != auth.ID || got.Words != auth.Words {
		t.Errorf("Start under %s, authorization %d, words %q; want %s, %d, %q",
			got.Repository, got.Authorization, got.Words, repo, auth.ID, auth.Words)
	}
	if got.Contract.GetTitle() != "Upkeep fix" {
		t.Errorf("Start contract title = %q, want the returned contract", got.Contract.GetTitle())
	}
	if !slices.Equal(got.Items, []int64{id}) {
		t.Errorf("Start items = %v, want %v", got.Items, []int64{id})
	}
	item, _, err := s.FailureItemOccurrences(t.Context(), id)
	if err != nil {
		t.Fatalf("FailureItemOccurrences: %v", err)
	}
	if item.State != store.FailureFixing {
		t.Errorf("item %d state = %s, want fixing", id, item.State)
	}
	last, ok, err := s.LastUpkeepDraft(t.Context(), repo)
	if err != nil || !ok || last.Outcome != store.UpkeepDraftStarted {
		t.Errorf("last draft = %+v, %v, %v; want outcome started", last, ok, err)
	}
}

// TestUpkeepDriverStartsEpic_ReadoptRestoresCheck checks that a drafting step re-adopted after a restart gets its return
// check back, over the items its running draft was offered, and that a step with no running draft is an error.
func TestUpkeepDriverStartsEpic_ReadoptRestoresCheck(t *testing.T) {
	repo, _ := draftRepo(t)
	s, _ := openNoticeStore(t)
	auth := grantFor(t, s, repo)
	createLedger(t, s, repo)
	recordFailure(t, s, "TestAlpha", "gate-alpha", 1_700_000_100)
	id := itemIDs(t, s, repo)["TestAlpha"]
	clk := &fakeClock{at: time.Unix(1_700_000_500, 0)}
	if err := s.StartUpkeepDraft(t.Context(), store.UpkeepDraft{
		Step: draftStep, Repository: repo, Authorization: auth.ID, Mark: fmt.Sprintf("%d:1", id), Started: clk.now(),
	}); err != nil {
		t.Fatalf("StartUpkeepDraft: %v", err)
	}
	refusal := "checks: the check does not run"
	epics := &fakeEpics{lines: []string{refusal}}

	check, err := upkeep.ReadoptCheck(s, epics)(t.Context(), store.StepRow{ID: draftStep, Schema: upkeep.DraftSchema})
	if err != nil || check == nil {
		t.Fatalf("ReadoptCheck = %v, %v; want a check", check != nil, err)
	}
	got := check(json.RawMessage(contractReturn(t, id)))
	if !slices.Equal(got, []string{refusal}) {
		t.Errorf("readopted check lines = %q, want %q", got, []string{refusal})
	}
	got = check(json.RawMessage(contractReturn(t, 999)))
	if len(got) != 2 || !strings.Contains(got[0], "item 999") {
		t.Errorf("readopted check lines for an item not offered = %q, want the item's line", got)
	}

	if _, err = upkeep.ReadoptCheck(s, epics)(
		t.Context(), store.StepRow{ID: "fedcba9876543210fedcba9876543210", Schema: upkeep.DraftSchema},
	); err == nil {
		t.Errorf("ReadoptCheck of a step with no running draft = nil error, want one")
	}
}
