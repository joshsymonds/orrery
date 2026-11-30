package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/joshsymonds/orrery/internal/conversation"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// questionAsked is the what of the design log line that asks a question.
const questionAsked = "asked"

// toolCall is the tool_call an engine_block event carries, as far as a design notice reads it: its kind, the tool it
// calls and that call's input. It is the JSON engineBlockPayload writes.
type toolCall struct {
	Kind  string `json:"kind"`
	Name  string `json:"name"`
	Input string `json:"input"`
}

// DesignNoticeKey names the design part a design notice is about, as design_notices_told keys it: the design and each
// part the notice names. A part the notice does not name is "".
type DesignNoticeKey struct {
	Design, DesignEpic, DesignContract, DesignQuestion, DesignStep string
}

// ShippedEpicPhase reports whether an epic in phase has shipped: released, done or closed_shipped, the phases of an
// epic a held epic's predecessor ships in.
func ShippedEpicPhase(phase string) bool {
	return ShippedPhase(phase)
}

// DesignNoticesTold returns the design notice keys already told, in key order.
func (s *Store) DesignNoticesTold(ctx context.Context) ([]DesignNoticeKey, error) {
	rows, err := sqlcgen.New(s.read).ListDesignNoticesTold(ctx)
	if err != nil {
		return nil, fmt.Errorf("list told design notices: %w", err)
	}
	keys := make([]DesignNoticeKey, 0, len(rows))
	for _, row := range rows {
		keys = append(keys, DesignNoticeKey{
			Design: row.Design, DesignEpic: row.Epic, DesignContract: row.Contract, DesignQuestion: row.Question,
			DesignStep: row.Step,
		})
	}
	return keys, nil
}

// MarkDesignNoticeTold records at as the time the design notice keyed by key was told. A key already told keeps the
// time it was first told.
func (s *Store) MarkDesignNoticeTold(ctx context.Context, key DesignNoticeKey, at time.Time) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := queries.InsertDesignNoticeTold(ctx, sqlcgen.InsertDesignNoticeToldParams{
			Design: key.Design, Epic: key.DesignEpic, Contract: key.DesignContract, Question: key.DesignQuestion,
			Step: key.DesignStep, Told: at.Unix(),
		}); err != nil {
			return fmt.Errorf("mark design notice of %s told: %w", key.Design, err)
		}
		return nil
	})
}

// DesignQuestionMessage returns the seq of the engine_design event of design's working conversation that logs question
// seq of design as asked, or 0 when there is none: when no such event is stored, or when the design names no working
// conversation.
func (s *Store) DesignQuestionMessage(ctx context.Context, design string, seq int64) (int64, error) {
	asked := fmt.Sprintf("Q%d", seq)
	var message int64
	err := s.readDesignNotices(ctx, func(queries *sqlcgen.Queries) error {
		events, err := designConversationEvents(ctx, queries, design, EventEngineDesign)
		if err != nil {
			return err
		}
		for _, event := range events {
			var line orreryv1.EngineDesign
			if err = protojson.Unmarshal([]byte(event.Payload), &line); err != nil {
				return fmt.Errorf("decode %s event %d of design %s: %w", EventEngineDesign, event.Seq, design, err)
			}
			if line.GetWhat() == questionAsked && slices.Contains(line.GetIds(), asked) {
				message = event.Seq
				return nil
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return message, nil
}

// DesignContractMessage returns the seq of the newest engine_block tool call of design's working conversation that
// writes contract, as conversation.WrittenContract reads the call, or 0 when there is none.
func (s *Store) DesignContractMessage(ctx context.Context, design, contract string) (int64, error) {
	var message int64
	err := s.readDesignNotices(ctx, func(queries *sqlcgen.Queries) error {
		events, err := designConversationEvents(ctx, queries, design, EventEngineBlock)
		if err != nil {
			return err
		}
		for _, event := range events {
			var call toolCall
			if err = json.Unmarshal([]byte(event.Payload), &call); err != nil {
				return fmt.Errorf("decode %s event %d of design %s: %w", EventEngineBlock, event.Seq, design, err)
			}
			if call.Kind == "tool_call" &&
				conversation.WrittenContract(call.Name, json.RawMessage(call.Input)) == contract {
				message = event.Seq
				return nil
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return message, nil
}

// designConversationEvents returns the events of kind in the working conversation of design, newest first. A design
// that is not stored has none: a design with no working conversation has no events to read.
func designConversationEvents(
	ctx context.Context,
	queries *sqlcgen.Queries,
	design, kind string,
) ([]sqlcgen.Event, error) {
	session, err := readDesignConversation(ctx, queries, design)
	if errors.Is(err, ErrNoDesign) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read working conversation of design %s: %w", design, err)
	}
	events, err := queries.SessionEventsOfKind(ctx, sqlcgen.SessionEventsOfKindParams{Session: session, Kind: kind})
	if err != nil {
		return nil, fmt.Errorf("list %s events of design %s: %w", kind, design, err)
	}
	return events, nil
}

// readDesignNotices runs read in one read transaction on the read pool, so the reads it makes describe the same moment.
func (s *Store) readDesignNotices(ctx context.Context, read func(queries *sqlcgen.Queries) error) error {
	tx, err := s.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return fmt.Errorf("begin design notice read: %w", err)
	}
	if err = read(sqlcgen.New(tx)); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("end design notice read: %w", err)
	}
	return nil
}
