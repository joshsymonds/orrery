package stage

import (
	"fmt"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// researchController is the orrery name of the controller in the research-at tests.
const researchController = "controller"

// researchQuestion is the question the research-at tests ask.
const researchQuestion = "Does Foo call Bar?"

// researchRepos is the git world of a research-at test, on this machine: seed, the repository origin was cloned from,
// in which origin's later commits are made; origin, a bare repository whose main holds the seed's commits; and repo,
// the controller's clone of origin, which the research names.
type researchRepos struct {
	seed, origin, repo string
}

// newResearchRepos returns a git world whose seed holds one commit on main, with origin cloned from it and repo cloned
// from origin.
func newResearchRepos(t *testing.T) researchRepos {
	t.Helper()
	dir := t.TempDir()
	repos := researchRepos{
		seed: filepath.Join(dir, "seed"), origin: filepath.Join(dir, "origin.git"), repo: filepath.Join(dir, "repo"),
	}
	gitOn(t, dir, "init", "-q", "--initial-branch=main", "seed")
	commitOn(t, repos.seed, "first")
	gitOn(t, dir, "clone", "-q", "--bare", repos.seed, "origin.git")
	gitOn(t, dir, "clone", "-q", repos.origin, "repo")
	return repos
}

// commitOn makes an empty commit with message in the checkout at dir, by an invented author, and returns the commit.
func commitOn(t *testing.T, dir, message string) string {
	t.Helper()
	gitOn(t, dir, "-c", "user.name=example-author", "-c", "user.email=author@example.test",
		"-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", message)
	return gitOn(t, dir, "rev-parse", "HEAD")
}

// advanceOrigin makes n commits on origin's main and fetches them into repo, so that repo's origin/main is n commits
// past the commit repo has checked out.
func (r researchRepos) advanceOrigin(t *testing.T, n int) {
	t.Helper()
	for i := range n {
		commitOn(t, r.seed, fmt.Sprintf("origin commit %d", i+1))
	}
	gitOn(t, r.seed, "push", "-q", r.origin, "main")
	gitOn(t, r.repo, "fetch", "-q", "origin")
}

// worktree adds a worktree of repo on a new branch named branch, in a directory of its own, makes one commit there, and
// returns the worktree's top as git names it.
func (r researchRepos) worktree(t *testing.T, branch string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), branch)
	gitOn(t, r.repo, "worktree", "add", "-q", "-b", branch, dir)
	commitOn(t, dir, "work on "+branch)
	return gitOn(t, dir, "rev-parse", "--show-toplevel")
}

// researchAtFixture is a Stage service over a store that holds the design stageDesign, whose working conversation is
// conversation-one, with this machine as the controller's host, a fake starter that records the starts the service
// makes, and a git world.
type researchAtFixture struct {
	service *Service
	store   *store.Store
	starter *fakeStarter
	repos   researchRepos
}

// newResearchAtFixture returns a research-at fixture whose store holds the design stageDesign and no sessions.
func newResearchAtFixture(t *testing.T) researchAtFixture {
	t.Helper()
	s := openStageStore(t)
	if err := s.CreateDesign(t.Context(), store.Design{
		ID: stageDesign, Title: "Design one", Conversation: "conversation-one", Created: stageResearchNow(),
	}); err != nil {
		t.Fatalf("CreateDesign: %v", err)
	}
	starter := &fakeStarter{store: s}
	service := NewService(Config{
		Store: s, Steps: starter, Now: stageResearchNow, Getenv: stageRoleHome(t, "scout", "test_runner"),
		Hosts: hostexec.Map{researchController: hostexec.NewLocal()}, Controller: researchController,
	})
	return researchAtFixture{service: service, store: s, starter: starter, repos: newResearchRepos(t)}
}

// addSession stores the headless session id, working in dir on the controller.
func (fx researchAtFixture) addSession(t *testing.T, id, dir string) {
	t.Helper()
	addEngineSession(t, fx.store, id, dir, researchController)
}

