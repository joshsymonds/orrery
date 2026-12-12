package testrunner

import (
	"testing"
)

// TestStepRoleRunnerStartsAsTestRunner checks that a test runner step starts under the test_runner role when the role
// file defines that role, even beside the implementer's.
func TestStepRoleRunnerStartsAsTestRunner(t *testing.T) {
	t.Parallel()
	start, err := Start(roleEnv(t, "implementer", "test_runner"), "/repo", Request{
		Command: "go test ./internal/x", Revision: "abc1234",
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if start.Agent != "test_runner" {
		t.Fatalf("test runner step started as %q, want test_runner", start.Agent)
	}
}

// TestStepRoleRunnerStartsAsImplementerWithoutTestRunnerTable checks that a test runner step starts as the implementer
// only when the role file has no test_runner table.
func TestStepRoleRunnerStartsAsImplementerWithoutTestRunnerTable(t *testing.T) {
	t.Parallel()
	start, err := Start(roleEnv(t, "implementer"), "/repo", Request{
		Command: "go test ./internal/x", Revision: "abc1234",
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if start.Agent != "implementer" {
		t.Fatalf("test runner step without a test_runner table started as %q, want implementer", start.Agent)
	}
}
