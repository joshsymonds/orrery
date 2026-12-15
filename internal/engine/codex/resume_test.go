package codex_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/codex"
	"github.com/joshsymonds/orrery/internal/engine/session"
)

func TestResumeHistorySuppressesAppliedPrompt(t *testing.T) {
	cfg := config()
	cfg.Resume = "th"
	cfg.ReconcileHistory = true
	const history = `"thread":{"id":"th","turns":[{"id":"t0","status":"completed","items":[{"type":"userMessage","clientId":"p1","id":"o1"},{"type":"agentMessage","text":"an earlier answer","id":"o2"}]}]}`
	p := held(t, strings.Replace(boot, `"thread":{"id":"th"}`, history, 1))
	d, err := codex.New(t.Context(), p, cfg)
	must(t, err)
	defer d.Stop()
	next(t, d)
	identity := next(t, d)
	event[session.Started](t, identity.Events)
	if len(identity.Events) != 1 {
		t.Fatalf("historical turn emitted as live: %v", identity.Events)
	}
	if field(t, p.write(t, 2, "codex:thread"), "params")["excludeTurns"] != true {
		t.Error("resume requested unbounded history")
	}
	d.ExpectPrompt("p1")
	must(t, d.Prompt("p1", "already there"))
	if d.UnansweredPrompts() != 0 || len(p.writes) != 3 {
		t.Errorf("repeated historical write: unanswered=%d, ids=%v", d.UnansweredPrompts(), p.ids)
	}
	must(t, d.Prompt("p2", "new message"))
	if p.ids[len(p.ids)-1] != "p2" {
		t.Fatal("new prompt dropped")
	}
}

func TestTwoPromptsBeforeFirstReceipt(t *testing.T) {
	p, d := open(t)
	must(t, d.Prompt("p1", "one"))
	must(t, d.Prompt("p2", "two"))
	for i, key := range []string{"p1", "p2"} {
		msg := p.write(t, 3+i, key)
		if msg["method"] != "turn/start" || field(t, msg, "params")["clientUserMessageId"] != key {
			t.Fatal(msg)
		}
	}
	// turn/start invokes Codex's native start_or_steer_turn until an expectedTurnId is known.
	feed(t, p, d, accepted)
	feed(t, p, d, strings.Replace(accepted, "p1", "p2", 1))
	end := event[session.TurnEnded](t, feed(t, p, d, completed))
	if end.Unanswered != 0 || !reflect.DeepEqual(end.Answered, []string{"p1", "p2"}) {
		t.Fatal(end)
	}
}

func TestNativeSandboxMustMatchRole(t *testing.T) {
	for _, tc := range []struct {
		readOnly bool
		sandbox  string
	}{
		{false, "workspaceWrite"}, {false, "externalSandbox"}, {false, "readOnly"},
		{true, "workspaceWrite"}, {true, "externalSandbox"}, {true, "dangerFullAccess"},
	} {
		cfg := config()
		cfg.ReadOnly = tc.readOnly
		p := held(t, strings.Replace(boot, "readOnly", tc.sandbox, 1))
		d, err := codex.New(t.Context(), p, cfg)
		if err == nil {
			d.Stop()
			t.Errorf("read-only=%t accepted %s", tc.readOnly, tc.sandbox)
		} else if !strings.Contains(err.Error(), "sandbox") || !p.stopped {
			t.Fatal(err, p.stopped)
		}
	}
}

func TestNativeFullAccess(t *testing.T) {
	for _, method := range []string{"thread/start", "thread/resume"} {
		t.Run(method, func(t *testing.T) {
			cfg := config()
			cfg.ReadOnly = false
			if method == "thread/resume" {
				cfg.Resume = "th"
			}
			p := held(t, strings.Replace(boot, "readOnly", "dangerFullAccess", 1))
			d, err := codex.New(t.Context(), p, cfg)
			must(t, err)
			defer d.Stop()
			next(t, d)
			got := event[session.Started](t, next(t, d).Events)
			msg := p.write(t, 2, "codex:thread")
			params := field(t, msg, "params")
			if msg["method"] != method || params["sandbox"] != "danger-full-access" ||
				params["approvalPolicy"] != "never" || got.PermissionMode != "dangerFullAccess" {
				t.Fatalf("thread permissions: %v, %+v", msg, got)
			}
			must(t, d.Prompt("p1", "write"))
			turn := field(t, p.write(t, 3, "p1"), "params")
			if field(t, turn, "sandboxPolicy")["type"] != "dangerFullAccess" || turn["approvalPolicy"] != "never" {
				t.Fatalf("turn permissions: %v", turn)
			}
		})
	}
}

func TestNativeRejectsInteractiveApprovals(t *testing.T) {
	p := held(t, strings.Replace(boot, "never", "on-request", 1))
	d, err := codex.New(t.Context(), p, config())
	if err == nil {
		d.Stop()
		t.Fatal("accepted interactive approvals")
	} else if !strings.Contains(err.Error(), "approval") || !p.stopped {
		t.Fatal(err, p.stopped)
	}
}

func TestHeldWorkspaceKeepsHistoryButNextTurnHasHostAccess(t *testing.T) {
	cfg := config()
	cfg.ReadOnly = false
	prefix := strings.Replace(boot, "readOnly", "workspaceWrite", 1)
	p := held(t, prefix)
	d, lines, err := codex.Readopt(t.Context(), p, cfg, session.ReadoptOptions{
		Consumed: int64(len(prefix)), Written: []string{"codex:thread"},
	})
	must(t, err)
	defer d.Detach()
	if len(lines) != 2 || event[session.Started](t, lines[1].Events).PermissionMode != "workspaceWrite" ||
		len(p.writes) != 0 {
		t.Fatalf("rewrote handshake: %v, %v", lines, p.writes)
	}
	must(t, d.Prompt("next", "continue"))
	turn := field(t, p.write(t, 0, "next"), "params")
	if field(t, turn, "sandboxPolicy")["type"] != "dangerFullAccess" || turn["approvalPolicy"] != "never" {
		t.Fatal(turn)
	}
}

func TestRerouteAndQuotaMetadata(t *testing.T) {
	p, d := open(t)
	windows := feed(
		t,
		p,
		d,
		`{"method":"account/rateLimits/updated","params":{"rateLimits":{"limitId":"codex","primary":{"windowDurationMins":300,"usedPercent":40},"secondary":{"windowDurationMins":10080,"usedPercent":100}}}}`,
	)
	if len(windows) != 2 {
		t.Fatal(windows)
	}
	for i, kind := range []string{"codex-primary-300m", "codex-secondary-10080m"} {
		limit := event[session.RateLimit](t, windows[i:i+1])
		if limit.Kind != kind {
			t.Errorf("want quota %s, got %v", kind, limit)
		}
		want := []float64{0.4, 1}[i]
		if limit.Utilization == nil || *limit.Utilization != want {
			t.Errorf("want %s utilization %g, got %v", kind, want, limit.Utilization)
		}
	}
	change := feed(
		t,
		p,
		d,
		`{"method":"model/rerouted","params":{"threadId":"th","turnId":"t1","fromModel":"astra","toModel":"other"}}`,
	)
	identity := event[session.Started](t, change)
	if identity.Model != "other" || identity.SessionID != "th" {
		t.Fatal(identity)
	}
	usage := event[session.Usage](
		t,
		feed(
			t,
			p,
			d,
			`{"method":"thread/tokenUsage/updated","params":{"threadId":"th","turnId":"t1","tokenUsage":{"total":{"inputTokens":20}}}}`,
		),
	)
	if usage.Model != "other" {
		t.Fatal(usage)
	}
}
