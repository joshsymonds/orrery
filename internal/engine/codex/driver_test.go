package codex_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/joshsymonds/vada/internal/engine/codex"
	"github.com/joshsymonds/vada/internal/engine/session"
)

const (
	initialized = `{"id":"codex:initialize","result":{"userAgent":"example-codex"}}` + "\n"
	started     = `{"id":"codex:thread","result":{"thread":{"id":"th"},"model":"astra","sandbox":{"type":"readOnly"},"approvalPolicy":"never"}}` + "\n"
	boot        = initialized + started
	accepted    = `{"id":"start:p1","result":{"turn":{"id":"t1","status":"inProgress"}}}`
	final       = `{"method":"item/completed","params":{"threadId":"th","turnId":"t1","item":{"type":"agentMessage","phase":"final_answer","id":"m1","text":"{\"status\":\"ok\"}"}}}`
	completed   = `{"method":"turn/completed","params":{"threadId":"th","turn":{"id":"t1","status":"completed","items":[]}}}`
	question    = `{"id":42,"method":"item/tool/requestUserInput","params":{"threadId":"th","turnId":"t1","itemId":"q","questions":[{"id":"k","question":"Which?","options":[{"label":"A"},{"label":"B"}]}]}}`
)

type pipe struct {
	io.Reader
	io.Closer
}

type process struct {
	out               pipe
	server            *io.PipeWriter
	mu                sync.Mutex
	writes            []string
	ids               []string
	stopped, detached bool
	replay, consumed  int64
}

func held(t *testing.T, prefix string) *process {
	t.Helper()
	r, w := io.Pipe()
	t.Cleanup(func() { r.Close(); w.Close() })
	return &process{out: pipe{io.MultiReader(strings.NewReader(prefix), r), r}, server: w}
}
func (p *process) Stdin() io.WriteCloser     { return p }
func (p *process) Stdout() io.ReadCloser     { return p.out }
func (p *process) Stderr() string            { return "example-server" }
func (p *process) Wait() error               { return nil }
func (p *process) Stop() error               { p.stopped = true; return nil }
func (p *process) Detach() error             { p.detached = true; return p.out.Close() }
func (p *process) Close() error              { return nil }
func (p *process) Write([]byte) (int, error) { return 0, errors.New("lost write id") }
func (p *process) WriteWithID(id string, data []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if id == "" || !strings.HasSuffix(string(data), "\n") || strings.Count(string(data), "\n") != 1 {
		return 0, errors.New("expected one identified frame")
	}
	p.writes = append(p.writes, string(data))
	p.ids = append(p.ids, id)
	return len(data), nil
}
func (p *process) SetReplayFrom(n int64)       { p.replay = n }
func (p *process) StoreConsumed(n, from int64) { p.consumed, p.replay = n, from }
func (p *process) write(t *testing.T, at int, id string) map[string]any {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	if at >= len(p.writes) || p.ids[at] != id {
		t.Fatalf("write %d: want holder id %q, got %v", at, id, p.ids)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(p.writes[at]), &got); err != nil {
		t.Fatal(err)
	}
	return got
}
func config() codex.Config {
	return codex.Config{
		Dir:          "/work",
		Instructions: "review this",
		Model:        "astra",
		Effort:       "high",
		ReadOnly:     true,
		Schema:       `{"type":"object"}`,
	}
}
func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func next(t *testing.T, d *codex.Driver) session.Line {
	t.Helper()
	line, ok := <-d.Lines()
	if !ok {
		t.Fatal("driver closed")
	}
	return line
}
func feed(t *testing.T, p *process, d *codex.Driver, msg string) []session.Event {
	t.Helper()
	_, err := io.WriteString(p.server, msg+"\n")
	must(t, err)
	line := next(t, d)
	if line.End-line.Start != int64(len(msg)+1) {
		t.Fatalf("bad offsets: %+v", line)
	}
	return line.Events
}
func event[T session.Event](t *testing.T, events []session.Event) T {
	t.Helper()
	for _, one := range events {
		if got, ok := one.(T); ok {
			return got
		}
	}
	var zero T
	t.Fatalf("missing %T in %#v", zero, events)
	return zero
}
func open(t *testing.T) (*process, *codex.Driver) {
	t.Helper()
	p := held(t, boot)
	d, err := codex.New(t.Context(), p, config())
	must(t, err)
	t.Cleanup(func() { must(t, d.Stop()) })
	first, second := next(t, d), next(t, d)
	if first.Start != 0 || first.End != int64(len(initialized)) || second.Start != first.End ||
		second.End != int64(len(boot)) {
		t.Fatalf("handshake offsets: %+v %+v", first, second)
	}
	got := event[session.Started](t, second.Events)
	if got.SessionID != "th" || got.Model != "astra" || got.Agents != nil || got.Tools != nil {
		t.Fatalf("started: %+v", got)
	}
	return p, d
}

