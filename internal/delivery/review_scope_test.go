package delivery

import (
	"testing"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

func TestScopeCompletion(t *testing.T) {
	task := &v1.ReviewTask{Stage: "scope", Sealed: 1}
	i := &v1.Invocation{State: ended, Status: done, Summary: "looks good", ReviewTask: task}
	if completeTask(i) {
		t.Fatal("summary without a sealed comparison accepted as an empty report")
	}
	task.Expectations = "unattended delivery"
	if completeTask(i) {
		t.Fatal("expectations alone granted acceptance")
	}
	task.Claims = []string{"private"}
	task.ScopeReport = &v1.ScopeReport{}
	if !completeTask(i) {
		t.Fatal("explicit zero concerns should complete the whole comparison")
	}
	i.Status = blocked
	if completeTask(i) {
		t.Fatal("blocked comparison granted acceptance")
	}
}
