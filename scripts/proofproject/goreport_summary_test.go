package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

// The diagnosis of an incomplete Go stream is compact and exact. Each member
// keeps its own result in report.details; only the summary is bounded.
func TestGoIncompleteSummary(t *testing.T) {
	const diagnosisLimit = 1024
	read := func(t *testing.T, data string) *goReport {
		t.Helper()
		dir, err := os.OpenRoot(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		defer dir.Close()
		if err = dir.WriteFile("sample", []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		return readGoReport(dir, "sample")
	}
	event := func(pkg, action, test string) string {
		if test == "" {
			return `{"Action":"` + action + `","Package":"` + pkg + `"}` + "\n"
		}
		return `{"Action":"` + action + `","Package":"` + pkg + `","Test":"` + test + `"}` + "\n"
	}
	wantSummary := func(t *testing.T, report *goReport, parts ...string) string {
		t.Helper()
		if report.err == nil {
			t.Fatal("incomplete stream passed")
		}
		msg := report.err.Error()
		for _, part := range parts {
			if !strings.Contains(msg, part) {
				t.Fatalf("diagnosis %q lacks %q", msg, part)
			}
		}
		if got, _ := report.result(Expected{Packages: []string{"./internal/store"}}, "", nil); got != goMissing {
			t.Fatalf("incomplete stream got %v, want missing", got)
		}
		return msg
	}

	t.Run("large_report", func(t *testing.T) {
		var data strings.Builder
		for p := range 5 {
			pkg := fmt.Sprintf("%s/internal/pkg%d", goModule, p)
			for i := range 700 {
				data.WriteString(event(pkg, "run", fmt.Sprintf("TestN%d", i)))
			}
		}
		done := goModule + "/internal/done"
		data.WriteString(event(done, "run", "TestDone") + event(done, "pass", "TestDone") + event(done, "pass", ""))
		report := read(t, data.String())
		msg := wantSummary(t, report,
			"3500 test terminals missing",
			"5 package terminals missing",
			"0 results under unfinished packages",
			"5 packages",
		)
		if len(msg) > diagnosisLimit {
			t.Fatalf("diagnosis grew to %d bytes", len(msg))
		}
		if again := read(t, data.String()).err.Error(); again != msg {
			t.Fatal("diagnosis is not deterministic")
		}
		if len(report.details) != 3502 {
			t.Fatalf("lost members: %d", len(report.details))
		}
		missing := 0
		for _, member := range report.details {
			if member.State == goMissing && member.Reason == "missing terminal event" {
				missing++
			}
		}
		if missing != 3500 {
			t.Fatalf("individual missing results %d, want 3500", missing)
		}
		if report.events[goKey{done, "TestDone"}].State != goOK {
			t.Fatal("finished package lost its result")
		}
	})

	t.Run("missing_package", func(t *testing.T) {
		pkg := goModule + "/internal/store"
		report := read(t, event(pkg, "run", "TestA")+event(pkg, "pass", "TestA"))
		wantSummary(t, report,
			"0 test terminals missing",
			"1 package terminals missing",
			"1 results under unfinished packages",
			"1 packages: "+pkg,
			"representative names: test:"+pkg+"/TestA",
		)
		if report.events[goKey{pkg, "TestA"}].State != goOK {
			t.Fatal("passing test lost its result")
		}
		if _, ok := report.events[goKey{pkg, ""}]; ok {
			t.Fatal("package terminal invented")
		}
	})

	t.Run("malformed_stream", func(t *testing.T) {
		pkg := goModule + "/internal/store"
		bad := `{"Action":`
		parseErr := json.Unmarshal([]byte(bad), &goEvent{})
		if parseErr == nil {
			t.Fatal("fixture is not malformed")
		}
		data := event(pkg, "run", "TestA") + event(pkg, "pass", "TestA") + bad + "\n" + event(pkg, "run", "TestB")
		report := read(t, data)
		wantSummary(t, report,
			parseErr.Error(),
			"1 test terminals missing",
			"1 package terminals missing",
			"1 results under unfinished packages",
			"representative names: test:"+pkg+"/TestA, test:"+pkg+"/TestB",
		)
		if report.events[goKey{pkg, "TestA"}].State != goOK || report.events[goKey{pkg, "TestB"}].State != goMissing {
			t.Fatal("individual results changed")
		}
	})
}