func field(t *testing.T, msg map[string]any, key string) map[string]any {
	t.Helper()
	value, ok := msg[key].(map[string]any)
	if !ok {
		t.Fatalf("missing object %q in %v", key, msg)
	}
	return value
}

func TestOnlyOutstandingReceiptsCanStartATurn(t *testing.T) {
	p, d := open(t)
	must(t, d.Prompt("p1", "one"))
	must(t, d.Interrupt())
	if events := feed(
		t,
		p,
		d,
		`{"id":"start:somebody-else","result":{"turn":{"id":"ignore"}}}`,
	); len(events) != 0 ||
		len(p.writes) != 4 {
		t.Errorf("unknown response stole pending interrupt: %+v, %v", events, p.writes)
	}
	feed(t, p, d, accepted)
	if len(p.writes) != 5 || field(t, p.write(t, 4, p.ids[4]), "params")["turnId"] != "t1" {
		t.Errorf("interrupt: %v", p.writes)
	}
	feed(t, p, d, completed)
	if events := feed(t, p, d, accepted); len(events) != 0 {
		t.Errorf("late receipt reopened a finished turn: %v", events)
	}
	d.ExpectPrompt("p1")
	must(t, d.Prompt("p1", "one"))
	if len(p.writes) != 5 || d.UnansweredPrompts() != 0 {
		t.Errorf("redelivery counted or sent: %d, %v", d.UnansweredPrompts(), p.ids)
	}
	must(t, d.Prompt("p2", "two"))
	if msg := p.write(t, 5, "p2"); msg["method"] != "turn/start" {
		t.Fatal(msg)
	}
}

func TestReadoptAfterHolderSettledHandshakeWrites(t *testing.T) {
	p := held(t, boot+accepted+"\n")
	d, _, err := codex.Readopt(t.Context(), p, config(), session.ReadoptOptions{Owed: 1, Written: []string{"p1"}})
	must(t, err)
	defer d.Detach()
	next(t, d)
	event[session.Started](t, next(t, d).Events)
	next(t, d)
	if len(p.writes) != 0 {
		t.Errorf("repeated a settled handshake: %v", p.ids)
	}
	d.ExpectPrompt("p1")
	must(t, d.Prompt("p1", "already written"))
	if d.UnansweredPrompts() != 1 || len(p.writes) != 0 {
		t.Errorf("replayed prompt sent or counted twice: %d %v", d.UnansweredPrompts(), p.ids)
	}
	if end := event[session.TurnEnded](t, feed(t, p, d, completed)); end.Unanswered != 0 {
		t.Fatal(end)
	}
}

