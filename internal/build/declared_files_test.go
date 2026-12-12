package build

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// declaredDone is the kept return of an implementer that finished with commit and declared each of declared beyond its
// owned files.
func declaredDone(t *testing.T, commit string, declared ...store.DeclaredFile) string {
	t.Helper()
	raw, err := json.Marshal(struct {
		Summary       string               `json:"summary"`
		Commit        string               `json:"commit"`
		DeclaredFiles []store.DeclaredFile `json:"declared_files"`
	}{Summary: "done", Commit: commit, DeclaredFiles: declared})
	if err != nil {
		t.Fatalf("marshal declared return: %v", err)
	}
	return string(raw)
}

// lastVersion returns the last version the task holds, and fails the test when it holds none.
func lastVersion(t *testing.T, task store.ChangeTask) store.TaskVersion {
	t.Helper()
	if len(task.Versions) == 0 {
		t.Fatal("task holds no version, want the grant of its declared files")
	}
	return task.Versions[len(task.Versions)-1]
}

// TestDeclaredFilesAcceptedAndRecordedWithReason: a commit the guard passes, whose return declares a file the task does
// not own, moves the build to green at the commit. The task holds the file in its declared files with its reason, and
// in its owned files, granted by a version of source grant with no decision, whose reason names the file and its
// reason.
func TestDeclaredFilesAcceptedAndRecordedWithReason(t *testing.T) {
	t.Parallel()
	f := newGuardFixture(t)
	guardStartImplementer(f)
	worktree := f.addTaskWorktree(passStep(StageImplement, 1, 0))
	const reason = "the test reads the helper it calls"
	moved := guardCommitFiles(t, worktree, map[string]string{"helper.go": "package thing\n"})
	f.setStep(passStep(StageImplement, 1, 0), "done",
		declaredDone(t, moved, store.DeclaredFile{Path: "helper.go", Reason: reason}))
	f.pass()
	f.expectGreenAt(moved)
	task := f.task()
	if want := []store.DeclaredFile{{Path: "helper.go", Reason: reason}}; !reflect.DeepEqual(task.DeclaredFiles, want) {
		t.Errorf("declared files = %v, want %v", task.DeclaredFiles, want)
	}
	if want := []string{"thing.go", guardTestFile, "helper.go"}; !slices.Equal(task.Files, want) {
		t.Errorf("files = %v, want %v", task.Files, want)
	}
	grant := lastVersion(t, task)
	if grant.Source != store.SourceGrant || grant.Decision != "" ||
		!strings.Contains(grant.Reason, "helper.go: "+reason) {
		t.Errorf("last version source %q decision %q reason %q, want a grant with no decision naming helper.go "+
			"and its reason", grant.Source, grant.Decision, grant.Reason)
	}
}

// TestDeclaredFilesMergedAcrossReturns: the declared files of a task's returns are kept as one list. A file a later
// return declares again takes its new reason and keeps its place, a new file is added after them, and a file the task
// already owns is not granted again.
func TestDeclaredFilesMergedAcrossReturns(t *testing.T) {
	t.Parallel()
	f := newGuardFixture(t)
	guardStartImplementer(f)
	worktree := f.addTaskWorktree(passStep(StageImplement, 1, 0))
	first := guardCommitFiles(t, worktree, map[string]string{
		"helper.go": "package thing\n", "third.go": "package thing\n",
	})
	f.setStep(passStep(StageImplement, 1, 0), "done", declaredDone(t, first,
		store.DeclaredFile{Path: "helper.go", Reason: "the first reason"},
		store.DeclaredFile{Path: "third.go", Reason: "the third reason"},
	))
	f.pass()
	f.expectGreenAt(first)
	versions := len(f.task().Versions)

	// A later try, at rerun 1, edits helper.go and adds new.go. It declares new.go first and helper.go again with a new
	// reason, and leaves third.go undeclared, which the earlier return declared.
	second := guardCommitFiles(t, worktree, map[string]string{
		"helper.go": "package thing\n// again\n", "new.go": "package thing\n",
	})
	build := f.task().Build
	build.Stage, build.Rerun, build.Step = StageImplement, 1, ""
	f.setBuild(build)
	f.setStep(passStep(StageImplement, 1, 1), "done", declaredDone(t, second,
		store.DeclaredFile{Path: "new.go", Reason: "the new reason"},
		store.DeclaredFile{Path: "helper.go", Reason: "the second reason"},
	))
	f.pass()
	task := f.task()
	if task.Build.Stage != StageGreen || task.Build.Revision != second {
		t.Fatalf("build stage %q revision %s, want green at %s", task.Build.Stage, task.Build.Revision, second)
	}
	// helper.go keeps its place and takes its new reason, third.go is kept, and new.go is added after them.
	want := []store.DeclaredFile{
		{Path: "helper.go", Reason: "the second reason"},
		{Path: "third.go", Reason: "the third reason"},
		{Path: "new.go", Reason: "the new reason"},
	}
	if !reflect.DeepEqual(task.DeclaredFiles, want) {
		t.Errorf("declared files = %v, want %v", task.DeclaredFiles, want)
	}
	files := []string{"thing.go", guardTestFile, "helper.go", "third.go", "new.go"}
	if !slices.Equal(task.Files, files) {
		t.Errorf("files = %v, want %v", task.Files, files)
	}
	// Only new.go is granted: helper.go is already the task's, so the second return grants one version.
	if got := len(task.Versions); got != versions+1 {
		t.Fatalf("versions = %d, want %d: one grant of new.go alone", got, versions+1)
	}
	grant := lastVersion(t, task)
	if !strings.Contains(grant.Reason, "new.go: the new reason") || strings.Contains(grant.Reason, "helper.go") {
		t.Errorf("last version reason %q, want a grant of new.go alone", grant.Reason)
	}
}

// TestDeclaredFilesOfAFileTheTaskMayNotOwnEndTheTry: a return that declares a file the task may not own, here a name
// grantRefusal refuses, ends the try with the refusal and guards nothing. The task owns no new file and holds no
// declared file, and no green run starts.
func TestDeclaredFilesOfAFileTheTaskMayNotOwnEndTheTry(t *testing.T) {
	t.Parallel()
	f := newGuardFixture(t)
	guardStartImplementer(f)
	f.setStep(passStep(StageImplement, 1, 0), "done",
		declaredDone(t, f.base, store.DeclaredFile{Path: `a\b.go`, Reason: "the helper"}))
	f.pass()
	build := f.task().Build
	if build.Stage != StageOrchestrate || !strings.Contains(build.Failure, `a\b.go is refused`) {
		t.Errorf("build stage %q failure %q, want the try ended with a\\b.go refused", build.Stage, build.Failure)
	}
	task := f.task()
	if want := []string{"thing.go", guardTestFile}; task.DeclaredFiles != nil || !slices.Equal(task.Files, want) {
		t.Errorf("declared files %v files %v, want none declared and files %v", task.DeclaredFiles, task.Files, want)
	}
	if got := guardGreenRuns(f); got != 0 {
		t.Errorf("green runs started = %d, want none", got)
	}
}
