package witness

import (
	"bytes"
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
)

// VerifySelected judges a stage review as Verify does, with one difference: in each cited member it rules on every
// test that member's own recorded commands selected by exact name (selectedTests), each by the stdout its command
// recorded, not on NamedTest alone. A member whose commands select no test by exact name has no result. So a claim
// batch that runs TestFarewell and a greeting recipe that still runs TestGreeting are each judged by the test they
// actually ran.
func VerifySelected(ctx context.Context, call Call, prompt string) (json.RawMessage, error) {
	return verify(ctx, call, prompt, true)
}

// The -run patterns that select tests by exact name: ^Name$ and ^(A|B)$.
var (
	exactOne  = regexp.MustCompile(`^\^([A-Za-z_][A-Za-z0-9_]*)\$$`)
	exactMany = regexp.MustCompile(`^\^\(([A-Za-z_][A-Za-z0-9_]*(?:\|[A-Za-z_][A-Za-z0-9_]*)*)\)\$$`)
)

// selectedTests returns the tests a member's recorded command output, {"argv": [...]}, selects by exact name with its
// last -run pattern, ^Name$ or ^(A|B)$, in pattern order. A command that selects by any other pattern, or none, or does
// not decode selects nothing.
func selectedTests(command []byte) []string {
	var recorded struct {
		Argv []string `json:"argv"`
	}
	if json.Unmarshal(command, &recorded) != nil {
		return nil
	}
	pattern := ""
	for i, arg := range recorded.Argv {
		for _, flag := range []string{"-run", "-test.run"} {
			switch {
			case arg == flag && i+1 < len(recorded.Argv):
				pattern = recorded.Argv[i+1]
			case strings.HasPrefix(arg, flag+"="):
				pattern = strings.TrimPrefix(arg, flag+"=")
			}
		}
	}
	if m := exactOne.FindStringSubmatch(pattern); m != nil {
		return []string{m[1]}
	}
	if m := exactMany.FindStringSubmatch(pattern); m != nil {
		return strings.Split(m[1], "|")
	}
	return nil
}

// resultsOf returns each terminal result, pass, fail or skip, that go test reported for test in data, a -v report or a
// test2json stream, in order.
func resultsOf(data []byte, test string) []string {
	var actions []string
	for line := range bytes.Lines(data) {
		if parts := strings.Fields(string(line)); len(parts) == 4 && parts[0] == "---" && parts[2] == test &&
			slices.Contains([]string{"PASS:", "FAIL:", "SKIP:"}, parts[1]) {
			actions = append(actions, strings.ToLower(strings.TrimSuffix(parts[1], ":")))
			continue
		}
		var event struct {
			Action string `json:"action"`
			Test   string `json:"test"`
		}
		if json.Unmarshal(line, &event) == nil && event.Test == test &&
			slices.Contains([]string{"pass", "fail", "skip"}, event.Action) {
			actions = append(actions, event.Action)
		}
	}
	return actions
}
