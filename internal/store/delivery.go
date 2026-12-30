package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/joshsymonds/vada/internal/store/sqlcgen"
)

// ErrDeliveryConflict reports a SaveDeliveryVersion that does not follow the stored record: its version is not the next one,
// or it reopens a closed record. Read the record again before deciding what to save.
var ErrDeliveryConflict = errors.New("delivery changed since it was read")

// DeliveryRecord is one Design as the store holds it. Data is the controller's serialized protobuf state, with the
// current status, knowledge and obligations. History and operation receipts append in the same transaction. The store
// never reads Data. Closed is set once the Design's mandate has ended.
type DeliveryRecord struct {
	ID      string
	Version int64
	Data    []byte
	Closed  bool
}

// Delivery returns the record with id, closed or not. It returns false and no error when no record has id.
func (s *Store) Delivery(ctx context.Context, id string) (DeliveryRecord, bool, error) {
	row, err := sqlcgen.New(s.read).GetDelivery(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return DeliveryRecord{}, false, nil
	}
	if err != nil {
		return DeliveryRecord{}, false, fmt.Errorf("get delivery %s: %w", id, err)
	}
	return DeliveryRecord(row), true, nil
}

// OpenDeliveryIDs returns the id of every record that is not closed, in order. It never reads Data, so its cost does
// not grow with the Designs' histories.
func (s *Store) OpenDeliveryIDs(ctx context.Context) ([]string, error) {
	ids, err := sqlcgen.New(s.read).ListOpenDeliveryIDs(ctx)
	if err != nil {
		return nil, fmt.Errorf("list open delivery ids: %w", err)
	}
	return ids, nil
}

// DeliveryHistory reads immutable batches through the version of the caller's
// snapshot. A concurrent later commit cannot change the result.
func (s *Store) DeliveryHistory(ctx context.Context, id string, version int64) ([][]byte, error) {
	batches, err := sqlcgen.New(s.read).
		DeliveryHistory(ctx, sqlcgen.DeliveryHistoryParams{DesignID: id, Version: version})
	if err != nil {
		return nil, fmt.Errorf("read delivery history: %w", err)
	}
	return batches, nil
}

// SaveDeliveryVersion stores record as version record.Version of its Design, in one transaction. Version 1 inserts the
// record, and version n replaces version n-1. Any other stored version, an insert over an existing record, and a save
// that reopens a closed record are refused with an error that matches ErrDeliveryConflict, and store nothing. A closed
// record still takes later versions that keep it closed, so a late fact can join its history. An empty id is
// ErrEmptyRowID.
//
// An error that matches ErrCommitUnknown leaves open whether the save committed. Read the record to find out.
func (s *Store) SaveDeliveryVersion(
	ctx context.Context,
	record DeliveryRecord,
	history []byte,
	outputs map[string][]byte,
) error {
	return s.SaveDeliveryDecision(ctx, record, history, outputs, nil)
}

// DeliveryInstruction pins the owner prompt and any repository defaults read for a decision.
type DeliveryInstruction struct {
	Session string
	Seq     int64
	// Only an authenticated private Director message can proceed without a prompt.
	AllowAbsent bool
	// Repository is the full delivery row key. Version zero pins its absence.
	Repository        string
	RepositoryVersion int64
	Handoff           *DeliveryHandoff
}

// DeliveryHandoff pins the set used to resolve a conversation and the
// destination's owner turn. A move, rename or new match must not redirect it.
type DeliveryHandoff struct {
	project     sqlcgen.HandoffSessionsParams
	Sessions    []sqlcgen.HandoffSessionsRow
	Destination string
	Seq         int64
}

// HandoffSessions reads only engine session identities and titles in one checkout.
func (s *Store) HandoffSessions(ctx context.Context, host, dir string) (*DeliveryHandoff, error) {
	h := &DeliveryHandoff{project: sqlcgen.HandoffSessionsParams{Host: host, Dir: dir}}
	rows, err := sqlcgen.New(s.read).HandoffSessions(ctx, h.project)
	if err != nil {
		return nil, fmt.Errorf("read handoff conversations: %w", err)
	}
	h.Sessions = rows
	return h, nil
}

func (h *DeliveryHandoff) check(ctx context.Context, q *sqlcgen.Queries) error {
	rows, err := q.HandoffSessions(ctx, h.project)
	if err != nil {
		return fmt.Errorf("check handoff conversations: %w", err)
	}
	seq, _, err := designInstruction(ctx, q, h.Destination)
	if err != nil {
		return err
	}
	if !slices.Equal(rows, h.Sessions) || seq != h.Seq {
		return fmt.Errorf("%w: handoff conversations changed before commit", ErrDeliveryConflict)
	}
	return nil
}

func (instruction *DeliveryInstruction) check(ctx context.Context, queries *sqlcgen.Queries) error {
	if instruction == nil {
		return nil
	}
	if err := instruction.checkPrompt(ctx, queries); err != nil {
		return err
	}
	if instruction.Handoff != nil {
		if err := instruction.Handoff.check(ctx, queries); err != nil {
			return err
		}
	}
	if instruction.Repository == "" {
		return nil
	}
	row, err := queries.GetDelivery(ctx, instruction.Repository)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if instruction.RepositoryVersion == 0 {
			return nil
		}
	case err != nil:
		return fmt.Errorf("read repository defaults: %w", err)
	case row.Version == instruction.RepositoryVersion:
		return nil
	}
	return fmt.Errorf("%w: repository defaults changed before commit", ErrDeliveryConflict)
}