func TestNativeTurn(t *testing.T) {
	p, d := open(t)
	init := p.write(t, 0, "codex:initialize")
	ready := p.write(t, 1, "codex:initialized")
	thread := p.write(t, 2, "codex:thread")
	if init["method"] != "initialize" || ready["method"] != "initialized" || ready["id"] != nil ||
		thread["method"] != "thread/start" {
		t.Fatal(p.writes)
	}
	params := field(t, thread, "params")
	for k, v := range map[string]string{"model": "astra", "sandbox": "read-only", "approvalPolicy": "never", "approvalsReviewer": "user", "developerInstructions": "review this", "cwd": "/work"} {
		if params[k] != v {
			t.Errorf("thread %s: %v", k, params)
		}
	}
	d.ExpectPrompt("p1")
	must(t, d.Prompt("p1", "first"))
	if d.UnansweredPrompts() != 1 {
		t.Fatal("wrong count")
	}
	start := p.write(t, 3, "p1")
	params = field(t, start, "params")
	if start["method"] != "turn/start" || start["id"] != "start:p1" || params["threadId"] != "th" ||
		params["clientUserMessageId"] != "p1" ||
		params["effort"] != "high" || params["approvalPolicy"] != "never" ||
		field(t, params, "sandboxPolicy")["type"] != "readOnly" ||
		!reflect.DeepEqual(params["outputSchema"], map[string]any{"type": "object"}) ||
		!reflect.DeepEqual(params["input"], []any{map[string]any{"type": "text", "text": "first"}}) {
		t.Fatal(start)
	}
	got := event[session.Lifecycle](t, feed(t, p, d, accepted))
	if got.CommandUUID != "p1" || got.State != session.LifecycleStarted {
		t.Fatal(got)
	}
	must(t, d.Prompt("p2", "also"))
	steer := p.write(t, 4, "p2")
	params = field(t, steer, "params")
	if steer["method"] != "turn/steer" || params["expectedTurnId"] != "t1" || params["clientUserMessageId"] != "p2" ||
		params["outputSchema"] != nil || params["sandboxPolicy"] != nil || params["approvalPolicy"] != nil {
		t.Fatal(steer)
	}
	feed(t, p, d, `{"id":"steer:p2","result":{"turnId":"t1"}}`)
	feed(
		t,
		p,
		d,
		`{"method":"item/started","params":{"threadId":"th","turnId":"t1","item":{"id":"u1","type":"userMessage","clientId":"p1"}}}`,
	)
	text := event[session.TextDelta](
		t,
		feed(
			t,
			p,
			d,
			`{"method":"item/agentMessage/delta","params":{"threadId":"th","turnId":"t1","itemId":"m1","delta":"hi"}}`,
		),
	)
	if text.Text != "hi" || text.MessageID != "m1" {
		t.Fatal(text)
	}
	block := event[session.Block](t, feed(t, p, d, final))
	if block.Kind != session.BlockText || block.Role != "assistant" || block.MessageID != "m1" {
		t.Fatal(block)
	}
	d.ExpectPrompt("p3")
	events := feed(t, p, d, completed)
	end := event[session.TurnEnded](t, events)
	if end.IsError || end.Result != `{"status":"ok"}` || string(end.StructuredOutput) != end.Result ||
		!reflect.DeepEqual(end.Answered, []string{"p1", "p2"}) ||
		end.Unanswered != 1 ||
		d.UnansweredPrompts() != 1 {
		t.Fatalf("end: %+v", end)
	}
	d.DropPrompt("p3")
	if d.UnansweredPrompts() != 0 {
		t.Fatal("prompt remained open")
	}
}

func TestResumeAndFailure(t *testing.T) {
	cfg := config()
	cfg.Resume = "th"
	p := held(t, initialized+`{"id":77,"result":{}}`+"\n"+started)
	d, err := codex.New(t.Context(), p, cfg)
	must(t, err)
	defer d.Stop()
	req := p.write(t, 2, "codex:thread")
	if req["method"] != "thread/resume" || field(t, req, "params")["threadId"] != "th" ||
		field(t, req, "params")["excludeTurns"] != true {
		t.Fatal(req)
	}
	next(t, d)
	next(t, d)
	event[session.Started](t, next(t, d).Events)
	must(t, d.Prompt("p1", "test"))
	events := feed(t, p, d, `{"id":"start:p1","error":{"code":-32602,"message":"bad model"}}`)
	failed := event[session.TurnEnded](t, events)
	if !failed.IsError || !strings.Contains(failed.Error, "bad model") || d.UnansweredPrompts() != 0 {
		t.Fatal(failed)
	}
	if discarded := event[session.Lifecycle](
		t,
		events,
	); discarded.State != session.LifecycleDiscarded ||
		discarded.CommandUUID != "p1" {
		t.Fatal(discarded)
	}
}

