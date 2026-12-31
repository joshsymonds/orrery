package codex_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/joshsymonds/vada/internal/engine/codex"
	"github.com/joshsymonds/vada/internal/engine/session"
)

func TestToolsAndUsage(t *testing.T) {
	p, d := open(t)
	send := func(method, body string) []session.Event {
		return feed(t, p, d, `{"method":"`+method+`","params":{"threadId":"th","turnId":"t1",`+body+`}}`)
	}
	ev := send(
		"thread/tokenUsage/updated",
		`"tokenUsage":{"last":{"inputTokens":2},"total":{"inputTokens":40,"cachedInputTokens":15,"outputTokens":21,"reasoningOutputTokens":10}}`,
	)
	if got := event[session.Usage](
		t,
		ev,
	); got != (session.Usage{ThreadID: "th", TurnID: "t1", Model: "astra", InputTokens: 40, CachedTokens: 15, OutputTokens: 21, ReasoningTokens: 10}) {
		t.Fatal(got)
	}
	for _, tc := range []struct {
		item   string
		action session.ToolAction
		name   string
		failed bool
	}{
		{`"type":"commandExecution","command":"go test","aggregatedOutput":"pass","exitCode":0`, session.ActionCommand, "commandExecution", false},
		{`"type":"fileChange","changes":[{"path":"a","diff":"@@ -1 +1,2 @@\n-old\n+one\n+two","kind":{"type":"update"}}]`, session.ActionEdit, "fileChange", false},
		{`"type":"mcpToolCall","server":"vada","tool":"step_list","arguments":{},"error":{"message":"denied"}`, session.ActionMCP, "vada.step_list", true},
	} {
		body := `"item":{"id":"call",` + tc.item
		start := send("item/started", body+`,"status":"inProgress"}`)
		tool := event[session.ToolCallStarted](t, start)
		call := event[session.Block](t, start)
		if tool.Action != tc.action || tool.Name != tc.name || tool.ToolUseID != "call" ||
			call.Kind != session.BlockToolCall ||
			call.Action != tc.action ||
			len(call.Input) == 0 {
			t.Fatal(start)
		}
		status := "completed"
		if tc.failed {
			status = "failed"
		}
		done := send("item/completed", body+`,"status":"`+status+`"}`)
		result := event[session.Block](t, done)
		if result.Kind != session.BlockToolResult || result.IsError != tc.failed || result.ToolUseID != "call" ||
			result.Action != tc.action ||
			len(result.Content) == 0 {
			t.Fatal(done)
		}
		if tc.action == session.ActionEdit && (result.Added != 2 || result.Removed != 1) {
			t.Fatal(result)
		}
	}
	if got := event[session.Notice](
		t,
		send("item/completed", `"item":{"id":"cp","type":"contextCompaction"}`),
	); got.Kind != session.NoticeCompaction {
		t.Fatal(got)
	}
	event[session.Unknown](t, send("item/completed", `"item":{"id":"future","type":"futureTool"}`))
	event[session.Unknown](t, feed(t, p, d, `bad-json`))
	if events := feed(t, p, d, strings.Replace(final, `"th"`, `"other"`, 1)); len(events) != 0 {
		t.Fatal("foreign thread", events)
	}
}

func TestNativeSpendLimitUsesReportedState(t *testing.T) {
	p, d := open(t)
	const report = `{"method":"account/rateLimits/updated","params":{"rateLimits":{"primary":null,"secondary":null,"spendControlReached":true,"individualLimit":{"resetsAt":75,"remainingPercent":0}}}}`
	got := event[session.RateLimit](t, feed(t, p, d, report))
	if got.Status != "rejected" || got.ResetsAt.Unix() != 75 {
		t.Fatal(got)
	}
	got = event[session.RateLimit](t, feed(t, p, d, strings.Replace(report, "true", "false", 1)))
	if got.Status != "allowed" {
		t.Fatal("rounded percentage is not exhaustion", got)
	}
}

func TestInvalidCompletionCannotEndTheTurn(t *testing.T) {
	p, d := open(t)
	must(t, d.Prompt("p1", "hello"))
	feed(t, p, d, accepted)
	for _, line := range []string{
		`{"method":"turn/completed","params":{"threadId":"th","turn":{}}}`,
		`{"method":"turn/completed","params":{"threadId":"th","turn":{"id":"t1","status":"inProgress"}}}`,
		`{"method":"turn/completed","params":{"threadId":"th","turn":{"id":"unmatched","status":"completed"}}}`,
	} {
		events := feed(t, p, d, line)
		for _, ev := range events {
			if _, ok := ev.(session.TurnEnded); ok {
				t.Errorf("premature completion %s: %v", line, events)
			}
		}
	}
	feed(t, p, d, final)
	if end := event[session.TurnEnded](
		t,
		feed(t, p, d, completed),
	); end.Unanswered != 0 || len(end.Answered) != 1 ||
		end.Result == "" {
		t.Fatal(end)
	}
}

