package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/joshsymonds/vada/internal/store/sqlcgen"
)

// SessionLocation identifies one workspace and the harness selected for it.
type SessionLocation struct {
	Host    string `json:"host"`
	Dir     string `json:"dir"`
	Harness string `json:"harness"`
	Model   string `json:"model"`
	Effort  string `json:"effort"`
}

// PlacementInput is an owner message withheld from the outgoing holder.
type PlacementInput struct {
	Text          string `json:"text"`
	PromptID      string `json:"promptId"`
	WriteID       string `json:"writeId"`
	Client        string `json:"client"`
	OwnerVerified bool   `json:"ownerVerified"`
}

// SessionPlacement retains the checkpoint independently of the latest requested move.
type SessionPlacement struct {
	InstructionSeq       int64            `json:"instructionSeq,omitempty"`
	RequestDigest        []byte           `json:"requestDigest,omitempty"`
	PlacementReason      string           `json:"-"`
	Seq                  int64            `json:"-"`
	State                string           `json:"-"`
	StateReason          string           `json:"-"`
	Reachable            bool             `json:"-"`
	ID                   string           `json:"id"`
	Operation            string           `json:"operation"`
	Phase                string           `json:"phase"`
	Reason               string           `json:"reason"`
	RequestHarness       string           `json:"requestHarness"`
	RequestModel         string           `json:"requestModel"`
	Revision             string           `json:"revision"`
	Generation           int64            `json:"generation"`
	ActualGeneration     int64            `json:"actualGeneration"`
	CheckpointGeneration int64            `json:"checkpointGeneration"`
	Actual               SessionLocation  `json:"actual"`
	Desired              SessionLocation  `json:"desired"`
	Source               SessionLocation  `json:"source"`
	Checkpoint           SessionLocation  `json:"checkpoint"`
	Queue                []PlacementInput `json:"queue"`
}

// Placements returns the latest placement for each session with an explicit move.
func (s *Store) Placements(ctx context.Context) ([]SessionPlacement, error) {
	rows, err := sqlcgen.New(s.read).CurrentPlacements(ctx)
	if err != nil {
		return nil, fmt.Errorf("read placements: %w", err)
	}
	var out []SessionPlacement
	for _, r := range rows {
		var p SessionPlacement
		if err = json.Unmarshal([]byte(r.Payload), &p); err != nil {
			return nil, fmt.Errorf("decode placement: %w", err)
		}
		p.Seq = r.Seq
		out = append(out, p)
	}
	return out, nil
}

// Placement returns the latest move or the zero value before the first move.
func (s *Store) Placement(ctx context.Context, id string) (SessionPlacement, error) {
	r, err := sqlcgen.New(s.read).LatestPlacement(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return SessionPlacement{}, nil
	}
	if err != nil {
		return SessionPlacement{}, fmt.Errorf("read placement: %w", err)
	}
	var p SessionPlacement
	if err = json.Unmarshal([]byte(r.Payload), &p); err != nil {
		return p, fmt.Errorf("decode placement: %w", err)
	}
	p.Seq = r.Seq
	return p, nil
}

// SavePlacement switches the row, resets disposable harness identity and releases
// queued owner messages together. A retry can never switch the same cursor twice.
type SavePlacement struct {
	Placement SessionPlacement
	Switch    bool
}

func (op SavePlacement) applyEngine(ctx context.Context, q *sqlcgen.Queries, now time.Time) error {
	p := op.Placement
	prev, err := q.LatestPlacement(ctx, p.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("placement cursor: %w", err)
	}
	if prev.Seq != p.Seq {
		return errors.New("stale placement cursor")
	}
	if failure := p.checkInstruction(ctx, q, prev); failure != nil {
		return failure
	}
	if op.Switch {
		if failure := p.switchHost(ctx, q, now); failure != nil {
			return failure
		}
	}
	return appendEnginePayload(ctx, q, p.ID, "session_placement", p, now)
}

func (p *SessionPlacement) checkInstruction(
	ctx context.Context,
	q *sqlcgen.Queries,
	prev sqlcgen.LatestPlacementRow,
) error {
	if len(p.RequestDigest) == 0 {
		return nil
	}
	var prior SessionPlacement
	if prev.Seq != 0 {
		if err := json.Unmarshal([]byte(prev.Payload), &prior); err != nil {
			return fmt.Errorf("read move instruction: %w", err)
		}
	}
	if p.Generation != prior.Generation {
		seq, _, err := designInstruction(ctx, q, p.ID)
		if err != nil || seq != p.InstructionSeq || seq <= prior.InstructionSeq {
			return errors.New("owner instruction changed before recording the move")
		}
	}
	return nil
}

func (p *SessionPlacement) switchHost(ctx context.Context, q *sqlcgen.Queries, now time.Time) error {
	d := p.Desired
	n, e := q.SwitchSession(
		ctx,
		sqlcgen.SwitchSessionParams{
			ID:         p.ID,
			Host:       d.Host,
			Dir:        d.Dir,
			Harness:    d.Harness,
			Model:      d.Model,
			Effort:     d.Effort,
			KeepNative: d.Host == p.Source.Host && p.RequestHarness == "" && p.RequestModel == "",
			SourceHost: p.Source.Host,
			SourceDir:  p.Source.Dir,
		},
	)
	if e != nil {
		return fmt.Errorf("switch session: %w", e)
	}
	if n != 1 {
		return errors.New("source changed or still active")
	}
	if err := setPlacementReason(ctx, q, p.ID, "Owner move"); err != nil {
		return err
	}
	for _, input := range p.Queue {
		msg := EnginePrompt{
			ID:            p.ID,
			Text:          input.Text,
			PromptID:      input.PromptID,
			WriteID:       input.WriteID,
			Client:        input.Client,
			OwnerVerified: input.OwnerVerified,
			Sender:        PromptSenderOwner,
		}
		if writeErr := msg.applyEngine(ctx, q, now); writeErr != nil {
			return writeErr
		}
		state := EnginePromptState{ID: p.ID, WriteID: msg.WriteID, State: PromptQueued}
		if writeErr := state.applyEngine(ctx, q, now); writeErr != nil {
			return writeErr
		}
	}
	p.Queue = nil
	p.Actual = d

	return nil
}

func setPlacementReason(ctx context.Context, q *sqlcgen.Queries, id, reason string) error {
	if err := q.SetPlacementReason(ctx, sqlcgen.SetPlacementReasonParams{SessionID: id, Reason: reason}); err != nil {
		return fmt.Errorf("set placement reason for %s: %w", id, err)
	}
	return nil
}

// SessionHistory reads the caller's retained transcript in reverse sequence order.
func (s *Store) SessionHistory(ctx context.Context, id string, before int64, count int32) ([]EngineEvent, error) {
	rows, err := sqlcgen.New(s.read).
		PlacementHistory(ctx, sqlcgen.PlacementHistoryParams{SessionID: id, Seq: before, Limit: count})
	if err != nil {
		return nil, fmt.Errorf("read prior session: %w", err)
	}
	var events []EngineEvent
	for _, r := range rows {
		events = append(events, EngineEvent{Seq: r.Seq, Kind: r.Kind, Payload: r.Payload})
	}
	return events, nil
}

// PlacementContext reads the conversation's durable opening, summary and last answer.
func (s *Store) PlacementContext(ctx context.Context, id string) (string, string, string, error) {
	r, err := sqlcgen.New(s.read).PlacementContext(ctx, id)
	if err != nil {
		return "", "", "", fmt.Errorf("read handoff: %w", err)
	}
	return r.FirstPromptText, r.ConversationSummary, r.LatestReply, nil
}
