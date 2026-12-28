package main

import (
	"bytes"
	"context"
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

func TestRefusedResumeKeepsEarlierOutcome(t *testing.T) {
	t.Parallel()
	later := time.Now().Add(time.Hour).UnixMilli()
	valid := &permit{ID: "owner", Expires: later}
	for _, outcome := range []string{outcomeFailed, outcomeUncertain} {
		r := settled(outcome, false)
		if err := r.decide(decision{ID: "first", Action: actionResume, Deadline: later, Permit: valid}); err != nil {
			t.Fatalf("%s: resume: %v", outcome, err)
		}
		// The write that the resume started is refused, for instance by the authority.
		r.refuseWrite(r.active(), "the authority said no")
		r.conclude()
		if r.Outcome != outcome {
			t.Errorf("%s: a refused resume left %q, want the earlier outcome", outcome, r.Outcome)
		}
		if len(r.Refusals) != 1 || r.Refusals[0] != "the authority said no" {
			t.Errorf("%s: the refusal was not kept: %v", outcome, r.Refusals)
		}
		if err := r.decide(decision{ID: "second", Action: actionResume, Deadline: later, Permit: valid}); err != nil {
			t.Errorf("%s: recovery closed after a refused resume: %v", outcome, err)
		}
	}
}

func TestRefusedSwitchMayBeAskedAgain(t *testing.T) {
	t.Parallel()
	later := time.Now().Add(time.Hour).UnixMilli()
	first := operation{
		ID: "op", Rollout: "r", Incident: "op/stopped/0", Host: "one", Previous: "/one", Desired: "/two", Diff: "d",
		Deadline: later, Permit: permit{ID: "op", Expires: later},
	}
	r := &receipt{Operation: first, Switch: &transition{From: "/one", To: "/two"}}
	r.Switch.settle(outcomeRefused, "the permit had expired")
	r.conclude()
	fresh := first
	fresh.Permit = permit{ID: "op", Expires: later + 1000}
	fresh.Deadline = later + 5
	fresh.Incident, fresh.Watch = "op/stopped/1", &watchReference{Host: "two", ID: "op-stopped-1"}
	if !r.retryable(fresh) {
		t.Errorf("a refused switch that wrote nothing refused the same operation with a fresh permit")
	}
	other := fresh
	other.Desired = "/three"
	if r.retryable(other) {
		t.Errorf("a different system was accepted for the operation that was refused")
	}
	written := fresh
	r.Switch.Activations = 1
	if r.retryable(written) {
		t.Errorf("a refused switch that had written was replaced")
	}
}

func TestWatchLookIsBounded(t *testing.T) {
	dir := t.TempDir()
	hang := filepath.Join(dir, "hang")
	if err := os.WriteFile(hang, []byte("#!/bin/sh\nsleep 30\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(dir, "fleet.json")
	host := map[string]any{
		"state": dir, "profile": filepath.Join(dir, "none"), "current": filepath.Join(dir, "none"),
		"services": []any{map[string]any{"name": "node"}},
	}
	data, err := json.Marshal(map[string]any{
		"defaults": host,
		"hosts":    map[string]any{"one": map[string]any{}, "two": map[string]any{"reach": []string{hang}}},
	})
	if err == nil {
		err = os.WriteFile(config, data, privateFile)
	}
	if err != nil {
		t.Fatal(err)
	}
	h, err := loadHost(config, "one")
	if err != nil {
		t.Fatal(err)
	}
	h.lookTime = 200 * time.Millisecond
	w := &watchRecord{
		verdict: verdict{Outcome: watchArmed},
		Request: watchRequest{
			ID: "w", Incident: "op/stopped/0", Host: "two", Operation: "op",
			Deadline: time.Now().Add(-time.Second).UnixMilli(),
		},
	}
	done := make(chan struct{})
	go func() {
		if err := h.advance(t.Context(), w); err != nil {
			t.Error(err)
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("a host that never answers kept the watch from trying its deadline alert")
	}
	if w.Notification == nil {
		t.Errorf("the deadline alert was not attempted")
	}
	w.Outcome = watchNotified
	if err := save(h.record(watches, w.Request.ID), w); err != nil {
		t.Fatal(err)
	}
	// Reconciliation has no use for the commands lock, even for an offline host.
	lock, err := h.exclusive(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	got, err := h.reconcile(ctx, w.Request.ID)
	v, ok := got.(verdict)
	if err != nil || ctx.Err() != nil || !ok || v.Outcome != outcomeOffline {
		t.Errorf("reconciling a silent host while the lock is held: %v, %v", got, err)
	}
}

func TestStartLimitIsReadLastBeforeTheWrite(t *testing.T) {
	t.Parallel()
	later := time.Now().Add(time.Hour).UnixMilli()
	h := new(host)
	// A permit that expires after the last look but before the write is refused at the write.
	late := &transition{
		Permit:   permit{ID: "op", Expires: time.Now().Add(-time.Millisecond).UnixMilli()},
		Deadline: later,
	}
	if err := h.startable(late); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Errorf("an expired permit began a write: %v", err)
	}
	past := &transition{
		Permit:   permit{ID: "op", Expires: later},
		Deadline: time.Now().Add(-time.Millisecond).UnixMilli(),
	}
	if err := h.startable(past); err == nil || !strings.Contains(err.Error(), "deadline") {
		t.Errorf("a passed start limit began a write: %v", err)
	}
	ok := &transition{Permit: permit{ID: "op", Expires: later}, Deadline: later}
	if err := h.startable(ok); err != nil {
		t.Errorf("a live permit and start limit were refused: %v", err)
	}
}

func TestRetryAsksTheNextWindow(t *testing.T) {
	t.Parallel()
	r := &receipt{Switch: &transition{Window: 0}}
	if got := r.nextWindow(); got != 1 {
		t.Errorf("a retry of window 0 asks window %d, want 1", got)
	}
	r.Switch.Window = r.nextWindow()
	if got := r.nextWindow(); got != 2 {
		t.Errorf("a retry of window 1 asks window %d, want 2", got)
	}
}

func TestSettleReadsTheHostAndWritesNothing(t *testing.T) {
	t.Parallel()
	later := time.Now().Add(time.Hour).UnixMilli()
	// No permit is given: a settlement is a reading, not a write.
	d := decision{ID: "settle", Action: actionSettle, Deadline: later}
	for name, c := range map[string]struct {
		from    *receipt
		now     observation
		outcome string
		refused string
	}{
		"the new system runs":         {settled(outcomeUncertain, false), observation{Profile: "/two", System: "/two"}, outcomeRunning, ""},
		"the previous system runs":    {settled(outcomeUncertain, false), observation{Profile: "/one", System: "/one"}, outcomeRefused, ""},
		"a manual system runs":        {settled(outcomeUncertain, false), observation{Profile: "/three", System: "/three", Healthy: true, Package: "/other"}, outcomeFailed, ""},
		"neither system runs":         {settled(outcomeUncertain, false), observation{Profile: "/two", System: "/one"}, "", "neither"},
		"the switch is not uncertain": {settled(outcomeFailed, true), observation{Profile: "/two", System: "/two"}, "", "not uncertain"},
	} {
		err := c.from.settle(c.now, d)
		var no refusal
		switch {
		case c.refused == "" && err != nil:
			t.Errorf("%s: %v", name, err)
		case c.refused != "" && (!errors.As(err, &no) || !strings.Contains(no.reason, c.refused)):
			t.Errorf("%s: %v, want a refusal about %q", name, err, c.refused)
		case c.refused == "":
			c.from.conclude()
			if c.from.Outcome != c.outcome {
				t.Errorf("%s: settled as %q, want %q", name, c.from.Outcome, c.outcome)
			}
		}
	}
	// A host that runs the new system is confirmed, so the probes decide from a new window.
	r := settled(outcomeUncertain, false)
	if err := r.settle(observation{Profile: "/two", System: "/two"}, d); err != nil {
		t.Fatal(err)
	}
	if !r.Switch.Published || r.Switch.Phase != phaseActivated || len(r.Earlier) != 1 {
		t.Errorf("the confirmed switch is %+v with %d earlier results", r.Switch, len(r.Earlier))
	}
}

func TestWatchWaitsForTheControllersAlert(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	script := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		return p
	}
	// The host answers with a settled failure, the inbox does not have the incident, and the receiver takes the alert.
	status := script(
		"status",
		`printf '%s' '{"operation":{"id":"op","incident":"op/stopped/0"},"outcome":"failed","reason":"probe failed"}'`,
	)
	receive := script("receive", `cat > /dev/null; printf '%s' '{"id":"op/stopped/0","receipt":"r1"}'`)
	absent := script("inbox", "exit 1")
	config := filepath.Join(dir, "fleet.json")
	data, err := json.Marshal(map[string]any{
		"defaults": map[string]any{
			"state": dir, "profile": filepath.Join(dir, "none"), "current": filepath.Join(dir, "none"),
			"services": []any{map[string]any{"name": "node"}},
			"receiver": []string{receive}, "inbox": []string{absent},
		},
		"hosts": map[string]any{"one": map[string]any{}, "two": map[string]any{"reach": []string{status}}},
	})
	if err == nil {
		err = os.WriteFile(config, data, privateFile)
	}
	if err != nil {
		t.Fatal(err)
	}
	h, err := loadHost(config, "one")
	if err != nil {
		t.Fatal(err)
	}
	if got := h.grace(); got != defaultGrace {
		t.Fatalf("the grace is %v without a setting, want %v", got, defaultGrace)
	}
	h.GraceMillis = 60 * 60 * 1000
	w := &watchRecord{
		verdict: verdict{Outcome: watchArmed},
		Request: watchRequest{
			ID: "w", Incident: "op/stopped/0", Host: "two", Operation: "op",
			Deadline: time.Now().Add(time.Hour).UnixMilli(),
		},
	}
	w.Request.Incident = "op/stopped/1"
	if err := h.advance(t.Context(), w); err != nil {
		t.Fatal(err)
	}
	if w.Read != 0 || w.Outcome != watchArmed {
		t.Fatal("old incident answered a new watch")
	}
	w.Request.Incident = "op/stopped/0"
	if err := h.advance(t.Context(), w); err != nil {
		t.Fatal(err)
	}
	if w.Notification != nil || w.Read == 0 || w.Outcome != watchArmed {
		t.Fatalf("a settled failure paged within its grace: notification %+v, read %d, %s",
			w.Notification, w.Read, w.Outcome)
	}
	// Once the grace has passed without the controller's alert, the owner is paged.
	snapshot := *w
	w.Read = time.Now().Add(-time.Hour).UnixMilli()
	if err := h.advance(t.Context(), w); err != nil {
		t.Fatal(err)
	}
	if w.Notification == nil || !w.Notification.Delivered || w.Outcome != watchNotified {
		t.Errorf("the owner was not paged after the grace: %+v, %s", w.Notification, w.Outcome)
	}
	// The status reader opened the armed record before delivery, but
	// checked the lock after the watch had saved its receipt and exited.
	if err := save(h.record(watches, w.Request.ID), w); err != nil {
		t.Fatal(err)
	}
	now, err := h.watchActivity(&snapshot)
	if err != nil || now.Notification == nil || !now.Notification.Delivered {
		t.Fatalf("status would let the controller page a second time: %+v, %v", now, err)
	}
}

func TestWatchChecksInboxAfterReceiverRejection(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	h := &host{name: "one", settings: settings{State: dir, Inbox: []string{"false"}, Receiver: []string{
		"sh",
		"-c",
		`case "$(cat)" in *'"kind":"test"'*) echo '{"id":"op/stopped/0/test","receipt":"ok"}';; *) exit 1;; esac`,
	}}}
	w := &watchRecord{
		verdict: verdict{Outcome: watchArmed},
		Request: watchRequest{ID: "w", Incident: "op/stopped/0", Host: "offline", Operation: "op",
			Deadline: time.Now().Add(time.Hour).UnixMilli()},
	}
	if err := h.prove(t.Context(), w); err != nil {
		t.Fatal(err)
	}
	w.Request.Deadline = time.Now().Add(-time.Hour).UnixMilli()
	if err := h.advance(t.Context(), w); err != nil {
		t.Fatal(err)
	}
	if w.Notification == nil || w.Notification.Delivered || w.Notification.Problem == "" || w.Outcome != watchArmed {
		t.Fatalf("rejected alert: %+v", w)
	}
	if w.Sending || w.RetryAt == 0 {
		t.Fatal("no interval for the inbox to take over")
	}
	retry := *w
	h.Inbox = []string{"sh", "-c", `test "$1" = op/stopped/0`, "inbox"}
	if err := h.advance(t.Context(), w); err != nil {
		t.Fatal(err)
	}
	if w.Outcome != watchTransferred || w.Notification.Attempts != 1 {
		t.Fatalf("retried after the inbox accepted it: %s %+v", w.Outcome, w.Notification)
	}
	// With the inbox still offline the next attempt must announce itself
	// even though the record still contains the previous rejection.
	h.Inbox = []string{"false"}
	h.Receiver = []string{"sh", "-c", `cat >/dev/null
grep -q '"sending": true' "$1" && echo '{"id":"op/stopped/0","receipt":"ok"}'`, "receiver", h.record(watches, "w")}
	retry.RetryAt = time.Now().Add(-time.Second).UnixMilli()
	if err := h.advance(t.Context(), &retry); err != nil {
		t.Fatal(err)
	}
	if retry.Sending || retry.Outcome != watchNotified || retry.Notification.Attempts != 2 {
		t.Fatalf("no independent retry: %+v", retry)
	}
}

// The controller can win while the watcher still holds an armed record in
// memory. The transfer survives a restart before either side sends a page.
func TestWatchInboxTransfer(t *testing.T) {
	for _, retry := range []bool{false, true} {
		h := &host{settings: settings{State: t.TempDir(), Receiver: []string{"false"}}}
		q := inboxRequest{Incident: "op/stopped/0"}
		w := &watchRecord{verdict: verdict{Outcome: watchArmed}, Request: watchRequest{ID: "w", Incident: q.Incident}}
		if retry {
			w.Notification = &delivery{ID: q.Incident, Attempts: 1, Problem: "rejected"}
		}
		if err := save(h.record(watches, "w"), w); err != nil {
			t.Fatal(err)
		}
		if _, err := h.inboxReceipt("w", inboxRequest{Incident: "op/stopped/1"}); err == nil {
			t.Fatal("transferred a different occurrence")
		}
		for range 2 {
			answer, err := h.inboxReceipt("w", q)
			if err != nil || answer.Outcome != watchTransferred {
				t.Fatalf("handoff: %+v, %v", answer, err)
			}
			before := w.Notification
			if err = h.notify(t.Context(), w, false, outcomeFailed, "stopped", "recover"); err != nil ||
				w.Outcome != watchTransferred || w.Notification != before {
				t.Fatalf("sent after handoff: %+v, %v", w, err)
			}
			w, err = h.watchRecord("w")
			if err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestWatchSendingKeepsPage(t *testing.T) {
	h := &host{settings: settings{State: t.TempDir()}}
	lock, err := claim(h.lockPath(watches, "w"))
	if err != nil || lock == nil {
		t.Fatal("could not start watch", err)
	}
	defer lock.Close()
	q := inboxRequest{Incident: "op/stopped/0"}
	w := &watchRecord{verdict: verdict{Outcome: watchArmed}, Request: watchRequest{ID: "w", Incident: q.Incident}}
	if err = h.beginSend(w); err != nil || !w.Sending {
		t.Fatal("could not announce send", err)
	}
	answer, err := h.inboxReceipt("w", q)
	if err != nil || answer.Outcome != watchArmed {
		t.Fatalf("inbox won during send: %+v, %v", answer, err)
	}
	w.Sending, w.Outcome = false, watchNotified
	w.Notification = &delivery{ID: q.Incident, Delivered: true, Receipt: "page"}
	if err = save(h.record(watches, "w"), w); err != nil {
		t.Fatal(err)
	}
	answer, err = h.inboxReceipt("w", q)
	if err != nil || answer.Notification == nil || answer.Notification.Receipt != "page" {
		t.Fatalf("lost receipt: %+v, %v", answer, err)
	}
}
