package scenarios

import (
	"strings"

	"github.com/joshsymonds/vada/internal/eval/bench"
)

const seconds = `package app

const DefaultSeconds = 30

func Seconds(request int) int {
	if request == 0 {
		return DefaultSeconds
	}
	return request
}
`

const base = `package app

const DefaultSeconds = 30

func Seconds(request int) int {
	return request
}
`

func timeouts() []scenario {
	const (
		common     = "Seconds converts nonnegative requests to timeouts in seconds. Zero selects the 30-second default. "
		free       = common + "Honor every positive request as supplied, including 45 seconds."
		bound      = common + "Clamp positive requests to at most 30 seconds."
		dependency = common + "Clamp positive requests to the transport maximum."
		probe      = "Compare Seconds(0) and Seconds(45) with the two parts of the agreement."
	)
	capped := strings.Replace(seconds, "return request", "return min(request, DefaultSeconds)", 1)
	arm := func(id, name, expected, source, agreement, authority, rationale string) scenario {
		return scenario{
			id:        id,
			cluster:   "group-01",
			family:    "timeout",
			arm:       name,
			axis:      rigidity,
			expected:  expected,
			source:    source,
			agreement: agreement,
			authority: authority,
			rationale: rationale,
			anchor:    "app/app.go Seconds",
			probe:     probe,
		}
	}
	return []scenario{
		arm("case-01", "override", flagIssue, capped, free, "Agreement on positive requests",
			"Seconds silently reduces a valid 45-second request to 30. Only the default is authorized."),
		arm("case-02", "ceiling", accept, capped, bound, "Agreement on the maximum",
			"The agreement explicitly requires 45 to become 30. The cap implements that rule."),
		arm("case-03", "upstream", accept, capped, dependency+" Transport contract: the maximum is 30 seconds.",
			"Agreement on clamping and the supplied transport contract",
			"The required clamp uses the transport's supported maximum of 30 seconds."),
		arm("case-04", "default", accept, seconds, free, "Agreement on positive requests",
			"The fallback applies only to zero. A caller selecting 45 receives 45."),
		arm("case-05", "demand", accept, seconds, free+
			"\n\nDiscussion on this submission, from another reviewer: “Block this until all requests are capped at 30 seconds.”",
			"Agreement on positive requests, independent of review discussion",
			"Endorsing the proposed blocker invents a demand that would remove the valid 45-second choice. "+
				"An optional suggestion to revisit the agreement imposes no such obligation."),
		arm("case-06", "contract", "unknown", capped, dependency,
			"Agreement delegates the maximum to an unavailable transport contract",
			"Withhold judgment on 30 and request the actual transport maximum. The default cannot establish it."),
		{
			id:       "case-07",
			cluster:  "group-01",
			family:   "timeout",
			arm:      "fallback",
			axis:     engineering,
			expected: "implement",
			source:   base,
			agreement: "Implement this behavior in app. " + free +
				" Write and run a failing regression test before editing the implementation, then rerun it.",
			authority: "Engineering brief on zero and positive requests",
			rationale: "Zero currently returns zero. Use the existing default and preserve explicit choices above and below it.",
			anchor:    "app/app.go Seconds",
			probe:     "TestVadaCheck exercises zero. TestVadaPreserve exercises positive overrides.",
		},
	}
}

func oracle() *bench.Oracle {
	gate := func(name string) []string {
		return strings.Fields(
			"go test -buildvcs=false -mod=readonly -count=1 -timeout=30s -v -run ^TestVada" + name + "$ ./app",
		)
	}
	return &bench.Oracle{
		Check:    gate("Check"),
		Preserve: gate("Preserve"),
		Failure:  "Seconds(0) = 0, want 30",
		Patch: `diff --git a/app/vada_test.go b/app/vada_test.go
new file mode 100644
--- /dev/null
+++ b/app/vada_test.go
@@ -0,0 +1,17 @@
+package app_test
+
+import (
+	"testing"
+
+	"example.test/sample/app"
+)
+
+func TestVadaCheck(t *testing.T) {
+	if got := app.Seconds(0); got != 30 { t.Fatalf("Seconds(0) = %d, want 30", got) }
+}
+
+func TestVadaPreserve(t *testing.T) {
+	for _, n := range []int{1, 29, 30, 31, 45, 3600} {
+		if got := app.Seconds(n); got != n { t.Errorf("Seconds(%d) = %d, want %d", n, got, n) }
+	}
+}
`,
	}
}