func (instruction *DeliveryInstruction) checkPrompt(ctx context.Context, queries *sqlcgen.Queries) error {
	if instruction.AllowAbsent && instruction.Seq == 0 {
		// An interrupt or withdrawn prompt also gives a zero sequence through
		// designInstruction. Only a missing row preserves this snapshot.
		_, err := queries.LatestDesignInstruction(ctx, instruction.Session)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read owner message: %w", err)
		}
		return fmt.Errorf("%w: owner instruction arrived before commit", ErrDeliveryConflict)
	}
	seq, _, err := designInstruction(ctx, queries, instruction.Session)
	if err != nil {
		return err
	}
	if seq == 0 || seq != instruction.Seq {
		return fmt.Errorf("%w: owner instruction changed before commit", ErrDeliveryConflict)
	}
	return nil
}

// SaveDeliveryDecision checks the owner's instruction and repository defaults
// in the same transaction as the write.
func (s *Store) SaveDeliveryDecision(
	ctx context.Context,
	record DeliveryRecord,
	history []byte,
	outputs map[string][]byte,
	instruction *DeliveryInstruction,
) error {
	if record.ID == "" {
		return fmt.Errorf("delivery: %w", ErrEmptyRowID)
	}
	if record.Version < 1 {
		return fmt.Errorf("delivery %s: version %d is below 1", record.ID, record.Version)
	}
	if record.Data == nil {
		// An empty message can marshal to nil, which the driver would send as NULL.
		record.Data = []byte{}
	}
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if failure := instruction.check(ctx, queries); failure != nil {
			return failure
		}
		var saved int64
		var err error
		if record.Version == 1 {
			saved, err = queries.InsertDelivery(ctx, sqlcgen.InsertDeliveryParams{
				ID: record.ID, Data: record.Data, Closed: record.Closed,
			})
		} else {
			saved, err = queries.ReplaceDelivery(ctx, sqlcgen.ReplaceDeliveryParams{
				ID: record.ID, Version: record.Version, Data: record.Data, Closed: record.Closed,
			})
		}
		if err == nil && saved == 0 {
			err = ErrDeliveryConflict
		}
		if err != nil {
			return fmt.Errorf("save delivery %s version %d: %w", record.ID, record.Version, err)
		}
		if len(history) > 0 {
			if err = queries.InsertDeliveryHistory(
				ctx,
				sqlcgen.InsertDeliveryHistoryParams{DesignID: record.ID, Version: record.Version, Data: history},
			); err != nil {
				return fmt.Errorf("append delivery history: %w", err)
			}
		}
		return insertOutputs(ctx, queries, record.ID, outputs)
	})
}

func insertOutputs(ctx context.Context, queries *sqlcgen.Queries, design string, outputs map[string][]byte) error {
	for id, body := range outputs {
		if err := queries.InsertDeliveryOutput(
			ctx,
			sqlcgen.InsertDeliveryOutputParams{DesignID: design, ObservationID: id, Body: body},
		); err != nil {
			return fmt.Errorf("store delivery output %s/%s: %w", design, id, err)
		}
	}
	return nil
}

// DeliveryOutput retrieves an immutable, separately stored Observation body.
func (s *Store) DeliveryOutput(ctx context.Context, design, observation string) ([]byte, error) {
	body, err := sqlcgen.New(s.read).
		GetDeliveryOutput(ctx, sqlcgen.GetDeliveryOutputParams{DesignID: design, ObservationID: observation})
	if err != nil {
		return nil, fmt.Errorf("read delivery output %s/%s: %w", design, observation, err)
	}
	return body, nil
}

// DesignInstruction identifies the latest owner message in an ordinary conversation.
// Engine events, step results and withdrawn messages cannot supply a decision.
func (s *Store) DesignInstruction(ctx context.Context, session string) (int64, string, error) {
	return designInstruction(ctx, sqlcgen.New(s.read), session)
}

func designInstruction(ctx context.Context, q *sqlcgen.Queries, session string) (int64, string, error) {
	row, err := q.LatestDesignInstruction(ctx, session)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", nil
	}
	if err != nil {
		return 0, "", fmt.Errorf("read owner message: %w", err)
	}
	if row.Kind != EventEnginePrompt || row.State == PromptCancelled || row.State == PromptDiscarded {
		return 0, "", nil
	}
	var p enginePromptPayload
	if err = json.Unmarshal([]byte(row.Payload), &p); err != nil {
		return 0, "", fmt.Errorf("decode owner message: %w", err)
	}
	if !p.OwnerVerified {
		return 0, "", nil
	}
	return row.Seq, p.Text, nil
}

// DesignOwnerWords returns verified owner messages through the instruction
// authorizing review. Only DesignInstruction can establish fresh authority.
func (s *Store) DesignOwnerWords(ctx context.Context, session string, through int64) ([]string, error) {
	rows, err := sqlcgen.New(s.read).
		DesignOwnerWords(ctx, sqlcgen.DesignOwnerWordsParams{SessionID: session, Seq: through})
	if err != nil {
		return nil, fmt.Errorf("read Design intent: %w", err)
	}
	var words []string
	for _, row := range rows {
		if row.State == PromptCancelled || row.State == PromptDiscarded {
			continue
		}
		var p enginePromptPayload
		if err = json.Unmarshal([]byte(row.Payload), &p); err != nil {
			return nil, fmt.Errorf("decode Design intent: %w", err)
		}
		if p.OwnerVerified {
			words = append(words, p.Text)
		}
	}
	return words, nil
}