// addEngineSession stores the headless session id in s, working in dir on host.
func addEngineSession(t *testing.T, s *store.Store, id, dir, host string) {
	t.Helper()
	add := store.EngineAdd{ID: id, Dir: dir, Host: host, State: "idle", Kind: store.KindEngine}
	if err := s.ApplyEngine(t.Context(), []store.EngineOp{add}, stageResearchNow()); err != nil {
		t.Fatalf("ApplyEngine: %v", err)
	}
}

// research asks researchQuestion about repository at revision for stageDesign, and returns the start the service made
// and the design step it stored.
func (fx researchAtFixture) research(
	t *testing.T, repository, revision string,
) (enginehost.StepStart, store.DesignStep) {
	t.Helper()
	reply, err := fx.service.Research(t.Context(), connect.NewRequest(&v1.ResearchRequest{
		Design: stageDesign, Repository: repository, Revision: revision, Question: researchQuestion,
	}))
	if err != nil {
		t.Fatalf("Research: %v", err)
	}
	rows, err := fx.store.DesignSteps(t.Context(), stageDesign)
	if err != nil {
		t.Fatalf("DesignSteps: %v", err)
	}
	if len(fx.starter.starts) != 1 || len(rows) != 1 || rows[0].Step != reply.Msg.GetStep().GetStep() {
		t.Fatalf("starts %+v and design steps %+v, want one of each, of step %s", fx.starter.starts, rows,
			reply.Msg.GetStep().GetStep())
	}
	return fx.starter.starts[0], rows[0]
}

// wantRead checks that start runs in workspace at revision, that row stores revision, and that the start's prompt holds
// checkout as its Checkout section.
func wantRead(t *testing.T, start enginehost.StepStart, row store.DesignStep, workspace, revision, checkout string) {
	t.Helper()
	if start.Workspace != workspace || start.Revision != revision {
		t.Errorf("start in %q at %q, want in %q at %q", start.Workspace, start.Revision, workspace, revision)
	}
	if row.Revision != revision {
		t.Errorf("design step stores revision %q, want %q", row.Revision, revision)
	}
	if want := scoutPrompt(checkout, researchQuestion); start.Prompt != want {
		t.Errorf("prompt =\n%s\nwant\n%s", start.Prompt, want)
	}
}

// TestResearchAtEmptyRevisionReadsTheConversationsCheckout checks that an empty revision reads the commit checked out
// in the worktree the design's working conversation works in, which is two commits behind origin's main and one ahead
// of it; that the step's worktree is cut from that checkout; that the stored step names the commit; that the prompt
// says where the commit came from and how far behind origin's default branch it is; and that nothing in either
// checkout moved.
func TestResearchAtEmptyRevisionReadsTheConversationsCheckout(t *testing.T) {
	t.Parallel()
	fx := newResearchAtFixture(t)
	work := fx.repos.worktree(t, "design-work")
	fx.repos.advanceOrigin(t, 2)
	fx.addSession(t, "conversation-one", work)
	commit := gitOn(t, work, "rev-parse", "HEAD")
	head := gitOn(t, fx.repos.repo, "rev-parse", "HEAD")

	start, row := fx.research(t, fx.repos.repo, "")

	wantRead(t, start, row, work, commit, fmt.Sprintf(
		"Your working directory is a temporary worktree at commit %s: HEAD of %s on host controller, the checkout "+
			"the design's working conversation, session conversation-one, works in. It is 2 commits behind main, "+
			"origin's default branch, and 1 commit ahead of it, counted against refs/remotes/origin/main as %s last "+
			"fetched it.", commit, work, work))
	if row.Repository != fx.repos.repo {
		t.Errorf("design step stores repository %q, want the requested %q", row.Repository, fx.repos.repo)
	}
	if got := gitOn(t, fx.repos.repo, "rev-parse", "HEAD"); got != head {
		t.Errorf("HEAD of the requested repository = %s after the start, want %s", got, head)
	}
	if got := gitOn(t, work, "symbolic-ref", "HEAD"); got != "refs/heads/design-work" {
		t.Errorf("the conversation's checkout is on %s after the start, want refs/heads/design-work", got)
	}
}

