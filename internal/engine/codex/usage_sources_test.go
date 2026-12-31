package codex_test

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/joshsymonds/vada/internal/engine/codex"
	"github.com/joshsymonds/vada/internal/engine/session"
)

const sampleUsage = `{"method":"thread/tokenUsage/updated","params":{"threadId":"th","turnId":"t1","tokenUsage":{"total":{"inputTokens":40}}}}`

type accountStream struct {
	filter  codex.AccountMetadata
	client  *process
	driver  *codex.Driver
	pending string
}

func newAccountStream(t *testing.T) *accountStream {
	t.Helper()
	p, d := open(t)
	s := &accountStream{client: p, driver: d}
	var hello struct {
		Params struct {
			Capabilities struct {
				Experimental bool `json:"experimentalApi"`
			} `json:"capabilities"`
		} `json:"params"`
	}
	must(t, json.Unmarshal(s.filter.Initialize([]byte(p.writes[0])), &hello))
	if !hello.Params.Capabilities.Experimental || len(p.writes) != 3 {
		t.Fatal("missing experimental negotiation or controller issued a lookup")
	}
	safe, read := s.filter.Filter([]byte(initialized))
	if string(safe) != initialized || read != nil {
		t.Fatal("read before thread setup")
	}
	s.refresh(t, started)
	return s
}

func (s *accountStream) refresh(t *testing.T, frame string) {
	t.Helper()
	safe, request := s.filter.Filter([]byte(frame))
	var rpc struct {
		ID     string         `json:"id"`
		Method string         `json:"method"`
		Params map[string]any `json:"params"`
	}
	must(t, json.Unmarshal(request, &rpc))
	if rpc.ID == "" || rpc.ID == s.pending || rpc.Method != "account/read" ||
		len(rpc.Params) != 1 || rpc.Params["refreshToken"] != false {
		t.Fatal("not a fresh read-only account lookup")
	}
	if frame == started && string(safe) != started || frame != started && safe != nil {
		t.Fatal("thread receipt lost or account notification forwarded")
	}
	s.pending = rpc.ID
}

func (s *accountStream) reply(t *testing.T, id, result string) {
	t.Helper()
	frame := fmt.Sprintf("{\"id\":%q,\"result\":%s}\n", id, result)
	if safe, more := s.filter.Filter([]byte(frame)); safe != nil || more != nil {
		t.Fatal("account reply escaped holder or started another request")
	}
}

func (s *accountStream) observe(t *testing.T, frame string) (string, []session.Event) {
	t.Helper()
	safe, read := s.filter.Filter([]byte(frame + "\n"))
	if read != nil || !strings.HasSuffix(string(safe), "\n") || strings.Contains(string(safe), "fixture-") {
		t.Fatal("unsafe observation framing")
	}
	return string(safe), feed(t, s.client, s.driver, strings.TrimSuffix(string(safe), "\n"))
}

func (s *accountStream) check(t *testing.T, want session.QuotaKey) string {
	t.Helper()
	frame, events := s.observe(t, sampleUsage)
	usage := event[session.Usage](t, events)
	if usage.QuotaKey != want || usage.InputTokens != 40 || usage.ThreadID != "th" || usage.Model != "astra" {
		t.Fatalf("wrong usage evidence: %+v, want scope %q", usage, want)
	}
	return frame
}

func TestFullCodexWindowWithCredits(t *testing.T) {
	s := newAccountStream(t)
	for _, slot := range []string{"primary", "secondary"} {
		report := fmt.Sprintf(`{"method":"account/rateLimits/updated","params":{"rateLimits":{
			"%s":{"usedPercent":100,"windowDurationMins":10080,"resetsAt":900},
			"credits":{"hasCredits":true,"balance":"fixture-balance"},"rateLimitReachedType":null
		}}}`, slot)
		_, events := s.observe(t, report)
		limit := event[session.RateLimit](t, events)
		if len(events) != 1 || limit.Status != "allowed" || limit.Limited == nil || *limit.Limited ||
			limit.Utilization == nil || *limit.Utilization != 1 || limit.ResetsAt.Unix() != 900 {
			t.Errorf("full %s window with credits: %+v", slot, events)
		}
	}
}

