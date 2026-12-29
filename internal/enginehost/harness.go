package enginehost

import (
	"cmp"
	"context"
	"fmt"

	"github.com/joshsymonds/orrery/internal/engine/codex"
	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/store"
)

// Sessions created before harness selection always ran Claude.
func savedHarness(row store.EngineRow) string {
	return cmp.Or(row.Harness, roles.HarnessClaude)
}

func savedThread(row store.EngineRow) string {
	if roles.Native(row.Harness) {
		return row.NativeThread
	}
	return row.ClaudeSession
}

func savedSelection(row store.EngineRow) spawnSpec {
	return spawnSpec{
		harness:  savedHarness(row),
		threadID: savedThread(row),
		model:    row.Model,
		effort:   row.Effort,
		step:     row.Kind == store.KindStep,
	}
}

func savedRecorder(row store.EngineRow) *recorder {
	r := newRecorder(row.ID)
	r.harness, r.threadID, r.model = savedHarness(row), savedThread(row), row.Model
	return r
}

// A final spool and a settled follow record against the same saved identity as a live replay.
func replaySession(row store.EngineRow, sess *session.Attached) *liveSession {
	return &liveSession{
		id: row.ID, dir: row.Dir, hostName: row.Host, model: row.Model, effort: row.Effort,
		sess: sess, rec: savedRecorder(row), requests: map[string]struct{}{},
	}
}

// Use one decoder for both a live holder's replay and the final bytes of a gone one.
func (sp spawnSpec) readopt(
	ctx context.Context,
	process session.Process,
	row store.EngineRow,
	opts session.ReadoptOptions,
	drain bool,
) (*session.Attached, []session.Line, error) {
	if err := roles.CheckHarness(sp.harness); err != nil {
		return nil, nil, fmt.Errorf("harness %q: %w", sp.harness, err)
	}
	var driver session.Driver
	var lines []session.Line
	var err error
	if sp.harness == roles.HarnessCodex {
		cfg := holderhost.CodexConfig(sp.launchSpec(row.ID, row.Dir))
		cfg.Drain = drain
		driver, lines, err = codex.Readopt(ctx, process, cfg, opts)
	} else {
		opts.Bridge = roles.Bridged(sp.harness)
		driver, lines, err = session.Readopt(ctx, process, opts)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("harness %q: %w", sp.harness, err)
	}
	return &session.Attached{Driver: driver, Harness: sp.harness}, lines, nil
}

// Only explicit Codex conversations can use the preset. Keep ordinary aliases and step validation unchanged.
func checkConversationModel(harness, model string) error {
	if harness == roles.HarnessCodex && model == codex.SolDaybreak {
		return nil
	}
	return checkModel(model)
}
