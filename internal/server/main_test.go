package server_test

import (
	"fmt"
	"os"
	"testing"

	"github.com/joshsymonds/orrery/internal/exectest"
)

// TestMain gives the package's tests private provider settings.
func TestMain(m *testing.M) {
	os.Exit(runTests(m))
}

// runTests runs the tests with their provider settings in a temporary directory, and returns the exit code.
func runTests(m *testing.M) int {
	dir, err := os.MkdirTemp("", "orrery-server-test-")
	if err != nil {
		fmt.Fprintf(os.Stderr, "make provider directory: %v\n", err)
		return 1
	}
	defer func() {
		if rmErr := os.RemoveAll(dir); rmErr != nil {
			fmt.Fprintf(os.Stderr, "remove %s: %v\n", dir, rmErr)
		}
	}()
	guard, err := exectest.IsolateProviders(dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "isolate test providers: %v\n", err)
		return 1
	}
	return guard.Check(m.Run())
}
