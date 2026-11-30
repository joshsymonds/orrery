package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// stageStoreUp returns a store at version 105 with 00106_contract_stage.sql applied: the provider's Up runs the one
// migration, and the store is moved no further.
func stageStoreUp(t *testing.T) *Store {
	t.Helper()
	s, provider := storeAtVersion(t, 105)
	if _, err := provider.UpByOne(t.Context()); err != nil {
		t.Fatalf("Up of 00106: %v", err)
	}
	return s
}

// insertQuestion106SQL writes a question with the columns 00106 gave design_questions. Today's InsertDesignQuestion names
// the columns 00159 adds, which a store at version 106 does not have, so the question is written with this SQL.
const insertQuestion106SQL = `INSERT INTO design_questions (design, seq, contract, text, options, recommendation, asker,
	asked) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`

// selectSteps106SQL reads the steps of a design with the columns 00106 gave design_steps, oldest first and ties by step
// id. Today's ListDesignSteps names the column 00173 adds, which a store at version 106 does not have.
const selectSteps106SQL = `SELECT step, design, kind, subject, repository, revision, delta, created FROM design_steps
	WHERE design = ? ORDER BY created, step`

// listSteps106 reads the steps of design with the columns 00106 gave design_steps, as ListDesignSteps does for a store
// at the newest version. Each step reads with the zero Doing.
func listSteps106(ctx context.Context, s *Store, design string) ([]sqlcgen.DesignStep, error) {
	rows, err := s.db.QueryContext(ctx, selectSteps106SQL, design)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var steps []sqlcgen.DesignStep
	for rows.Next() {
		var step sqlcgen.DesignStep
		if err := rows.Scan(&step.Step, &step.Design, &step.Kind, &step.Subject, &step.Repository, &step.Revision,
			&step.Delta, &step.Created); err != nil {
			return nil, err
		}
		steps = append(steps, step)
	}
	return steps, rows.Err()
}

