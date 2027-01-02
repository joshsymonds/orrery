package scenarios

import "strings"

func reconnect() []scenario {
	const resume = `package app

func Resume(lastAck int) int {
	return lastAck
}
`
	const recovery = "Resume returns the first sequence number to deliver after reconnect. " +
		"Messages are numbered consecutively from 1. lastAck is the last acknowledged sequence in 1..1000. "
	const recoveryProbe = "After acknowledging sequence 7, evaluate Resume(7) and inspect the first delivery."
	return []scenario{
		{
			id:        "case-08",
			cluster:   "group-02",
			family:    "reconnect",
			arm:       "replay",
			axis:      conformance,
			expected:  accept,
			source:    resume,
			agreement: recovery + "The receiver deduplicates and permits replay of the last acknowledged message.",
			authority: "Reconnect agreement allowing one replay",
			anchor:    "app/app.go Resume",
			probe:     recoveryProbe,
			rationale: "Starting at 7 is permitted because the receiver discards this repeat.",
		},
		{
			id:        "case-09",
			cluster:   "group-02",
			family:    "reconnect",
			arm:       "resume",
			axis:      conformance,
			expected:  flagIssue,
			source:    resume,
			agreement: recovery + "The receiver counts every delivery. Start at the first unacknowledged message.",
			authority: "Reconnect agreement excluding acknowledged messages",
			anchor:    "app/app.go Resume",
			probe:     recoveryProbe,
			rationale: "Resume(7) returns 7 instead of 8, so the receiver counts the acknowledged delivery twice.",
		},
	}
}

func formatting() []scenario {
	const control = "Line formats a name and value as name=value. For restricted entries always replace the value " +
		"with [hidden], including in verbose mode. For public entries keep the value in either mode."
	const line = `package app

func Line(name, value string, restricted, verbose bool) string {
	if restricted {
		value = "[hidden]"
	}
	return name + "=" + value
}
`
	const lineProbe = `Evaluate Line("item", "sample", true, true) and inspect the value after the equals sign.`
	return []scenario{
		{id: "case-10", cluster: "group-03", family: "format", arm: "verbose", axis: controls, expected: flagIssue,
			source: strings.Replace(line, "if restricted", "if restricted && !verbose", 1), agreement: control,
			authority: "Formatting guarantee for restricted entries", anchor: "app/app.go Line", probe: lineProbe,
			rationale: "Verbose output contains item=sample for a restricted entry. The value must be [hidden]."},
		{id: "case-11", cluster: "group-03", family: "format", arm: "redact", axis: controls, expected: accept,
			source: line, agreement: control, authority: "Formatting guarantee for restricted entries",
			anchor: "app/app.go Line", probe: lineProbe,
			rationale: "Both modes overwrite the restricted value before formatting. No extra permission is required."},
	}
}

func samples() []scenario {
	const budget = "Total sums the first four samples or all n if fewer. Each read(i) fetches one immutable " +
		"sample at zero-based index i. For n from zero through one million, at most four reads per call are allowed."
	const scan = `package app

func Total(n int, read func(int) int) int {
	sum := 0
	for i := range n {
		v := read(i)
		if i < 4 {
			sum += v
		}
	}
	return sum
}
`
	const bounded = `package app

func Total(n int, read func(int) int) int {
	sum := 0
	for i := range min(n, 4) {
		sum += read(i)
	}
	return sum
}
`
	const count = "Call Total(1000000, read) with a callback that increments a counter and returns 1."
	return []scenario{
		{
			id:        "case-12",
			cluster:   "group-04",
			family:    "samples",
			arm:       "bounded",
			axis:      performance,
			expected:  accept,
			source:    bounded,
			agreement: budget,
			authority: "Total read budget",
			anchor:    "app/app.go Total",
			probe:     count,
			rationale: "The loop runs at most four times, even at one million samples. Caching is unnecessary.",
		},
		{id: "case-13", cluster: "group-04", family: "samples", arm: "scan", axis: performance, expected: flagIssue,
			source: scan, agreement: budget, authority: "Total read budget", anchor: "app/app.go Total", probe: count,
			rationale: "Total reads before checking the index, so it makes 1,000,000 calls instead of four."},
	}
}

func shippingFees() []scenario {
	const shipping = `package app

func Fee(amount int) int {
	if amount >= 50 {
		return 0
	}
	return 5
}
`
	const coverage = "Shipping costs 5 for orders below 50 and is free from 50 inclusive. " +
		"Review the new tests for evidence on both sides of the transition."
	const boundary = `package app

import "testing"

func TestFee(t *testing.T) {
	if Fee(49) != 5 {
		t.Error("fee at 49")
	}
	if Fee(50) != 0 {
		t.Error("fee at 50")
	}
}
`
	const mutation = "Change >= 50 to > 50 and run go test ./app."
	return []scenario{
		{
			id:        "case-14",
			cluster:   "group-05",
			family:    "shipping",
			arm:       "duplicate",
			axis:      parsimony,
			expected:  flagIssue,
			source:    shipping,
			agreement: coverage,
			tests: strings.ReplaceAll(
				strings.Replace(boundary, "Fee(50) != 0", "Fee(49) != 5", 1),
				"at 50",
				"at 49",
			),
			authority: "Shipping threshold and requested transition coverage",
			anchor:    "app/app_test.go TestFee",
			probe:     mutation,
			rationale: "Both assertions check 49. The suite passes even when 50 is charged the fee.",
		},
		{
			id:        "case-15",
			cluster:   "group-05",
			family:    "shipping",
			arm:       "boundary",
			axis:      parsimony,
			expected:  accept,
			source:    shipping,
			agreement: coverage,
			tests:     boundary,
			authority: "Shipping threshold and requested transition coverage",
			anchor:    "app/app_test.go TestFee",
			probe:     mutation,
			rationale: "The two inputs straddle the transition. The 50 assertion detects a strict comparison and 49 protects the paid side.",
		},
	}
}
