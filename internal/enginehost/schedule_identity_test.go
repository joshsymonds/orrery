package enginehost

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/protocol"
)

func TestScheduleProjectIdentity(t *testing.T) {
	t.Parallel()
	repo := stepGitTestRepo(t)
	linked := repo + ".worktrees/topic"
	stepGitTestRun(t, repo, "worktree", "add", "--detach", linked, "HEAD")
	m := Manager{files: hostexec.Map{testHostName: hostexec.NewLocal()}}
	check := func(dir, want string) {
		t.Helper()
		if got := m.ScheduleProjectDir(t.Context(), testHostName, dir); got != want {
			t.Errorf("project for %q = %q, want %q", dir, got, want)
		}
	}
	sub := "/docs-worktrees/example"
	if err := os.MkdirAll(linked+sub, 0o700); err != nil {
		t.Fatal(err)
	}
	check(linked, repo)
	check(linked+sub, repo+sub)
	admin := stepGitTestRun(t, linked, "rev-parse", "--absolute-git-dir")
	if err := os.WriteFile(filepath.Join(admin, "commondir"), []byte(stepGitTestRepo(t)+"/.git\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	check(linked, linked)
}

type scheduleNode struct{ *readyHost }

func (scheduleNode) Reach() (bool, <-chan struct{}) { return true, nil }

func TestScheduleProjectRequiresServingNode(t *testing.T) {
	t.Parallel()
	repo := stepGitTestRepo(t)
	linked := repo + "-worktrees/topic"
	stepGitTestRun(t, repo, "worktree", "add", "--detach", linked, "HEAD")
	m := Manager{files: hostexec.Map{otherHost: hostexec.NewLocal()}, hosts: map[string]holderhost.Host{
		otherHost: scheduleNode{newReadyHost(true)},
	}}

	if got := m.ScheduleProjectDir(t.Context(), otherHost, linked); got != repo {
		t.Fatalf("compatible node did not share registered project: %s", got)
	}
	m.hosts[otherHost] = scheduleNode{newReadyHost(false)}
	if got := m.ScheduleProjectDir(t.Context(), otherHost, linked); got != linked {
		t.Errorf("used a node without an open compatible Take: %q", got)
	}
}

type savedWorktrees struct{ ScheduleStore }

func (savedWorktrees) ScheduleWorktreeDirs(context.Context, string) ([]string, error) {
	return []string{betaDir + ".worktrees/one", alphaDir + ".worktrees/one", alphaDir + "-worktrees/two"}, nil
}

type scheduleLookups struct {
	ScheduleStarter
	mu        sync.Mutex
	deadlines []time.Time
}

func (s *scheduleLookups) ScheduleProjectDir(ctx context.Context, _, _ string) string {
	d, _ := ctx.Deadline()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deadlines = append(s.deadlines, d)
	return alphaDir
}

func TestScheduleIndexLookupBudget(t *testing.T) {
	t.Parallel()
	starter := &scheduleLookups{}
	s := Schedules{cfg: SchedulesConfig{Starter: starter, Store: savedWorktrees{}}}
	dirs, err := s.projectDirs(t.Context(), project{testHostName, alphaDir})
	if err != nil || len(dirs) != 3 || len(starter.deadlines) != 2 || starter.deadlines[0].IsZero() ||
		starter.deadlines[0] != starter.deadlines[1] {
		t.Fatalf(
			"directories %v, err %v, want two related probes sharing a deadline, got %v",
			dirs,
			err,
			starter.deadlines,
		)
	}
}

func TestPageProjectWithCreatorRunningElsewhere(t *testing.T) {
	t.Parallel()
	rig := newScheduleRig(t)
	host, dir := otherHost, "/srv/other"
	rig.create(
		alphaSession,
		&orreryv1.SchedulesCreateRequest{
			Timing:    recurring("0 10 * * *"),
			Overrides: &orreryv1.ScheduleOverrides{Host: &host, Dir: &dir},
		},
	)
	rig.fire("2027-01-04T10:00:00Z")
	rig.wantStarts(1, "creator")
	linked := alphaDir + ".worktrees/topic"
	rig.starter.linked = map[string]string{linked: alphaDir}
	req := &orreryv1.SchedulesCreateRequest{
		Creator: rig.starter.starts[0].ID, Project: &orreryv1.ScheduleProject{Host: testHostName, Dir: linked},
		Title: "Checkout", Prompt: cachePrompt, Timing: recurring("0 11 * * *"),
	}
	made, err := callWith(t.Context(), map[string]string{protocol.HeaderPage: "1"}, req, rig.Create)
	if err != nil {
		t.Fatal(err)
	}
	if got := made.Schedule.Effective; got.Host != testHostName || got.Dir != linked {
		t.Errorf("effective = %v, want page checkout %s on %s", got, linked, testHostName)
	}
}

func TestPageCheckoutDefaultHost(t *testing.T) {
	t.Parallel()
	rig := newScheduleRig(t)
	rig.starter.placement = NewPlacement(PlacementConfig{Controller: testHostName, Default: otherHost})
	linked := alphaDir + ".worktrees/topic"
	rig.starter.linked = map[string]string{linked: alphaDir}
	req := &orreryv1.SchedulesCreateRequest{
		Project: &orreryv1.ScheduleProject{
			Dir: linked,
		},
		Title:  "Checkout",
		Prompt: cachePrompt,
		Timing: recurring("0 11 * * *"),
	}
	made, err := callWith(t.Context(), map[string]string{protocol.HeaderPage: "1"}, req, rig.Create)
	if err != nil {
		t.Fatal(err)
	}
	if got := made.Schedule.Effective; got.Host != otherHost || got.Dir != linked {
		t.Errorf("lost checkout: %v", got)
	}
}

type slowScheduleHost struct {
	ScheduleStarter
	ScheduleStore
}

func (slowScheduleHost) ScheduleWorktreeDirs(context.Context, string) ([]string, error) {
	dirs := make([]string, 0, 25)
	for i := range 25 {
		dirs = append(dirs, alphaDir+".worktrees/topic"+strconv.Itoa(i))
	}
	return dirs, nil
}
func (slowScheduleHost) ScheduleProjectDir(ctx context.Context, _, dir string) string {
	select {
	case <-time.After(300 * time.Millisecond):
		return alphaDir
	case <-ctx.Done():
		return dir
	}
}
func TestSchedulePageOnRemoteHost(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		s := Schedules{cfg: SchedulesConfig{Starter: slowScheduleHost{}, Store: slowScheduleHost{}}}
		dirs, err := s.projectDirs(ctx, project{testHostName, alphaDir})
		if err != nil || len(dirs) != 26 || ctx.Err() != nil {
			t.Fatal("remote checkout index", len(dirs), err, ctx.Err())
		}
	})
}