func TestNativeErrorAndInterruption(t *testing.T) {
	p, d := open(t)
	must(t, d.Prompt("p1", "test"))
	feed(t, p, d, accepted)
	limit := event[session.RateLimit](
		t,
		feed(
			t,
			p,
			d,
			`{"method":"account/rateLimits/updated","params":{"rateLimits":{"limitId":"codex","rateLimitReachedType":"rate_limit_reached","primary":{"usedPercent":100,"resetsAt":123},"secondary":{"usedPercent":40}}}}`,
		),
	)
	if limit.Status != "rejected" || limit.ResetsAt.Unix() != 123 {
		t.Fatal(limit)
	}
	retry := event[session.Notice](
		t,
		feed(
			t,
			p,
			d,
			`{"method":"error","params":{"threadId":"th","turnId":"t1","willRetry":true,"error":{"message":"retry now"}}}`,
		),
	)
	if retry.Kind != session.NoticeAPIRetry || retry.Text != "retry now" {
		t.Fatal(retry)
	}
	feed(t, p, d, final)
	failed := feed(
		t,
		p,
		d,
		`{"method":"turn/completed","params":{"threadId":"th","turn":{"id":"t1","status":"failed","error":{"codexErrorInfo":"usageLimitExceeded","message":"over limit"}}}}`,
	)
	if event[session.AssistantError](t, failed).Error != "rate_limit" {
		t.Fatal(failed)
	}
	end := event[session.TurnEnded](t, failed)
	if !end.IsError || end.Error != "over limit" || len(end.StructuredOutput) > 0 || end.Result != "" {
		t.Fatal(end)
	}
	must(t, d.Prompt("p2", "again"))
	feed(t, p, d, `{"id":"start:p2","result":{"turn":{"id":"t2"}}}`)
	if ok, err := d.CancelQueued(t.Context(), "p2"); ok || err != nil {
		t.Fatal(ok, err)
	}
	if ids, err := d.InterruptCancelQueued(t.Context()); len(ids) != 0 || err != nil {
		t.Fatal(ids, err)
	}
	if msg := p.write(
		t,
		5,
		p.ids[5],
	); msg["method"] != "turn/interrupt" ||
		field(t, msg, "params")["turnId"] != "t2" {
		t.Fatal(msg)
	}
	end = event[session.TurnEnded](
		t,
		feed(
			t,
			p,
			d,
			`{"method":"turn/completed","params":{"threadId":"th","turn":{"id":"t2","status":"interrupted"}}}`,
		),
	)
	if !end.IsError || end.TerminalReason != "interrupted" || end.Unanswered != 0 || len(end.StructuredOutput) > 0 ||
		!reflect.DeepEqual(end.Answered, []string{"p2"}) {
		t.Fatal(end)
	}
}

func TestAnswersAndCancellations(t *testing.T) {
	p, d := open(t)
	req := event[session.Request](t, feed(t, p, d, question))
	if req.Refused || req.Kind != session.RequestQuestion || req.RequestID != "42" {
		t.Fatal(req)
	}
	if err := d.AnswerQuestion(req.RequestID, "bad"); !errors.Is(err, session.ErrUnverifiedAnswer) {
		t.Fatal(err)
	}
	cancelled := event[session.RequestCancelled](
		t,
		feed(t, p, d, `{"method":"serverRequest/resolved","params":{"threadId":"th","requestId":42}}`),
	)
	if cancelled.ToolUseID != "q" || !errors.Is(d.AnswerQuestion(req.RequestID, "A"), session.ErrNoPendingRequest) {
		t.Fatal(cancelled)
	}
	approval := `{"method":"item/commandExecution/requestApproval","id":"approve","params":{"threadId":"th","turnId":"t1","itemId":"c","command":"ls"}}`
	req = event[session.Request](t, feed(t, p, d, approval))
	if req.Kind != session.RequestPermission || req.Refused {
		t.Fatal(req)
	}
	must(t, d.Allow(req.RequestID, nil))
	if msg := p.write(
		t,
		3,
		"response:approve",
	); msg["id"] != "approve" ||
		field(t, msg, "result")["decision"] != "accept" {
		t.Fatal(msg)
	}
	if err := d.Allow(req.RequestID, nil); !errors.Is(err, session.ErrNoPendingRequest) {
		t.Fatal(err)
	}
	req = event[session.Request](t, feed(t, p, d, strings.Replace(approval, "approve", "other", 1)))
	must(t, d.DenyEvent(req, "step"))
	if msg := p.write(t, 4, req.WriteID); field(t, msg, "result")["decision"] != "decline" {
		t.Fatal(msg)
	}
	req = event[session.Request](t, feed(t, p, d, `{"method":"future/request","id":51,"params":{}}`))
	if !req.Refused || p.write(t, 5, req.WriteID)["error"] == nil {
		t.Fatalf("unknown request left open: %+v", req)
	}
}

