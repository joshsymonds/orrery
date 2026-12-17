package integration_test

import (
	"os"
	"strings"
	"testing"
)

// The changed-file scan runs in the ordinary test binary. The tagged
// end-to-end trace exercises this same check alongside transport parity.
func TestProofTraceGuide(t *testing.T) {
	t.Parallel()
	checkTraceGuide(t)
}

func checkTraceGuide(t *testing.T) {
	t.Helper()
	body, err := os.ReadFile("../../CONTRIBUTING.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, term := range []string{"orrery plan trace", "proof_get", "Proofs.Get"} {
		if !strings.Contains(string(body), term) {
			t.Errorf("CONTRIBUTING.md lacks %q", term)
		}
	}
}