// TestResearchAtEmptyRevisionReadsTheContinuedConversation checks that once the owner's Continue has made a new
// session the design's working conversation, an empty revision reads the checkout that session works in.
func TestResearchAtEmptyRevisionReadsTheContinuedConversation(t *testing.T) {
	t.Parallel()
	fx := newResearchAtFixture(t)
	first := fx.repos.worktree(t, "first-work")
	second := fx.repos.worktree(t, "second-work")
	fx.addSession(t, "conversation-one", first)
	fx.addSession(t, "conversation-two", second)
	if err := fx.store.ContinueDesign(t.Context(), stageDesign, "conversation-two", stageResearchNow()); err != nil {
		t.Fatalf("ContinueDesign: %v", err)
	}
	commit := gitOn(t, second, "rev-parse", "HEAD")

	start, row := fx.research(t, fx.repos.repo, "")

	wantRead(t, start, row, second, commit, fmt.Sprintf(
		"Your working directory is a temporary worktree at commit %s: HEAD of %s on host controller, the checkout "+
			"the design's working conversation, session conversation-two, works in. It is 0 commits behind main, "+
			"origin's default branch, and 1 commit ahead of it, counted against refs/remotes/origin/main as %s last "+
			"fetched it.", commit, second, second))
}

// TestResearchAtOtherRepositoryReadsThatRepositorysHead checks that when the design's working conversation works in a
// checkout of another repository, an empty revision reads HEAD of the requested repository's checkout on the design's
// host, and the prompt says why the conversation's checkout was not read.
func TestResearchAtOtherRepositoryReadsThatRepositorysHead(t *testing.T) {
	t.Parallel()
	fx := newResearchAtFixture(t)
	other := newResearchRepos(t)
	fx.addSession(t, "conversation-one", other.repo)
	otherTop := gitOn(t, other.repo, "rev-parse", "--show-toplevel")
	head := gitOn(t, fx.repos.repo, "rev-parse", "HEAD")

	start, row := fx.research(t, fx.repos.repo, "")

	wantRead(t, start, row, fx.repos.repo, head, fmt.Sprintf(
		"Your working directory is a temporary worktree at commit %s: HEAD of %s on host controller, the design's "+
			"host's checkout of %s. The checkout the design's working conversation works in was not read: its "+
			"checkout %s on host controller is of another repository than %s: they share no git directory and no "+
			"origin. It is 0 commits behind main, origin's default branch, and 0 commits ahead of it, counted against "+
			"refs/remotes/origin/main as %s last fetched it.",
		head, fx.repos.repo, fx.repos.repo, otherTop, fx.repos.repo, fx.repos.repo))
}

// TestResearchAtSeparateCloneOfTheOriginIsTheSameRepository checks that a conversation working in a clone of the
// requested repository's origin, which shares no git directory with it, is read: its commit, which only that clone
// holds, is what the step reads, from that clone.
func TestResearchAtSeparateCloneOfTheOriginIsTheSameRepository(t *testing.T) {
	t.Parallel()
	fx := newResearchAtFixture(t)
	parent := t.TempDir()
	gitOn(t, parent, "clone", "-q", fx.repos.origin, "clone")
	clone := gitOn(t, filepath.Join(parent, "clone"), "rev-parse", "--show-toplevel")
	commit := commitOn(t, clone, "work only the clone holds")
	fx.addSession(t, "conversation-one", clone)

	start, row := fx.research(t, fx.repos.repo, "")

	wantRead(t, start, row, clone, commit, fmt.Sprintf(
		"Your working directory is a temporary worktree at commit %s: HEAD of %s on host controller, the checkout "+
			"the design's working conversation, session conversation-one, works in. It is 0 commits behind main, "+
			"origin's default branch, and 1 commit ahead of it, counted against refs/remotes/origin/main as %s last "+
			"fetched it.", commit, clone, clone))
}

