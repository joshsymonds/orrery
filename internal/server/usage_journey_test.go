package server_test

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/roles/rolestest"
	"github.com/joshsymonds/orrery/internal/store"
)

type journeyObserver struct {
	returned chan session.TurnEnded
	exited   chan string
}

func (o journeyObserver) Event(session.Event)         {}
func (o journeyObserver) Done(session.TurnEnded) bool { return false }
func (o journeyObserver) Return(e session.TurnEnded)  { o.returned <- e }
func (o journeyObserver) Exited(reason string)        { o.exited <- reason }

func TestInferenceUsageJourney(t *testing.T) {
	path := filepath.Join(t.TempDir(), "orrery.db")
	st := openEventStore(t, path)
	dir := t.TempDir()
	sample := `{"inputTokens":40,"cachedInputTokens":15,"outputTokens":8,"reasoningOutputTokens":3}`
	runUsageStep(
		t,
		st,
		path,
		dir,
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		"research",
		`{"reports":[`+sample+","+sample+`],"end":"completed"}`,
	)
	client := modelTotalsClient(t, path, ledger.Path(path))
	rows := modelTotalsSpan(t, client, 0, 1<<40)
	if len(rows) != 1 || rows[0].GetSessionKind() != "step" || rows[0].GetRole() != "research" ||
		rows[0].GetModel() != "gpt-6.3-astra" ||
		rows[0].GetRequests() != 1 ||
		rows[0].GetInputTokens() != 25 ||
		rows[0].GetCacheReadTokens() != 15 ||
		rows[0].GetOutputTokens() != 8 ||
		rows[0].GetUnbilledRequests() != 1 ||
		rows[0].GetListCostNanoUsd() <= 0 {
		t.Fatalf("usage after first step: %v", rows)
	}
	if rows[0].GetReasoningTokens() != 3 || rows[0].GetReasoningReports() != 1 || rows[0].GetCompleteUsage() != 1 {
		t.Errorf("missing reasoning subset in usage: %v", rows)
	}
	checkUsageWork(t, dir, 1)
	t.Run("restartReplayAndInterrupt", func(t *testing.T) {
		runUsageStep(
			t,
			st,
			path,
			dir,
			"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
			"verify",
			`{"reports":[`+sample+`,{"inputTokens":41},{"inputTokens":41,"cachedInputTokens":15,"outputTokens":8,"reasoningOutputTokens":3}],"end":"interrupted"}`,
		)
		rows := modelTotalsSpan(t, modelTotalsClient(t, path, ledger.Path(path)), 0, 1<<40)
		if len(rows) != 2 || rows[0].GetRole() != "research" || rows[0].GetRequests() != 1 ||
			rows[0].GetInputTokens() != 25 ||
			rows[0].GetOutputTokens() != 8 ||
			rows[1].GetRole() != "verify" ||
			rows[1].GetRequests() != 1 ||
			rows[1].GetInputTokens() != 1 ||
			rows[1].GetOutputTokens() != 0 {
			t.Errorf("replayed usage: %v", rows)
		}
		if got := sessionTotals(
			t,
			client,
			"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		); len(got) != 1 || got[0].GetRequests() != 1 || got[0].GetInputTokens() != 1 ||
			got[0].GetOutputTokens() != 0 {
			t.Errorf("per-step totals: %v", got)
		}
		db, err := sql.Open("sqlite3", ledger.Path(path)+"?mode=ro")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		for clause, want := range map[string]int{
			"kind='context' AND requested_model='chatgpt/test' AND routed_model='gpt-6.3-astra'": 1,
			"kind='turn' AND outcome='interrupted'":                                              1,
			"kind='codex_partial' AND request_id IS NULL AND cumulative_input=41 AND cumulative_output IS NULL AND output_tokens IS NULL AND usage_state='partial'": 1,
			"kind='codex_advance' AND output_tokens=0 AND input_tokens=1 AND started_ms IS NULL":                                                                    1,
			"kind IN ('tool','checks','retry')": 0,
		} {
			var n int
			if err = db.QueryRow("SELECT count(*) FROM llm_trace WHERE step_id='bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb' AND " + clause).
				Scan(&n); err != nil ||
				n != want {
				t.Errorf("%s: %d %v", clause, n, err)
			}
		}
		checkUsageWork(t, dir, 2)
	})
}

func checkUsageWork(t *testing.T, dir string, count int) {
	t.Helper()
	for file, needle := range map[string]string{"launches": "\n", "requests": `"turn/start"`} {
		b, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil || bytes.Count(b, []byte(needle)) != count {
			t.Fatalf("%s: %s, %v", file, b, err)
		}
	}
}

func runUsageStep(t *testing.T, st *store.Store, path, dir, id, agent, reports string) {
	t.Helper()
	home := t.TempDir()
	script, err := filepath.Abs("../holderhost/testdata/codex.py")
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{filepath.Join(home, "codex"): "#!/bin/sh\nexec python3 -I \"" + script + "\" \"$@\"\n", filepath.Join(dir, "reports.json"): reports} {
		if err = os.WriteFile(name, []byte(data), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", home+":"+os.Getenv("PATH"))
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(home, ".config")
	rolestest.Write(
		t,
		config,
		roles.Role{Name: agent, Harness: roles.HarnessClaude, Model: "chatgpt/test", Effort: "high", Prompt: "Check."},
	)
	if err = os.WriteFile(
		filepath.Join(config, "orrery", "routing.toml"),
		[]byte("[models]\n\"chatgpt/test\" = \"gpt-6.3-astra\"\n"),
		0600,
	); err != nil {
		t.Fatal(err)
	}
	env := []string{
		"HOME=" + home,
		"PATH=" + os.Getenv("PATH"),
		"XDG_CONFIG_HOME=" + config,
		"ORRERY_SOCKET=" + filepath.Join(home, "socket"),
	}
	state, err := journeyRoot()
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(state)
	local := holderhost.NewLocal(holderhost.LocalConfig{Shell: sh, Environ: env, StateDir: state})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	l, err := ledger.Open(ctx, ledger.Path(path))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	writer := enginehost.NewWriter(enginehost.WriterConfig{Applier: st, Usage: l})
	stopped := make(chan struct{})
	go func() { defer close(stopped); writer.Run(ctx) }()
	defer func() { cancel(); <-stopped }()
	m := enginehost.NewManager(
		enginehost.Config{
			HostName:    "local",
			Hosts:       map[string]holderhost.Host{"local": local},
			Writer:      writer,
			NativeUsage: l,
			Store:       st,
			Environ:     env,
		},
	)
	defer m.Close()
	observer := journeyObserver{make(chan session.TurnEnded, 2), make(chan string, 1)}
	add := store.StepAdd{ID: id, Agent: agent, Prompt: "Check.", Workspace: dir}
	if err = m.StartStep(
		ctx,
		enginehost.StepSession{
			ID:       id,
			Dir:      dir,
			Agent:    agent,
			Prompt:   add.Prompt,
			ReadOnly: true,
			Observer: observer,
			Ops:      []store.EngineOp{add},
		},
	); err != nil {
		t.Fatal(err)
	}
	defer local.Clear(ctx, id)
	select {
	case <-observer.returned:
	case reason := <-observer.exited:
		t.Fatalf("early exit: %s", reason)
	}
	if err = m.Stop(ctx, id); err != nil {
		t.Fatal(err)
	}
}

// A full subtest path plus the holder ID exceeds the Unix socket path limit.
func journeyRoot() (string, error) { return os.MkdirTemp("", "journey-") }
