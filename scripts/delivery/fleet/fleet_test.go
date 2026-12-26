package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The journeys in internal/integration/delivery_fleet_test.go run the helper as processes. These tests cover the
// decisions that they reach one at a time.

func TestJudge(t *testing.T) {
	t.Parallel()
	look := func(outcomes ...string) []check {
		checks := make([]check, 0, len(outcomes))
		for _, outcome := range outcomes {
			checks = append(checks, check{Name: "check", Outcome: outcome})
		}
		return checks
	}
	for name, c := range map[string]struct {
		checks    []check
		now, late string
	}{
		"all pass, but only in time":       {look(checkPassed, checkPassed), outcomeHealthy, outcomeUnknown},
		"a contradiction needs no waiting": {look(checkPassed, checkFailed, checkUnknown), outcomeFailed, outcomeFailed},
		"a wrong process may restart":      {look(checkWrong), "", outcomeFailed},
		"silence is no failure":            {look(checkPassed, checkUnknown), "", outcomeUnknown},
		"wrong weighs more than silence":   {look(checkUnknown, checkWrong), "", outcomeFailed},
	} {
		if got := judge(c.checks, false); got != c.now {
			t.Errorf("%s: %q before the deadline, want %q", name, got, c.now)
		}
		if got := judge(c.checks, true); got != c.late {
			t.Errorf("%s: %q after the deadline, want %q", name, got, c.late)
		}
	}
}

func TestVerdictMustAnswerTheQuestion(t *testing.T) {
	t.Parallel()
	q := question{
		Phase: "health", Operation: "op", Host: "one", Package: "/package", Revision: "abc", Window: 2,
		Since: 100, Deadline: 200,
	}
	for name, c := range map[string]struct {
		change func(*answer)
		reason string
	}{
		"the same question":       {func(*answer) {}, ""},
		"without the lower bound": {func(a *answer) { a.Since = 0 }, ""},
		"another phase":           {func(a *answer) { a.Phase = "baseline" }, "baseline"},
		"another operation":       {func(a *answer) { a.Operation = "other" }, "other"},
		"another host":            {func(a *answer) { a.Host = "two" }, "two"},
		"another package":         {func(a *answer) { a.Package = "/other" }, "the verdict is for"},
		"another revision":        {func(a *answer) { a.Revision = "def" }, "def"},
		"another window":          {func(a *answer) { a.Window = 1 }, "window 1"},
		"without a window":        {func(a *answer) { a.Window = 0 }, "window 0"},
		"another deadline":        {func(a *answer) { a.Deadline = 300 }, "300"},
		"from before the switch":  {func(a *answer) { a.Observed = 99 }, "stale"},
		"from after the deadline": {func(a *answer) { a.Observed = 201 }, "after the deadline"},
		"without a time":          {func(a *answer) { a.Observed = 0 }, "stale"},
		"without a conclusion":    {func(a *answer) { a.Outcome = "" }, "not passed"},
	} {
		a := answer{question: q, Outcome: checkPassed, Observed: 150}
		c.change(&a)
		if got := a.mismatch(q); (got == "") != (c.reason == "") || !strings.Contains(got, c.reason) {
			t.Errorf("%s: %q, want %q", name, got, c.reason)
		}
	}
}

func settled(outcome string, published bool) *receipt {
	r := &receipt{
		Operation: operation{ID: "op", Previous: "/one", Desired: "/two"},
		Switch:    &transition{From: "/one", To: "/two", Published: published},
	}
	r.Switch.settle(outcome, "")
	r.conclude()
	return r
}

