package suite

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
)

func TestOrdinaryChecks(t *testing.T) {
	t.Parallel()
	const receipts = "red receipt a at x: exit 1, ran\n--- FAIL: TestGreeting\ngreen receipt b at y: exit 0, ran\n--- PASS: TestGreeting\nReproduction R at z on base x (overlay q), exit 1, stdout --- FAIL: TestGreeting"
	if !ordinaryReceipts(receipts) {
		t.Fatal("refused named test results")
	}
	for _, s := range []string{"red receipt", "green receipt", "Reproduction ", "--- PASS: TestGreeting", "--- FAIL: TestGreeting", "exit 1", "overlay "} {
		if ordinaryReceipts(strings.Replace(receipts, s, "wrong", 1)) {
			t.Errorf("accepted missing %s", s)
		}
	}
	a, b := strings.Repeat("a", 40), strings.Repeat("b", 40)
	for _, args := range [][]string{{"git", "merge-base", "--is-ancestor", a, b}, {"git", "diff", "--name-only", "--no-renames", a, b, "--"}} {
		read := func(v []string) bool {
			return verifierRead(journeys.Event{Name: "git", Data: []byte(strings.Join(v, "\x00"))})
		}
		if !read(args) || read(append(args, "--output=other")) {
			t.Error("review command not bound to read-only form")
		}
		args[len(args)-2] = "--output=other"
		if read(args) {
			t.Error("allowed option as commit")
		}
	}
}
