package testrunner

import "testing"

// TestPromptSizeBuilderRoleTestRunnerStartNamesTestRunner builds a test runner start under a role file that names its
// agent, and checks the start names the test-runner role.
func TestPromptSizeBuilderRoleTestRunnerStartNamesTestRunner(t *testing.T) {
	t.Parallel()
	getenv := roleEnv(t, `test_runner = "runner-agent"`+"\n")
	start, err := Start(getenv, "/repo", Request{Command: "go test ./internal/x", Revision: "abc1234"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if start.Role != "test-runner" {
		t.Fatalf("test runner step role = %q, want test-runner", start.Role)
	}
}
