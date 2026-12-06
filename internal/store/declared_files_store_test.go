package store

import (
	"context"
	"reflect"
	"testing"
)

// TestDeclaredFilesStoreKeepsEachPathWithItsReason: the write moves the build as SetTaskBuild does and stores the whole
// list of declared files, and reading the epic gives each path with its reason, in the order declared.
func TestDeclaredFilesStoreKeepsEachPathWithItsReason(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := plannedBuildEpic(t)

	from := buildTaskOf(t, s, 1).Build
	to := TaskBuild{Stage: "green", Base: buildBase, Attempt: 1, Revision: "abc1234"}
	declared := []DeclaredFile{
		{Path: "internal/enginehost/record.go", Reason: "the gate reads the record it changes"},
		{Path: "cmd/orreryd/callerevent_wiring_test.go", Reason: "the wake moves the delivery this test expects"},
	}
	if err := s.SetTaskBuildDeclaredFiles(ctx, buildEpic, 1, from, to, declared); err != nil {
		t.Fatalf("SetTaskBuildDeclaredFiles: %v", err)
	}
	task := buildTaskOf(t, s, 1)
	if task.Build != to {
		t.Errorf("build after SetTaskBuildDeclaredFiles = %+v, want %+v", task.Build, to)
	}
	if !reflect.DeepEqual(task.DeclaredFiles, declared) {
		t.Errorf("declared files = %v, want %v", task.DeclaredFiles, declared)
	}
}
