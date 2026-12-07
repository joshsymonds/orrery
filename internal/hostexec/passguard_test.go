package hostexec

import (
	"context"
	"errors"
	"testing"
)

// TestLeavePass checks that LeavePass of a pass's context is not the pass's, keeps the values of its parent, and is
// canceled when its parent is canceled.
func TestLeavePass(t *testing.T) {
	type valueKey struct{}
	parent, cancel := context.WithCancel(context.WithValue(WithPass(context.Background()), valueKey{}, "kept"))
	if !InPass(parent) {
		t.Fatalf("InPass(WithPass) = false, want true")
	}
	left := LeavePass(parent)
	if InPass(left) {
		t.Errorf("InPass(LeavePass(WithPass)) = true, want false")
	}
	if got := left.Value(valueKey{}); got != "kept" {
		t.Errorf("value of LeavePass = %v, want kept", got)
	}
	if err := left.Err(); err != nil {
		t.Fatalf("LeavePass context ended before its parent: %v", err)
	}
	cancel()
	if err := left.Err(); !errors.Is(err, context.Canceled) {
		t.Errorf("LeavePass context after its parent was canceled: err = %v, want context.Canceled", err)
	}
}