func TestUnsafeOrFailedBootStops(t *testing.T) {
	for _, tc := range []struct{ prefix, reason string }{{`{"id":"codex:initialize","error":{"code":1,"message":"no auth"}}` + "\n", "no auth"}, {initialized + `{"id":"codex:thread","error":{"code":3,"message":"not found"}}` + "\n", "not found"}, {strings.Replace(boot, "readOnly", "dangerFullAccess", 1), "sandbox"}, {strings.Replace(boot, `"th"`, `"other"`, 1), "other"}} {
		cfg := config()
		cfg.Resume = "th"
		p := held(t, tc.prefix)
		_, err := codex.New(t.Context(), p, cfg)
		if err == nil || !strings.Contains(err.Error(), tc.reason) || !p.stopped {
			t.Errorf("%s: %v, stopped %v", tc.reason, err, p.stopped)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	p := held(t, "")
	_, err := codex.New(ctx, p, config())
	if !errors.Is(err, context.Canceled) || !p.stopped {
		t.Fatalf("cancel: %v", err)
	}
}

func TestReplayAndDetach(t *testing.T) {
	replay := accepted + "\n" + final + "\n" + question + "\n"
	cfg := config()
	cfg.Resume = "th"
	p := held(t, replay)
	opts := session.ReadoptOptions{From: 101, Consumed: 101 + int64(len(replay)), Written: []string{"p1"}, Owed: 1}
	d, lines, err := codex.Readopt(t.Context(), p, cfg, opts)
	must(t, err)
	defer d.Stop()
	if len(lines) != 3 || lines[0].Start != 101 || lines[2].End != opts.Consumed || d.UnansweredPrompts() != 1 ||
		len(p.writes) != 0 {
		t.Fatalf("readopt: %+v writes %v", lines, p.writes)
	}
	req := event[session.Request](t, lines[2].Events)
	must(t, d.AnswerQuestion(req.RequestID, "B"))
	if msg := p.write(
		t,
		0,
		"response:42",
	); msg["id"] != float64(42) ||
		!strings.Contains(p.writes[0], `"k":{"answers":["B"]}`) {
		t.Fatal(msg)
	}
	must(t, d.Interrupt())
	interrupt := p.write(t, 1, p.ids[1])
	if interrupt["method"] != "turn/interrupt" || field(t, interrupt, "params")["turnId"] != "t1" {
		t.Fatal(interrupt)
	}
	end := event[session.TurnEnded](t, feed(t, p, d, completed))
	if end.Unanswered != 0 || end.Result != `{"status":"ok"}` || !reflect.DeepEqual(end.Answered, []string{"p1"}) {
		t.Fatal(end)
	}
	d.SetReplayFrom(201)
	if p.replay != 201 {
		t.Fatal("replay cursor")
	}
	d.StoreConsumed(209, 207)
	if p.replay != 207 || p.consumed != 209 {
		t.Fatal("stored cursor")
	}
	must(t, d.Detach())
	must(t, d.Stop())
	if p.stopped || !p.detached {
		t.Fatal("detach stopped holder")
	}
}

func TestReadoptAcrossHandshake(t *testing.T) {
	for _, consumed := range []int{0, len(initialized), len(boot)} {
		p := held(t, boot)
		d, replayed, err := codex.Readopt(
			t.Context(),
			p,
			config(),
			session.ReadoptOptions{
				Consumed: int64(consumed),
				Written:  []string{"codex:initialize", "codex:initialized", "codex:thread"},
			},
		)
		must(t, err)
		for i := len(replayed); i < 2; i++ {
			next(t, d)
		}
		if len(p.writes) != 0 {
			t.Fatalf("repeated initialization at %d: %v", consumed, p.writes)
		}
		must(t, d.Detach())
	}
	p := held(t, boot)
	d, _, err := codex.Readopt(
		t.Context(),
		p,
		config(),
		session.ReadoptOptions{Consumed: int64(len(initialized)), Written: []string{"codex:initialize"}},
	)
	must(t, err)
	defer d.Stop()
	if !reflect.DeepEqual(p.ids, []string{"codex:initialized", "codex:thread"}) {
		t.Fatalf("partial boot: %v", p.ids)
	}
	bad := held(t, boot)
	_, _, err = codex.Readopt(t.Context(), bad, config(), session.ReadoptOptions{Consumed: 2})
	if err == nil || !bad.detached || bad.stopped {
		t.Fatalf("crossed cursor: %v", err)
	}
}

func TestSolDaybreak(t *testing.T) {
	for _, tc := range []struct {
		model, resume string
		blue, step    bool
	}{
		{"gpt-6-sol+daybreak", "", true, false},
		{"gpt-6-sol+daybreak", "", true, true},
		{"gpt-6-sol+daybreak", "th", true, false},
		{"gpt-6-sol+daybreak", "th", true, true},
		{"gpt-6-sol", "", false, false},
	} {
		cfg := config()
		cfg.Model, cfg.Resume, cfg.Step = tc.model, tc.resume, tc.step
		if tc.step {
			cfg.Schema = `{"type":"object","properties":{"status":{"type":"string"}},"required":["status"],"additionalProperties":false}`
		}
		p := held(t, strings.ReplaceAll(boot, "astra", "gpt-6-sol"))
		d, err := codex.New(t.Context(), p, cfg)
		must(t, err)
		t.Cleanup(func() { must(t, d.Stop()) })
		next(t, d)
		got := event[session.Started](t, next(t, d).Events)
		if got.Model != tc.model {
			t.Errorf("saved model %q want %q", got.Model, tc.model)
		}
		thread := field(t, p.write(t, 2, "codex:thread"), "params")
		if thread["model"] != "gpt-6-sol" || (thread["daybreakEnabled"] == true) != (tc.blue && tc.resume == "") {
			t.Errorf("thread: %v", thread)
		}
		must(t, d.Prompt("p1", "first"))
		params := field(t, p.write(t, 3, "p1"), "params")
		if tc.step {
			assertClosed(t, field(t, params, "outputSchema"), "status")
		}
		if (params["cyberAccessProgram"] == "daybreakBlue") != tc.blue {
			t.Errorf("turn: %v", params)
		}
		feed(t, p, d, accepted)
		must(t, d.Prompt("p2", "also"))
		if field(t, p.write(t, 4, "p2"), "params")["cyberAccessProgram"] != nil {
			t.Error("steer attempted to change the program")
		}
	}
}

func TestSolDaybreakTrimmedReadopt(t *testing.T) {
	cfg := config()
	cfg.Model, cfg.Resume = "gpt-6-sol+daybreak", "th"
	p := held(t, "")
	d, _, err := codex.Readopt(t.Context(), p, cfg, session.ReadoptOptions{From: 101, Consumed: 101})
	must(t, err)
	defer d.Stop()
	must(t, d.Prompt("p1", "continue"))
	if field(t, p.write(t, 0, "p1"), "params")["cyberAccessProgram"] != "daybreakBlue" {
		t.Error("lost Daybreak on readoption")
	}
	const usage = `{"method":"thread/tokenUsage/updated","params":{"threadId":"th","turnId":"t1","tokenUsage":{"total":{"inputTokens":20}}}}`
	if got := event[session.Usage](t, feed(t, p, d, usage)).Model; got != "gpt-6-sol" {
		t.Errorf("usage model = %q", got)
	}
	events := feed(t, p, d, `{"id":"start:p1","error":{"code":-32602,"message":"program unavailable"}}`)
	if block := event[session.Block](
		t,
		events,
	); block.Role != "assistant" || !block.IsError ||
		!strings.Contains(block.Text, "program unavailable") {
		t.Fatalf("missing refusal in conversation: %+v", block)
	}
	if failed := event[session.TurnEnded](
		t,
		events,
	); !failed.IsError || !strings.Contains(failed.Error, "program unavailable") ||
		d.UnansweredPrompts() != 0 ||
		len(p.writes) != 1 {
		t.Fatalf("expected one refused submission, got %+v, writes %v", failed, p.ids)
	}
}

func TestSolDaybreakRejectsOtherThreadModel(t *testing.T) {
	cfg := config()
	cfg.Model = "gpt-6-sol+daybreak"
	p := held(t, boot)
	d, err := codex.New(t.Context(), p, cfg)
	if err == nil {
		must(t, d.Stop())
		t.Fatal("accepted a different thread model for Sol + Daybreak")
	}
	if !strings.Contains(err.Error(), "astra") || len(p.writes) != 3 {
		t.Fatalf("unexpected error %v or retry %v", err, p.ids)
	}
}

func TestSolDaybreakRerouteIsTurnLocal(t *testing.T) {
	cfg := config()
	cfg.Model = "gpt-6-sol+daybreak"
	p := held(t, strings.ReplaceAll(boot, "astra", "gpt-6-sol"))
	d, err := codex.New(t.Context(), p, cfg)
	must(t, err)
	defer d.Stop()
	next(t, d)
	next(t, d)
	must(t, d.Prompt("p1", "first"))
	feed(t, p, d, accepted)
	change := feed(t, p, d, `{"method":"model/rerouted","params":{"threadId":"th","turnId":"t1","toModel":"other"}}`)
	for _, ev := range change {
		if identity, ok := ev.(session.Started); ok && identity.Model != cfg.Model {
			t.Errorf("changed saved selector: %v", identity)
		}
	}
	const usage = `{"method":"thread/tokenUsage/updated","params":{"threadId":"th","turnId":"t1","tokenUsage":{"total":{"inputTokens":20}}}}`
	if got := event[session.Usage](t, feed(t, p, d, usage)).Model; got != "other" {
		t.Errorf("rerouted usage model = %q", got)
	}
	feed(t, p, d, completed)
	if len(p.writes) != 4 {
		t.Fatal("unexpected resubmission")
	}
	must(t, d.Prompt("p2", "second"))
	params := field(t, p.write(t, 4, "p2"), "params")
	if params["model"] != "gpt-6-sol" || params["cyberAccessProgram"] != "daybreakBlue" {
		t.Errorf("next turn %v", params)
	}
	if got := event[session.Usage](t, feed(t, p, d, strings.Replace(usage, "t1", "t2", 1))).Model; got != "gpt-6-sol" {
		t.Errorf("next usage model = %q", got)
	}
}

func TestDaybreakStepRefusalIsFinal(t *testing.T) {
	cfg := config()
	cfg.Step, cfg.Model = true, codex.SolDaybreak
	p := held(t, strings.ReplaceAll(boot, "astra", "gpt-6-sol"))
	d, err := codex.New(t.Context(), p, cfg)
	must(t, err)
	defer d.Stop()
	next(t, d)
	next(t, d)
	must(t, d.Prompt("p1", "review"))
	ended := event[session.TurnEnded](
		t,
		feed(t, p, d, `{"id":"start:p1","error":{"code":-32602,"message":"program unavailable"}}`),
	)
	if !ended.IsError || ended.TerminalReason != "submission_refused" || ended.Result != "program unavailable" {
		t.Fatalf("refusal must survive step recovery: %+v", ended)
	}
}
