package enginehost

import (
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/roles/rolestest"

	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestExecutionTraceRestart(t *testing.T) {
	ctx := t.Context()
	st, path := openStore(t)
	addSessions(t, st, "parent")
	path = ledger.Path(path)
	now := time.UnixMilli(10101)
	var w *Writer
	var usage *ledger.Ledger
	restart := func() func() {
		t.Helper()
		var err error
		usage, err = ledger.Open(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		w = NewWriter(WriterConfig{Applier: st, Usage: usage, Now: func() time.Time { return now }})
		stop := startRun(t, w)
		return func() { stop(); usage.Close() }
	}
	commit := func(id string, ops ...store.EngineOp) {
		t.Helper()
		if err := w.Commit(ctx, id, ops...); err != nil {
			t.Fatal(err)
		}
		now = now.Add(11 * time.Millisecond)
	}
	stop := restart()
	for _, id := range []string{"child", "other"} {
		commit(
			id,
			store.EngineAdd{ID: id, Kind: "step", State: "working", Harness: "claude", Model: "chosen", Effort: "high"},
			store.StepAdd{ID: id, Agent: "role-" + id, Caller: store.Caller{Session: "parent"}, Prompt: "secret"},
			store.EnginePrompt{ID: id, WriteID: "write-" + id, Text: "secret", Sender: "brief"},
			store.EngineSet{ID: id, Changes: store.EngineChanges{ClaudeSession: new("thread-" + id)}},
		)
		commit(
			id,
			store.EnginePromptState{ID: id, WriteID: "write-" + id, State: "started"},
			store.EngineBlock{
				ID:        id,
				Role:      "assistant",
				Kind:      "tool_call",
				ToolUseID: "shared",
				Name:      "Bash",
				Input:     "secret",
			},
		)
	}
	stop()
	stop = restart()
	defer stop()
	commit(
		"child",
		store.EngineBlock{ID: "child", Kind: "tool_result", ToolUseID: "shared", Content: "secret", IsError: true},
		store.EngineTurnEnded{ID: "child", Answered: []string{"write-child"}, OwnerInterrupted: true},
		store.StepLoop{ID: "child", Stage: "checks", StageFrom: now},
	)
	commit(
		"child",
		store.StepReturn{ID: "child", Result: "{}", Checks: []store.StepCheck{{OK: false}}},
		store.StepLoop{ID: "child", Stage: "checks", StageFrom: now},
	)
	commit("child", store.StepLoop{ID: "child", Stage: "held", StageFrom: now})
	commit("child", store.StepEnd{ID: "child", End: "stopped"})
	commit("other", store.EngineUntrack{ID: "other"})
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, clause := range []string{
		"kind='command' AND outcome='failed' AND ended_ms-started_ms=33",
		"kind='queue' AND ended_ms-started_ms=11",
		"kind='turn' AND outcome='interrupted' AND first_ms=10112",
		"kind='checks' AND ended_ms-started_ms=11 AND outcome='failed'",
		"kind='checks'",
		"kind='held' AND ended_ms-started_ms=11",
	} {
		var n int
		err = db.QueryRow(`SELECT count(*) FROM llm_trace WHERE session_id='child' AND parent_id='parent' AND step_id='child' AND role='role-child' AND step_outcome='stopped' AND ` + clause).
			Scan(&n)
		if err != nil || n != 1 {
			t.Errorf("%s: %d %v", clause, n, err)
		}
	}
	var n int
	if err = db.QueryRow(`SELECT count(*) FROM llm_trace WHERE session_id='other' AND kind='command' AND outcome='abandoned'`).
		Scan(&n); err != nil ||
		n != 1 {
		t.Errorf("lost holder: %d %v", n, err)
	}
}

func TestHelperTrace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.db")
	l, err := ledger.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	h := NewHaiku(
		HaikuConfig{
			Claude: haikuWriteFake(
				t,
				haikuDir(t),
				haikuFake{
					stdout: `{"type":"result","session_id":"helper-thread","uuid":"summary","usage":{"input_tokens":1,"output_tokens":0},"subtype":"success","is_error":false,"structured_output":{"verdict":"ok"}}`,
				},
			),
			Environ: haikuEnviron(),
			Usage:   l,
		},
	)
	if _, err = h.Call(t.Context(), haikuSchema, "private input"); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err = db.QueryRow(`SELECT count(*) FROM llm_trace WHERE kind='helper' AND session_id IS NOT NULL AND session_id IN(SELECT session_id FROM llm_trace WHERE kind='claude_summary' AND output_tokens=0) AND outcome='success' AND ended_ms>=started_ms AND request_id IS NULL`).
		Scan(&n); err != nil ||
		n != 1 {
		t.Fatalf("helper: %d %v", n, err)
	}
}

func TestInferenceHeldStep(t *testing.T) {
	ctx := t.Context()
	st, path := openStore(t)
	l, err := ledger.Open(ctx, ledger.Path(path))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	w := NewWriter(WriterConfig{Applier: st, Usage: l})
	stop := startRun(t, w)
	defer stop()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	config := filepath.Join(home, ".config")
	rolestest.Write(t, config, reviewerRole("check"))
	fake := filepath.Join(home, "fake")
	source, err := os.ReadFile("testdata/fakeclaude.sh")
	if err != nil {
		t.Fatal(err)
	}
	script := strings.Replace(
		string(source),
		`text_block 0 "fake reply $n" "fake " "reply $n"`,
		`text_block 0 "first" "first"
 echo '{"type":"system","subtype":"api_retry","attempt":1,"max_retries":2,"retry_delay_ms":25,"error_status":429,"error":"private"}'
 text_block 1 "second" "second"`,
		1,
	)
	if err = os.WriteFile(fake, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	m := newHostedManager(
		t,
		Config{
			Shell:       sh,
			Claude:      fake,
			Environ:     []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "XDG_CONFIG_HOME=" + config},
			Writer:      w,
			NativeUsage: l,
			Store:       st,
		},
	)
	defer m.Close()
	observer := newStepRoleObserver()
	dir := t.TempDir()
	add := store.StepAdd{ID: stepA, Agent: "reviewer", Prompt: "private", Workspace: dir}
	if err = m.StartStep(
		ctx,
		StepSession{
			ID:       stepA,
			Agent:    add.Agent,
			Dir:      dir,
			Prompt:   add.Prompt,
			Observer: observer,
			Ops:      []store.EngineOp{add},
		},
	); err != nil {
		t.Fatal(err)
	}
	observer.awaitReturn(t)
	if err = m.Continue(ctx, stepA, StepPrompt{Text: "retry", Round: 1, Sender: store.PromptSenderEngine}); err != nil {
		t.Fatal(err)
	}
	observer.awaitReturn(t)
	db, err := sql.Open("sqlite3", ledger.Path(path))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for clause, want := range map[string]int{
		"kind='context' AND ended_ms>=started_ms":                                                     1,
		"kind='launch' AND outcome='success'":                                                         1,
		"kind='turn' AND outcome='success'":                                                           2,
		"kind='turn' AND retry_of IS NOT NULL":                                                        1,
		"kind='retry' AND outcome='resumed' AND ended_ms>=started_ms":                                 2,
		"kind='claude_summary' AND usage_state='complete' AND output_tokens=0 AND request_id IS NULL": 2,
	} {
		var count int
		if err = db.QueryRow(`SELECT count(*) FROM llm_trace WHERE step_id=? AND role='reviewer' AND `+clause, stepA).
			Scan(&count); err != nil ||
			count != want {
			t.Errorf("%s: %d, %v", clause, count, err)
		}
	}
}

func TestInferenceQueued(t *testing.T) {
	ctx := t.Context()
	st, path := openStore(t)
	l, err := ledger.Open(ctx, ledger.Path(path))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	clock := newSessionClock(time.UnixMilli(1000))
	w := NewWriter(WriterConfig{Applier: st, Usage: l, Now: clock.Now})
	stop := startRun(t, w)
	defer stop()
	const id = "queue"
	commit := func(ops ...store.EngineOp) {
		t.Helper()
		if err := w.Commit(ctx, id, ops...); err != nil {
			t.Fatal(err)
		}
		clock.advance(100 * time.Millisecond)
	}
	prompt := func(ref string) store.EnginePrompt {
		return store.EnginePrompt{ID: id, WriteID: ref, Text: "input", Sender: "owner"}
	}
	take := func(ref string) store.EnginePromptState {
		return store.EnginePromptState{ID: id, WriteID: ref, State: store.PromptStarted}
	}
	output := store.EngineBlock{ID: id, Role: "assistant", Kind: "text", Text: "private"}
	commit(store.EngineAdd{ID: id, Kind: "engine", State: "working"}, prompt("a"))
	commit(output, store.EngineTurnEnded{ID: id, Origin: "task-notification"})
	commit(take("a"), prompt("b"))
	commit(output, store.EngineTurnEnded{ID: id, Answered: []string{"a"}, IsError: true})
	commit(take("b"))
	commit(output, store.EngineRequest{ID: id, RequestID: "1"}, store.EngineRequest{ID: id, RequestID: "2"})
	commit(
		store.EngineRequestCancelled{ID: id, RequestID: "1"},
		store.EngineSet{ID: id, Changes: store.EngineChanges{Question: new("")}},
	)
	commit(store.EngineRequestCancelled{ID: id, RequestID: "2"})
	commit(store.EngineTurnEnded{ID: id, Answered: []string{"b"}})
	db, err := sql.Open("sqlite3", ledger.Path(path))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, clause := range []string{
		"kind='turn' AND ref='a' AND first_ms=1300 AND outcome='failed' AND ended_ms=1300",
		"kind='queue' AND ref='a' AND ended_ms=1200",
		"kind='queue' AND ref='b' AND turn_id='b' AND ended_ms=1400",
		"kind='turn' AND ref='b' AND first_ms=1500",
		"kind='wait' AND ref='2' AND ended_ms=1700 AND outcome='canceled'",
	} {
		var n int
		if err = db.QueryRow("SELECT count(*) FROM llm_trace WHERE " + clause).Scan(&n); err != nil || n != 1 {
			t.Errorf("%s: %d %v", clause, n, err)
		}
	}
}

func TestInferenceHelperDeadline(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.db")
	l, err := ledger.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	h := NewHaiku(
		HaikuConfig{
			Claude:  haikuWriteFake(t, haikuDir(t), haikuFake{extra: "exec sleep 30"}),
			Environ: haikuEnviron(),
			Timeout: time.Nanosecond,
			Usage:   l,
		},
	)
	if _, err = h.Call(t.Context(), haikuSchema, "private"); err == nil {
		t.Fatal("expected timeout")
	}
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var outcome, failure string
	if err = db.QueryRow("SELECT outcome,failure FROM llm_trace WHERE kind='helper'").
		Scan(&outcome, &failure); err != nil || outcome != "timeout" ||
		failure != "deadline" {
		t.Fatalf("helper deadline: %s %s %v", outcome, failure, err)
	}
}
