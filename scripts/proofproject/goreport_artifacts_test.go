package main

import (
	"errors"
	"os"
	"testing"
)

func TestGoArtifactsEvent(t *testing.T) {
	for _, tc := range []struct {
		name, action, terminal, pkg string
		wantError, wantPass         bool
	}{
		{"metadata then pass", "artifacts", "pass", "pass", false, true},
		{"metadata then fail", "artifacts", "fail", "fail", false, false},
		{"unknown action", "new-action", "pass", "pass", true, false},
		{"missing terminal", "artifacts", "", "pass", true, false},
		{"event after terminal", "pass", "artifacts", "pass", false, false},
		{"failure with zero exit", "artifacts", "fail", "pass", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, err := os.OpenRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer dir.Close()
			const pkg = "github.com/joshsymonds/orrery/internal/integration"
			event := func(action string) string {
				if action == "" {
					return ""
				}
				return `{"Action":"` + action + `","Package":"` + pkg + `","Test":"TestReport","Path":"/not/a/source"}` + "\n"
			}
			data := event("run") + event(tc.action) + event(tc.terminal)
			data += `{"Action":"` + tc.pkg + `","Package":"` + pkg + `"}` + "\n"
			if err = dir.WriteFile("sample", []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			report := readGoReport(dir, "sample")
			if (report.err != nil) != tc.wantError {
				t.Fatalf("parse: %v", report.err)
			}
			var runErr error
			if tc.pkg == "fail" {
				runErr = errors.New("exit 1")
			}
			got, why := report.result(Expected{Packages: []string{"./internal/integration"}}, "", runErr)
			if tc.terminal == "fail" && report.events[goKey{pkg, "TestReport"}].State != goFailed {
				t.Fatal("lost failed test")
			}
			if (got == goOK) != tc.wantPass || (tc.pkg == "fail" && got != goFailed) {
				t.Fatalf("outcome %v: %s", got, why)
			}
		})
	}
}