func TestUsageSourcesCodexAccount(t *testing.T) {
	data, err := os.ReadFile("testdata/account-0.177.4.json")
	must(t, err)
	var fixture map[string]json.RawMessage
	must(t, json.Unmarshal(data, &fixture))
	result := string(fixture["experimental"])
	changed := string(fixture["changed"])
	key := session.CodexQuotaKey("fixture-user", "fixture-workspace")
	t.Log("Codex 0.177.4: https://github.com/openai/codex/tree/rust-v0.177.4/codex-rs/app-server-protocol/")
	t.Log(
		"schema/typescript/v2/{GetAccountResponse,Account,AccountUpdatedNotification,AccountRateLimitsUpdatedNotification}.ts; src/protocol/v2/account.rs:642-659",
	)
	t.Log(
		"ChatGPT account/read: nullable userId AND experimental workspaceRouting.chatgptAccountId; ordinary rolling update has no workspace ID. Offline shapes, not live coverage.",
	)
	t.Run("SameScopeAcrossHosts", func(t *testing.T) {
		for _, host := range []string{"host-a", "host-b"} {
			s := newAccountStream(t)
			s.reply(t, s.pending, strings.Replace(result, `"workspaceName":null`, `"workspaceName":"`+host+`"`, 1))
			s.check(t, key)
		}
	})
	for name, field := range map[string]string{"LoginSwitch": "fixture-user", "WorkspaceSwitch": "fixture-workspace"} {
		t.Run(name, func(t *testing.T) {
			s := newAccountStream(t)
			s.reply(t, s.pending, result)
			s.check(t, key)
			s.refresh(t, changed)
			s.check(t, "")
			s.reply(t, s.pending, strings.Replace(result, field, "replacement", 1))
			_, events := s.observe(t, sampleUsage)
			if got := event[session.Usage](t, events).QuotaKey; got == "" || got == key {
				t.Fatal("changed scope was not separated")
			}
		})
	}
	t.Run("MissingScope", func(t *testing.T) {
		s := newAccountStream(t)
		for _, incomplete := range []string{string(fixture["stable"]), strings.Replace(result, `"fixture-user"`, "null", 1),
			strings.Replace(result, "fixture-workspace", " ", 1), strings.Replace(result, "chatgpt\"", "apiKey\"", 1),
			`{"account":null}`, `null`} {
			s.reply(t, s.pending, incomplete)
			s.check(t, "")
			s.refresh(t, changed)
		}
		t.Log(
			"Stable response without routing or missing scope: fallback = unknown (source-only); no email, name, plan or default identity",
		)
	})
	t.Run("LateReply", func(t *testing.T) {
		s := newAccountStream(t)
		first := s.pending
		s.refresh(t, changed)
		s.reply(t, first, result)
		s.check(t, "")
		s.reply(t, s.pending, result)
		s.reply(t, first, string(fixture["stable"]))
		s.reply(t, s.pending, string(fixture["stable"]))
		s.check(t, key)
	})
	t.Run("Unsupported", func(t *testing.T) {
		var filter codex.AccountMetadata
		old := `{"id":"codex:initialize","method":"initialize","params":{"clientInfo":{"version":"1.0"}}}`
		if string(filter.Initialize([]byte(old))) != old {
			t.Fatal("rewrote old handshake")
		}
		for _, frame := range []string{initialized, started, changed} {
			if _, request := filter.Filter([]byte(frame)); request != nil {
				t.Fatal("requested metadata without negotiation")
			}
		}
	})
	t.Run("RejectedNegotiation", func(t *testing.T) {
		p, _ := open(t)
		var filter codex.AccountMetadata
		filter.Initialize([]byte(p.writes[0]))
		for _, frame := range []string{`{"id":"codex:initialize","error":{"code":-1}}`, started, changed} {
			if _, request := filter.Filter([]byte(frame)); request != nil {
				t.Fatal("issued lookup despite failed initialization")
			}
		}
	})
	t.Run("MalformedReplay", func(t *testing.T) {
		p, d := open(t)
		mixed := `{"method":"warning","params":{},"result":{"account":{"email":"private-marker"}}}`
		if len(feed(t, p, d, mixed)) != 0 {
			t.Fatal("mixed reply surfaced as a notice")
		}
		for _, frame := range []string{
			`{"id":"vada:account:1","result":{"userId":"private-id"`,
			`{"method":"account/rateLimits/updated","params":{"rateLimits":"private-plan"}}`,
			`{"method":"thread/tokenUsage/updated","params":{"tokenUsage":"private-data"}}`,
		} {
			got := event[session.Unknown](t, feed(t, p, d, frame))
			if len(got.Line) != 0 || got.Err == nil || strings.Contains(got.Err.Error(), "private-") {
				t.Fatal("unknown event retained private input from an old spool")
			}
		}
	})
	t.Run("Status", func(t *testing.T) {
		s := newAccountStream(t)
		s.reply(t, s.pending, result)
		_, events := s.observe(t, string(fixture["rolling"]))
		if len(events) != 3 {
			t.Fatal(events)
		}
		for i, slot := range []string{"spend", "primary", "secondary"} {
			limit := event[session.RateLimit](t, events[i:i+1])
			if limit.Slot != slot || limit.QuotaKey != key || limit.Limited == nil || *limit.Limited ||
				limit.Status != "allowed" {
				t.Fatal(limit)
			}
			if i == 1 &&
				(limit.DurationSeconds == nil || *limit.DurationSeconds != 18000 || limit.ResetsAt.Unix() != 900) ||
				i == 2 &&
					(limit.DurationSeconds != nil || !limit.ResetsAt.IsZero() || limit.Utilization == nil || *limit.Utilization != 0) {
				t.Fatal(limit)
			}
		}
		_, events = s.observe(
			t,
			`{"method":"account/rateLimits/updated","params":{"rateLimits":{"primary":{"resetsAt":950},"secondary":{"windowDurationMins":120}}}}`,
		)
		if len(events) != 2 {
			t.Fatal("lost sparse reports", events)
		}
		duration := event[session.RateLimit](t, events[1:])
		if duration.Slot != "secondary" || duration.DurationSeconds == nil || *duration.DurationSeconds != 7200 ||
			duration.Limited != nil || duration.Status != "" || duration.Utilization != nil || !duration.ResetsAt.IsZero() {
			t.Fatal("duration alone manufactured a reading", duration)
		}
		sparse := event[session.RateLimit](t, events)
		if sparse.Limited != nil || sparse.Status != "" || sparse.Utilization != nil || sparse.ResetsAt.Unix() != 950 {
			t.Fatal("reset alone manufactured clearance", sparse)
		}
	})
	t.Run("Replay", func(t *testing.T) {
		s := newAccountStream(t)
		before := s.check(t, "")
		s.reply(t, s.pending, result)
		after := s.check(t, key)
		s.refresh(t, changed)
		for _, drain := range []bool{false, true} {
			cfg := config()
			cfg.Resume, cfg.Drain = "th", drain
			p := held(t, before+after+before)
			from := int64(len(boot))
			end := from + int64(len(before+after))
			d, replayed, err := codex.Readopt(t.Context(), p, cfg, session.ReadoptOptions{From: from, Consumed: end})
			must(t, err)
			last := next(t, d)
			must(t, d.Detach())
			if len(p.writes) != 0 || len(replayed) != 2 || replayed[0].Start != from || last.Start != end ||
				event[session.Usage](
					t,
					replayed[0].Events,
				).QuotaKey != "" || event[session.Usage](t, replayed[1].Events).QuotaKey != key ||
				event[session.Usage](t, last.Events).QuotaKey != "" {
				t.Fatal("trimmed replay changed event evidence or issued a new lookup")
			}
		}
	})
}