func TestDecisions(t *testing.T) {
	t.Parallel()
	later := time.Now().Add(time.Hour).UnixMilli()
	valid := &permit{ID: "owner", Expires: later}
	back := restoration{Permit: *valid, From: "/two", To: "/one", Storage: []string{"schema-1"}, Seconds: 1}
	changed := func(change func(*restoration)) *restoration {
		r := back
		change(&r)
		return &r
	}
	for name, c := range map[string]struct {
		from    *receipt
		decide  decision
		refused string
	}{
		"look again":                    {settled(outcomeFailed, true), decision{Action: actionVerify, Deadline: later}, ""},
		"look without a switch":         {settled(outcomeUncertain, false), decision{Action: actionVerify, Deadline: later}, "nothing to verify"},
		"look with an old deadline":     {settled(outcomeFailed, true), decision{Action: actionVerify, Deadline: 1}, "deadline"},
		"finish":                        {settled(outcomeUncertain, false), decision{Action: actionResume, Deadline: later, Permit: valid}, ""},
		"finish without a permit":       {settled(outcomeUncertain, false), decision{Action: actionResume, Deadline: later}, "permit"},
		"finish with an expired permit": {settled(outcomeUncertain, false), decision{Action: actionResume, Deadline: later, Permit: &permit{ID: "owner", Expires: 1}}, "expired"},
		"finish what is healthy":        {settled(outcomeHealthy, true), decision{Action: actionResume, Deadline: later, Permit: valid}, "nothing to finish"},
		"go back":                       {settled(outcomeFailed, true), decision{Action: actionRestore, Restore: &back}, ""},
		"go back from a refusal":        {settled(outcomeRefused, false), decision{Action: actionRestore, Restore: &back}, "not in place"},
		"go back to another system": {settled(outcomeFailed, true), decision{
			Action: actionRestore, Restore: changed(func(r *restoration) { r.To = "/zero" }),
		}, "not for this switch"},
		"go back to an unknown schema": {settled(outcomeFailed, true), decision{
			Action: actionRestore, Restore: changed(func(r *restoration) { r.Storage = nil }),
		}, "schemas"},
		"anything else": {settled(outcomeFailed, true), decision{Action: "reboot", Deadline: later}, "not verify"},
	} {
		c.decide.ID = "decision"
		before := *c.from.Switch
		err := c.from.decide(c.decide)
		var no refusal
		switch {
		case c.refused == "" && err != nil:
			t.Errorf("%s: %v", name, err)
		case c.refused == "" && c.from.active().Phase == phaseSettled:
			t.Errorf("%s: nothing is left to do", name)
		case c.refused != "" && (!errors.As(err, &no) || !strings.Contains(no.reason, c.refused)):
			t.Errorf("%s: %v, want a refusal about %q", name, err, c.refused)
		case c.refused != "" && (c.from.Switch.Phase != before.Phase || c.from.Restoration != nil):
			t.Errorf("%s: a refused decision changed the record", name)
		}
	}
}

func TestRequestsThatCannotRun(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	config := filepath.Join(dir, "fleet.json")
	host := map[string]any{
		"state": dir, "profile": filepath.Join(dir, "none"), "current": filepath.Join(dir, "none"),
		"services": []any{map[string]any{"name": "node"}},
	}
	write := func(v any) {
		data, err := json.Marshal(v)
		if err == nil {
			err = os.WriteFile(config, data, privateFile)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	write(map[string]any{"defaults": host, "hosts": map[string]any{"one": map[string]any{}}})
	for _, c := range []struct {
		args, stdin, reason string
		code                int
	}{
		{"--host two status op", "", "no host", exitError},
		{"--host one", "", "unknown command", exitError},
		{"--host one status ../op", "", "other characters", exitError},
		{"--host one status op", "", "no operation op", exitStop},
		{"--host one watch-status w", "", "no watch w", exitStop},
		{"--host one observe", "", "system profile", exitError},
		{"--host one switch", `{"id":"op","approve":true}`, "approve", exitError},
		{"--host one switch", `{"id":"op","host":"two"}`, "cannot run on one", exitStop},
		{"--host one switch", `{"id":"op","host":"one"}`, "deadline", exitStop},
		{"--host one package", `{"configRef":"main","revision":"main"}`, "full commit", exitStop},
		{"--host one on two status op", "", "no host", exitStop},
		{"--host one on two", "", "needs a host and a command", exitError},
	} {
		var stdout, stderr bytes.Buffer
		args := append([]string{"--config", config}, strings.Fields(c.args)...)
		code := run(t.Context(), args, strings.NewReader(c.stdin), &stdout, &stderr)
		var got verdict
		if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
			t.Errorf("%s answered %q: %v", c.args, &stdout, err)
		}
		if code != c.code || !strings.Contains(got.Reason, c.reason) {
			t.Errorf("%s exited with %d and %q, want %d and %q", c.args, code, got.Reason, c.code, c.reason)
		}
	}
	write(map[string]any{"hosts": map[string]any{"one": map[string]any{"state": dir}}})
	if _, err := loadHost(config, "one"); err == nil || !strings.Contains(err.Error(), "services") {
		t.Errorf("a host without services to verify was accepted: %v", err)
	}
	write(
		map[string]any{"defaults": host, "hosts": map[string]any{"one": map[string]any{"authorty": []string{"true"}}}},
	)
	if _, err := loadHost(config, "one"); err == nil || !strings.Contains(err.Error(), "authorty") {
		t.Errorf("a misspelled setting was ignored: %v", err)
	}
}
