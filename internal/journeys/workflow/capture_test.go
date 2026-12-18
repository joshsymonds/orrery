package workflow

import (
	"strings"
	"testing"
)

func TestCaptureUsesOnlyMatchingFinishedProof(t *testing.T) {
	t.Parallel()
	const rev = "0123456789abcdef0123456789abcdef01234567"
	const id = "12121212121212121212121212121212"
	const argv = `["/usr/bin/env","go","test","-count=1","-v","-run","^TestGreeting$","."]`
	const captures = "captures at " + rev + ", oldest first:\n    " + id + ": epic sample, argv " + argv + ", runner local, files none, ended at 2026-12-18T00:00:00Z, exit 1, timed out false, answers abc"
	const brief = "\nBrief 11111111111111111111111111111111:\n  commit: " + rev + "\n  capture argv: " + argv + "\n  limit: 300 seconds\n  artifacts: none\n"
	for name, prefix := range map[string]string{"same": captures, "none": "", "stale": strings.Replace(captures, rev, strings.Repeat("b", 40), 1),
		"timed out": strings.Replace(captures, "false", "true", 1), "lost": strings.Replace(captures, ", answers", ", not captured: refused, answers", 1),
		"different": strings.Replace(captures, "TestGreeting", "TestOther", 1)} {
		plan, err := Capture(prefix + brief)
		if err != nil || (plan.Previous == id) != (name == "same") || (name != "same" && plan.Previous != "") {
			t.Errorf("%s: %+v %v", name, plan, err)
		}
	}
	if _, err := Capture(strings.Replace(brief, "300 seconds", "60 seconds", 1)); err != nil {
		t.Fatalf("agreement capture: %v", err)
	}
	if _, err := Capture(strings.Replace(brief, "TestGreeting", "TestOther", 1)); err == nil {
		t.Fatal("unexpected recipe allowed")
	}
}