// TestResearchAtSaysWhenOriginCannotBeRead checks that a repository with no origin, whose worktree the conversation
// works in, is read at that worktree's commit, and that the prompt says how far behind origin's default branch it is
// cannot be read, and why.
func TestResearchAtSaysWhenOriginCannotBeRead(t *testing.T) {
	t.Parallel()
	fx := newResearchAtFixture(t)
	parent := t.TempDir()
	gitOn(t, parent, "init", "-q", "--initial-branch=main", "lone")
	lone := filepath.Join(parent, "lone")
	commitOn(t, lone, "first")
	dir := filepath.Join(t.TempDir(), "lone-work")
	gitOn(t, lone, "worktree", "add", "-q", "-b", "lone-work", dir)
	commit := commitOn(t, dir, "lone work")
	work := gitOn(t, dir, "rev-parse", "--show-toplevel")
	fx.addSession(t, "conversation-one", work)

	start, row := fx.research(t, lone, "")

	wantRead(t, start, row, work, commit, fmt.Sprintf(
		"Your working directory is a temporary worktree at commit %s: HEAD of %s on host controller, the checkout "+
			"the design's working conversation, session conversation-one, works in. How far it is behind origin's "+
			"default branch cannot be read: %s has no origin.", commit, work, work))
}

// TestResearchAtConversationWithNoDirectoryReadsTheRepositorysHead checks that a working conversation with no sessions
// row has no checkout to read, so an empty revision reads HEAD of the requested repository's checkout, and the prompt
// says so.
func TestResearchAtConversationWithNoDirectoryReadsTheRepositorysHead(t *testing.T) {
	t.Parallel()
	fx := newResearchAtFixture(t)
	head := gitOn(t, fx.repos.repo, "rev-parse", "HEAD")

	start, row := fx.research(t, fx.repos.repo, "")

	wantRead(t, start, row, fx.repos.repo, head, fmt.Sprintf(
		"Your working directory is a temporary worktree at commit %s: HEAD of %s on host controller, the design's "+
			"host's checkout of %s. The checkout the design's working conversation works in was not read: its session "+
			"conversation-one records no working directory. It is 0 commits behind main, origin's default branch, and "+
			"0 commits ahead of it, counted against refs/remotes/origin/main as %s last fetched it.",
		head, fx.repos.repo, fx.repos.repo, fx.repos.repo))
}

// TestResearchAtExplicitRevisionIsUsedAsGiven checks that a revision the research names is read as given, in the
// requested repository's checkout, whatever the working conversation's checkout holds, and that the prompt says how far
// it is behind origin's default branch.
func TestResearchAtExplicitRevisionIsUsedAsGiven(t *testing.T) {
	t.Parallel()
	fx := newResearchAtFixture(t)
	fx.addSession(t, "conversation-one", fx.repos.worktree(t, "design-work"))
	fx.repos.advanceOrigin(t, 1)

	start, row := fx.research(t, fx.repos.repo, "main")

	pinned := gitOn(t, fx.repos.repo, "rev-parse", "main")
	commitOn(t, fx.repos.repo, "later work")
	wantRead(t, start, row, fx.repos.repo, pinned, fmt.Sprintf(
		"Your working directory is a temporary worktree at revision main of %s on host controller, the revision the "+
			"research named. It is 1 commit behind main, origin's default branch, and 0 commits ahead of it, counted "+
			"against refs/remotes/origin/main as %s last fetched it.", fx.repos.repo, fx.repos.repo))
}

func TestReproductionPinsExplicitRevision(t *testing.T) {
	t.Parallel()
	fx := newResearchAtFixture(t)
	pinned := gitOn(t, fx.repos.repo, "rev-parse", "main")
	reply, err := fx.service.Reproduce(t.Context(), connect.NewRequest(&v1.ReproduceRequest{
		Design: stageDesign, Repository: fx.repos.repo, Revision: "main", Command: "go test ./...",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if reply.Msg.GetStep().GetRevision() != pinned || fx.starter.starts[0].Revision != pinned {
		t.Errorf("reproduction and design must pin %s, got %s and %s", pinned,
			fx.starter.starts[0].Revision, reply.Msg.GetStep().GetRevision())
	}
}