func TestMCPApprovalsRequireAnIsolatedToolConfirmation(t *testing.T) {
	p, d := open(t)
	const ask = `{"method":"mcpServer/elicitation/request","id":50,"params":{"threadId":"th","serverName":"vada","mode":"form","_meta":{"codex_approval_kind":"mcp_tool_call","tool_name":"step_list"},"requestedSchema":{"type":"object","properties":{}}}}`
	for i, tc := range []struct{ msg, action string }{
		{ask, "accept"},
		{strings.Replace(ask, "vada", "other", 1), "decline"},
		{strings.Replace(ask, "mcp_tool_call", "browser_auth", 1), "decline"},
		{strings.Replace(ask, `"properties":{}`, `"properties":{"other":{"type":"string"}}`, 1), "decline"},
	} {
		req := event[session.Request](t, feed(t, p, d, tc.msg))
		response := p.write(t, i+3, req.WriteID)
		if field(t, response, "result")["action"] != tc.action || req.Answered != (tc.action == "accept") ||
			req.Refused != (tc.action == "decline") {
			t.Errorf("%s: %v, %+v", tc.msg, response, req)
		}
	}
}

func TestDrainedAndAnsweredReplay(t *testing.T) {
	cfg := config()
	cfg.Drain = true
	cfg.Resume = "th"
	p := held(t, question+"\n")
	p.server.Close()
	d, lines, err := codex.Readopt(
		t.Context(),
		p,
		cfg,
		session.ReadoptOptions{Consumed: int64(len(question) + 1), Written: []string{"response:42"}},
	)
	must(t, err)
	defer d.Stop()
	got := event[session.Request](t, lines[0].Events)
	if !got.Answered || !errors.Is(d.AnswerQuestion(got.RequestID, "A"), session.ErrNoPendingRequest) {
		t.Fatal(got)
	}
	exit := event[session.Exited](t, next(t, d).Events)
	if exit.Stderr != "example-server" || len(p.writes) != 0 {
		t.Fatal(exit, p.writes)
	}
	if _, ok := <-d.Lines(); ok {
		t.Fatal("exit was not final")
	}
}

func TestSteerOnlyRetiresOpenItemsOfItsOwnTurn(t *testing.T) {
	p, d := open(t)
	must(t, d.Prompt("p1", "first"))
	feed(t, p, d, accepted)
	const delta = `{"method":"item/agentMessage/delta","params":{"turnId":"t1","itemId":"m1","delta":"part"}}`
	const user = `{"method":"item/started","params":{"turnId":"t1","item":{"type":"userMessage","id":"u"}}}`
	feed(t, p, d, delta)
	feed(t, p, d, final)
	feed(t, p, d, `{"method":"item/reasoning/summaryTextDelta","params":{"turnId":"t1","itemId":"r","delta":"part"}}`)
	if got := feed(t, p, d, strings.Replace(user, "t1", "other", 1)); len(got) != 0 {
		t.Fatalf("other turn retired items: %v", got)
	}
	want := []session.Event{session.TextAbandoned{MessageID: "r"}}
	if got := feed(t, p, d, user); !reflect.DeepEqual(got, want) {
		t.Fatalf("at boundary: %v", got)
	}
	if got := feed(t, p, d, user); len(got) != 0 {
		t.Fatalf("repeated boundary: %v", got)
	}
}

func TestInferencePartialCounters(t *testing.T) {
	p, d := open(t)
	partial := event[session.Usage](t, feed(t, p, d, sampleUsage))
	explicit := event[session.Usage](
		t,
		feed(
			t,
			p,
			d,
			strings.Replace(
				sampleUsage,
				`"inputTokens":40`,
				`"inputTokens":40,"outputTokens":0,"reasoningOutputTokens":0,"cachedInputTokens":0`,
				1,
			),
		),
	)
	if partial == explicit {
		t.Fatal("missing usage counters became observed zeroes")
	}
}