// insertDisposition106SQL writes a disposition with the columns 00106 gave design_dispositions. Today's
// InsertDesignDisposition names the column 00163 adds, which a store at version 106 does not have, so the disposition is
// written with this SQL.
const insertDisposition106SQL = `INSERT INTO design_dispositions (design, seq, item, disposition, reason, boundary, maker,
	quote, maker_reason, delegation, session, at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

// answerQuestion106SQL answers a question with the columns 00106 gave design_questions, for the same reason as
// insertQuestion106SQL.
const answerQuestion106SQL = `UPDATE design_questions SET answer = ?, accepted = ?, maker = ?, quote = ?, maker_reason = ?,
	delegation = ?, answerer = ?, answered = ? WHERE design = ? AND seq = ? AND answered = 0`

// answerQuestion106 answers question 1 of design-one as "sqlite", made by maker, at a store at version 106. It returns the
// rows the answer changed.
func answerQuestion106(ctx context.Context, s *Store, maker string) (int64, error) {
	result, err := s.fixtureExec(ctx, answerQuestion106SQL, "sqlite", 1, maker, "sqlite", "", "", "", 1700000700,
		"design-one", 1)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// TestStageSchema checks 00106_contract_stage.sql, which adds the staged column to contracts and the tables the contract
// stage writes. Each subtest opens a store at version 105, before the migration, and steps the migration Up. The subtests
// check the staged column on a contract stored before and after the migration, that each new table takes a row of its
// shape and reads it back through its queries, and that the CHECK constraints refuse an unknown kind, disposition and
// maker. Each subtest logs what it saw.
func TestStageSchema(t *testing.T) {
	t.Parallel()

	t.Run("contracts staged column", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		s, provider := storeAtVersion(t, 105)
		if _, err := s.fixtureExec(ctx,
			`INSERT INTO contracts (id, created) VALUES ('contract-before', 1700000100)`); err != nil {
			t.Fatalf("insert contract before 00106: %v", err)
		}
		if _, err := provider.UpByOne(ctx); err != nil {
			t.Fatalf("Up of 00106: %v", err)
		}
		before, err := s.fixtureQueries().GetContractStaged(ctx, "contract-before")
		if err != nil {
			t.Fatalf("read staged of the contract stored before 00106: %v", err)
		}
		if err := s.fixtureQueries().InsertContract(ctx,
			sqlcgen.InsertContractParams{ID: "contract-after", Created: 1700000200}); err != nil {
			t.Fatalf("propose a contract after 00106: %v", err)
		}
		after, err := s.fixtureQueries().GetContractStaged(ctx, "contract-after")
		if err != nil {
			t.Fatalf("read staged of the contract proposed after 00106: %v", err)
		}
		t.Logf("contract stored before 00106 reads staged %d; contract proposed after it reads staged %d",
			before, after)
		if before != 0 {
			t.Fatalf("staged of the contract stored before 00106 = %d, want 0", before)
		}
		if after != 1 {
			t.Fatalf("staged of the contract proposed after 00106 = %d, want 1", after)
		}
	})

	t.Run("contract_drafts", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		q := stageStoreUp(t).fixtureQueries()
		draft := sqlcgen.UpsertContractDraftParams{
			ID: "draft-one", Design: "", Repository: "/work/repo", Title: "Draft one", Body: "{}", Decisions: "[]",
			Words: "Store the draft", Writer: "claude-writer", Created: 1700000300, Updated: 1700000300,
		}
		if err := q.UpsertContractDraft(ctx, draft); err != nil {
			t.Fatalf("insert draft: %v", err)
		}
		draft.Title, draft.Updated = "Draft one, revised", 1700000400
		if err := q.UpsertContractDraft(ctx, draft); err != nil {
			t.Fatalf("upsert draft: %v", err)
		}
		got, err := q.GetContractDraft(ctx, "draft-one")
		if err != nil {
			t.Fatalf("read draft: %v", err)
		}
		t.Logf("draft read back: title %q, created %d, updated %d", got.Title, got.Created, got.Updated)
		if got.Title != "Draft one, revised" || got.Created != 1700000300 || got.Updated != 1700000400 {
			t.Fatalf("draft after upsert = %+v, want the revised title, created 1700000300 and updated 1700000400", got)
		}
		listed, err := q.ListDesignDrafts(ctx, "")
		if err != nil {
			t.Fatalf("list drafts of no design: %v", err)
		}
		if len(listed) != 1 || listed[0].ID != "draft-one" {
			t.Fatalf("drafts of no design = %v, want draft-one", listed)
		}
		if err := q.DeleteContractDraft(ctx, "draft-one"); err != nil {
			t.Fatalf("delete draft: %v", err)
		}
		if _, err := q.GetContractDraft(ctx, "draft-one"); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("read draft after delete: err = %v, want sql.ErrNoRows", err)
		}
	})

	t.Run("design_steps", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		s := stageStoreUp(t)
		q := s.fixtureQueries()
		if err := q.InsertDesignStep(ctx, sqlcgen.InsertDesignStepParams{
			Step: "step-research", Design: "design-one", Kind: StepResearch, Subject: "Does the store keep rows?",
			Repository: "/work/repo", Revision: "abc123", Delta: "", Created: 1700000500,
		}); err != nil {
			t.Fatalf("insert research step: %v", err)
		}
		// The reproduce step is written second, with the earlier created, so the listing takes it first.
		if err := q.InsertDesignStep(ctx, sqlcgen.InsertDesignStepParams{
			Step: "step-reproduce", Design: "design-one", Kind: StepReproduce, Subject: "go test ./internal/store/",
			Repository: "/work/repo", Revision: "abc123", Delta: "", Created: 1700000400,
		}); err != nil {
			t.Fatalf("insert reproduce step: %v", err)
		}
		listed, err := listSteps106(ctx, s, "design-one")
		if err != nil {
			t.Fatalf("list steps: %v", err)
		}
		for _, step := range listed {
			t.Logf("step %s: kind %s, subject %q, created %d", step.Step, step.Kind, step.Subject, step.Created)
		}
		if len(listed) != 2 || listed[0].Step != "step-reproduce" || listed[1].Step != "step-research" {
			t.Fatalf("steps = %v, want step-reproduce then step-research", listed)
		}
	})

	t.Run("design_questions", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		s := stageStoreUp(t)
		q := s.fixtureQueries()
		if _, err := s.fixtureExec(ctx, insertQuestion106SQL, "design-one", 1, "", "Which store?",
			`["sqlite","postgres"]`, "sqlite", "claude-writer", 1700000600); err != nil {
			t.Fatalf("insert question: %v", err)
		}
		next, err := q.NextDesignQuestionSeq(ctx, "design-one")
		if err != nil {
			t.Fatalf("next question seq: %v", err)
		}
		if next != 2 {
			t.Fatalf("next question seq after seq 1 = %d, want 2", next)
		}
		changed, err := answerQuestion106(ctx, s, StageMakerOwnerServe)
		if err != nil {
			t.Fatalf("answer question: %v", err)
		}
		again, err := answerQuestion106(ctx, s, StageMakerOwnerServe)
		if err != nil {
			t.Fatalf("answer answered question: %v", err)
		}
		t.Logf("answering an unanswered question changed %d row(s); answering it again changed %d", changed, again)
		if changed != 1 || again != 0 {
			t.Fatalf("answer changed %d then %d rows, want 1 then 0", changed, again)
		}
		var answer, maker string
		var accepted, answered int64
		if err := s.db.QueryRowContext(ctx,
			`SELECT answer, accepted, maker, answered FROM design_questions WHERE design = ? AND seq = ?`,
			"design-one", 1).Scan(&answer, &accepted, &maker, &answered); err != nil {
			t.Fatalf("read question: %v", err)
		}
		if answer != "sqlite" || accepted != 1 || maker != StageMakerOwnerServe || answered != 1700000700 {
			t.Fatalf("question after answer = answer %q, accepted %d, maker %q, answered %d; want the answer sqlite, "+
				"accepted, owner_serve, answered 1700000700", answer, accepted, maker, answered)
		}
		var listed int
		if err := s.db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM design_questions WHERE design = ?`, "design-one").Scan(&listed); err != nil {
			t.Fatalf("list questions: %v", err)
		}
		if listed != 1 {
			t.Fatalf("questions = %d, want one", listed)
		}
	})

	t.Run("design_dispositions", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		s := stageStoreUp(t)
		q := s.fixtureQueries()
		if _, err := s.fixtureExec(ctx, insertDisposition106SQL, "design-one", 1, "R1", DispositionAdopted,
			"The store keeps it", "the store", StageMakerConversation, "adopt R1", "it holds", "", "claude-writer",
			1700000800); err != nil {
			t.Fatalf("insert disposition: %v", err)
		}
		next, err := q.NextDesignDispositionSeq(ctx, "design-one")
		if err != nil {
			t.Fatalf("next disposition seq: %v", err)
		}
		var listed int
		if err := s.db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM design_dispositions WHERE design = ?`, "design-one").Scan(&listed); err != nil {
			t.Fatalf("list dispositions: %v", err)
		}
		var disposition string
		if err := s.db.QueryRowContext(ctx,
			`SELECT disposition FROM design_dispositions WHERE design = ? AND seq = 1`, "design-one").
			Scan(&disposition); err != nil {
			t.Fatalf("read disposition: %v", err)
		}
		t.Logf("dispositions %d, the first %s; next seq %d", listed, disposition, next)
		if next != 2 || listed != 1 || disposition != DispositionAdopted {
			t.Fatalf("dispositions = %d, the first %s, next seq %d; want one adopted disposition and next seq 2",
				listed, disposition, next)
		}
	})

	t.Run("design_closure_skips", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		q := stageStoreUp(t).fixtureQueries()
		if err := q.InsertDesignClosureSkip(ctx, sqlcgen.InsertDesignClosureSkipParams{
			Design:      "design-one",
			Reason:      "Nothing to close",
			Maker:       StageMakerOwnerConversation,
			Quote:       "skip the closure",
			MakerReason: "no evidence",
			Delegation:  "",
			Session:     "claude-writer",
			At:          1700000900,
		}); err != nil {
			t.Fatalf("insert closure skip: %v", err)
		}
		got, err := q.GetDesignClosureSkip(ctx, "design-one")
		if err != nil {
			t.Fatalf("read closure skip: %v", err)
		}
		t.Logf("closure skip read back: reason %q, maker %s, at %d", got.Reason, got.Maker, got.At)
		if got.Reason != "Nothing to close" || got.Maker != StageMakerOwnerConversation || got.At != 1700000900 {
			t.Fatalf("closure skip = %+v, want the reason, maker and time it was written with", got)
		}
	})

	t.Run("CHECKs", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		s := stageStoreUp(t)
		q := s.fixtureQueries()
		if _, err := s.fixtureExec(ctx, insertQuestion106SQL, "design-one", 1, "", "Which store?", "[]", "sqlite",
			"claude-writer", 1700000600); err != nil {
			t.Fatalf("insert question: %v", err)
		}
		refusals := []struct {
			name  string
			write func() error
		}{
			{"design_steps kind", func() error {
				return q.InsertDesignStep(ctx, sqlcgen.InsertDesignStepParams{
					Step: "step-bad", Design: "design-one", Kind: "bogus", Subject: "", Repository: "", Revision: "",
					Delta: "", Created: 1700000500,
				})
			}},
			{"design_dispositions disposition", func() error {
				_, err := s.fixtureExec(ctx, insertDisposition106SQL, "design-one", 1, "R1", "bogus", "", "",
					StageMakerConversation, "", "", "", "claude-writer", 1700000800)
				return err
			}},
			{"design_dispositions maker", func() error {
				_, err := s.fixtureExec(ctx, insertDisposition106SQL, "design-one", 1, "R1", DispositionAdopted, "",
					"", "bogus", "", "", "", "claude-writer", 1700000800)
				return err
			}},
			{"design_closure_skips maker", func() error {
				return q.InsertDesignClosureSkip(ctx, sqlcgen.InsertDesignClosureSkipParams{
					Design: "design-one", Reason: "", Maker: "bogus", Session: "claude-writer", At: 1700000900,
				})
			}},
			{"design_questions maker", func() error {
				_, err := answerQuestion106(ctx, s, "bogus")
				return err
			}},
		}
		for _, refusal := range refusals {
			err := refusal.write()
			t.Logf("%s: %v", refusal.name, err)
			if err == nil {
				t.Errorf("%s accepted an unknown value, want a CHECK refusal", refusal.name)
			} else if !strings.Contains(err.Error(), "CHECK constraint failed") {
				t.Errorf("%s: err = %v, want a CHECK refusal", refusal.name, err)
			}
		}
	})
}
