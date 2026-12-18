package witness

import (
	"slices"
	"testing"
)

// The member commands below are the forms the greeting project's proof reporter records: the greeting recipe's
// go test -json of its selector and approved tests, and the claim batch's capture as the claim gives it.
func TestSelectedTestsNamesWhatTheMemberRan(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, command string
		want          []string
	}{
		{"greeting recipe", `{"argv":["go","test","-count=1","-json","-run","^(TestGreeting)$","."],"exitCode":0}`,
			[]string{"TestGreeting"}},
		{"greeting recipe with an approved test",
			`{"argv":["go","test","-count=1","-json","-run","^(TestGreeting|TestFarewell)$","."],"exitCode":1}`,
			[]string{"TestGreeting", "TestFarewell"}},
		{"farewell claim", `{"argv":["/usr/bin/env","go","test","-count=1","-v","-run","^TestFarewell$","."]}`,
			[]string{"TestFarewell"}},
		{"joined flag", `{"argv":["go","test","-run=^TestFarewell$","."]}`, []string{"TestFarewell"}},
		{"last pattern wins", `{"argv":["go","test","-run","^TestGreeting$","-run","^TestFarewell$","."]}`,
			[]string{"TestFarewell"}},
		{"a prefix pattern", `{"argv":["go","test","-run","TestFare","."]}`, nil},
		{"a wildcard", `{"argv":["go","test","-run","^Test.*$","."]}`, nil},
		{"no pattern", `{"argv":["go","test","."]}`, nil},
		{"not a command", `not json`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := selectedTests([]byte(tc.command)); !slices.Equal(got, tc.want) {
				t.Errorf("selectedTests(%s) = %v, want %v", tc.command, got, tc.want)
			}
		})
	}
}

// A claim batch keeps the capture's go test -v report and the greeting recipe a test2json stream. Each reports the
// named test's own results only.
func TestResultsOfReadsEitherReport(t *testing.T) {
	t.Parallel()
	verbose := "=== RUN   TestFarewell\n    farewell_test.go:7: farewell() = \"hello\", want \"hello, goodbye\"\n" +
		"--- FAIL: TestFarewell (0.00s)\n=== RUN   TestGreeting\n--- PASS: TestGreeting (0.00s)\nFAIL\n"
	stream := `{"Action":"run","Test":"TestFarewell"}` + "\n" + `{"Action":"pass","Test":"TestFarewell"}` + "\n" +
		`{"Action":"pass","Test":"TestGreeting"}` + "\n" + `{"Action":"pass"}` + "\n"
	for _, tc := range []struct {
		name, data, test string
		want             []string
	}{
		{"verbose failure", verbose, "TestFarewell", []string{"fail"}},
		{"verbose other test", verbose, "TestGreeting", []string{"pass"}},
		{"stream pass", stream, "TestFarewell", []string{"pass"}},
		{"absent", stream, "TestMissing", nil},
		{"repeated", verbose + verbose, "TestFarewell", []string{"fail", "fail"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := resultsOf([]byte(tc.data), tc.test); !slices.Equal(got, tc.want) {
				t.Errorf("resultsOf(%s) = %v, want %v", tc.test, got, tc.want)
			}
		})
	}
}
