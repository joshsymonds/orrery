package store

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
)

// The rows the store tests write are the contract stage's design, its Android tree epic, the salt conversation, the
// epic question the replay raises and the capture of the engine's parity epic, as the round 11 wireframe draws them
// (alchemy/world.js). Where the wireframe gives no value for a piece, the value is invented in its manner. The
// values are plain text and the store reads them back as they were written. magnumNoConvoDesign and magnumNoEpicCapture
// are the invented rows that have no conversation and no epic, which the seed of magnum_columns_migration_test.go stores.
const (
	magnumDesign         = "orrery-contract-stage"
	magnumNoConvoDesign  = "magnum-design-b"
	magnumTreeEpic       = "orrery-stage-android-tree"
	magnumSession        = "2519979f"
	magnumQuestionSeq    = int64(1)
	magnumCapture        = "capture-engine"
	magnumNoEpicCapture  = "capture-no-epic"
	magnumDesignDesc     = "Moves the contract stage out of gambit and into Orrery, so gambit can be retired."
	magnumDesignSigil    = "urn@24,25,42"
	magnumDesignArea     = "Contracts"
	magnumDesignPlace    = "9,-12"
	magnumEpicShortTitle = "Android inbox tree"
	magnumEpicDesc       = "The Android inbox tree shows designs with their contracts and epics, and a conversation’s " +
		"title names its work."
	magnumEpicSigil     = "phone@24,24,44 tree@24,26,17"
	magnumSessionCode   = "salt"
	magnumSessionColour = "#89dceb"
	magnumSessionSymbol = "urn"
	magnumSessionPlace  = "-8,22"
	magnumSessionDesc   = "A conversation that moves the contract stage out of gambit and into Orrery, in 12 contracts."
	magnumDifference    = "Each epic takes one of eight hues in start order, so the first eight in a design each have one."
	magnumNeedKey       = "need-hue"
	magnumCaptureDesign = magnumDesign
	magnumCaptureSheet  = "tree"
	magnumCaptureKind   = "gate"
)

// magnumTreeEpicWrites is how many of magnumPieces' writes name the Android tree epic or its question: the three epic
// pieces and the three question pieces.
const magnumTreeEpicWrites = 6

// magnumReversible returns the reversibility of the replay's question: its first choice can be undone, its second
// cannot.
func magnumReversible() []bool {
	return []bool{true, false}
}

// magnumPiece is one of Magnum's new columns. write stores a value in it, and read returns the whole pieces value of
// the row the column is in, which the test compares with want: the one column written and every other column empty.
type magnumPiece struct {
	subtest string
	write   func(ctx context.Context, s *Store) error
	read    func(ctx context.Context, s *Store) (any, error)
	want    any
}

// magnumReadDesign returns the pieces of the contract stage's design.
func magnumReadDesign(ctx context.Context, s *Store) (any, error) {
	p, err := s.DesignPiecesOf(ctx, magnumDesign)
	return p, err
}

// magnumReadEpic returns the pieces of the Android tree epic.
func magnumReadEpic(ctx context.Context, s *Store) (any, error) {
	p, err := s.EpicPiecesOf(ctx, magnumTreeEpic)
	return p, err
}

// magnumReadSession returns the pieces of the salt conversation.
func magnumReadSession(ctx context.Context, s *Store) (any, error) {
	p, err := s.SessionPiecesOf(ctx, magnumSession)
	return p, err
}

// magnumReadQuestion returns the pieces of the replay's question.
func magnumReadQuestion(ctx context.Context, s *Store) (any, error) {
	p, err := s.EpicQuestionPiecesOf(ctx, magnumTreeEpic, magnumQuestionSeq)
	return p, err
}

// magnumReadCapture returns the pieces of the engine's capture.
func magnumReadCapture(ctx context.Context, s *Store) (any, error) {
	p, err := s.CapturePiecesOf(ctx, magnumCapture)
	return p, err
}

// magnumPieces returns each new column with the wireframe's value for it, written to its row.
func magnumPieces() []magnumPiece {
	return []magnumPiece{
		{
			subtest: "design description",
			write: func(ctx context.Context, s *Store) error {
				return s.SetDesignDescription(ctx, magnumDesign, magnumDesignDesc)
			},
			read: magnumReadDesign,
			want: DesignPieces{Description: magnumDesignDesc},
		},
		{
			subtest: "design sigil",
			write: func(ctx context.Context, s *Store) error {
				return s.SetDesignSigil(ctx, magnumDesign, magnumDesignSigil)
			},
			read: magnumReadDesign,
			want: DesignPieces{Sigil: magnumDesignSigil},
		},
		{
			subtest: "design area name",
			write: func(ctx context.Context, s *Store) error {
				return s.SetDesignAreaName(ctx, magnumDesign, magnumDesignArea)
			},
			read: magnumReadDesign,
			want: DesignPieces{AreaName: magnumDesignArea},
		},
		{
			subtest: "design place",
			write: func(ctx context.Context, s *Store) error {
				return s.SetDesignPlace(ctx, magnumDesign, magnumDesignPlace)
			},
			read: magnumReadDesign,
			want: DesignPieces{Place: magnumDesignPlace},
		},
		{
			subtest: "epic short title",
			write: func(ctx context.Context, s *Store) error {
				return s.SetEpicShortTitle(ctx, magnumTreeEpic, magnumEpicShortTitle)
			},
			read: magnumReadEpic,
			want: EpicPieces{ShortTitle: magnumEpicShortTitle},
		},
		{
			subtest: "epic description",
			write: func(ctx context.Context, s *Store) error {
				return s.SetEpicDescription(ctx, magnumTreeEpic, magnumEpicDesc)
			},
			read: magnumReadEpic,
			want: EpicPieces{Description: magnumEpicDesc},
		},
		{
			subtest: "epic sigil",
			write: func(ctx context.Context, s *Store) error {
				return s.SetEpicSigil(ctx, magnumTreeEpic, magnumEpicSigil)
			},
			read: magnumReadEpic,
			want: EpicPieces{Sigil: magnumEpicSigil},
		},
		{
			subtest: "session code",
			write: func(ctx context.Context, s *Store) error {
				return s.SetSessionCode(ctx, magnumSession, magnumSessionCode)
			},
			read: magnumReadSession,
			want: SessionPieces{Code: magnumSessionCode},
		},
		{
			subtest: "session colour",
			write: func(ctx context.Context, s *Store) error {
				return s.SetSessionColour(ctx, magnumSession, magnumSessionColour)
			},
			read: magnumReadSession,
			want: SessionPieces{Colour: magnumSessionColour},
		},
		{
			subtest: "session symbol",
			write: func(ctx context.Context, s *Store) error {
				return s.SetSessionSymbol(ctx, magnumSession, magnumSessionSymbol)
			},
			read: magnumReadSession,
			want: SessionPieces{Symbol: magnumSessionSymbol},
		},
		{
			subtest: "session place",
			write: func(ctx context.Context, s *Store) error {
				return s.SetSessionPlace(ctx, magnumSession, magnumSessionPlace)
			},
			read: magnumReadSession,
			want: SessionPieces{Place: magnumSessionPlace},
		},
		{
			subtest: "session description",
			write: func(ctx context.Context, s *Store) error {
				return s.SetSessionDescription(ctx, magnumSession, magnumSessionDesc)
			},
			read: magnumReadSession,
			want: SessionPieces{Description: magnumSessionDesc},
		},
		{
			subtest: "session owner-wrote title",
			write: func(ctx context.Context, s *Store) error {
				return s.SetSessionTitleByOwner(ctx, magnumSession, true)
			},
			read: magnumReadSession,
			want: SessionPieces{TitleByOwner: true},
		},
		{
			subtest: "question difference",
			write: func(ctx context.Context, s *Store) error {
				return s.SetEpicQuestionDifference(ctx, magnumTreeEpic, magnumQuestionSeq, magnumDifference)
			},
			read: magnumReadQuestion,
			want: QuestionPieces{Difference: magnumDifference, Reversible: []bool{}},
		},
		{
			subtest: "question need key",
			write: func(ctx context.Context, s *Store) error {
				return s.SetEpicQuestionNeedKey(ctx, magnumTreeEpic, magnumQuestionSeq, magnumNeedKey)
			},
			read: magnumReadQuestion,
			want: QuestionPieces{NeedKey: magnumNeedKey, Reversible: []bool{}},
		},
		{
			subtest: "question reversibility",
			write: func(ctx context.Context, s *Store) error {
				return s.SetEpicQuestionReversibility(ctx, magnumTreeEpic, magnumQuestionSeq, magnumReversible())
			},
			read: magnumReadQuestion,
			want: QuestionPieces{Reversible: magnumReversible()},
		},
		{
			subtest: "capture design",
			write: func(ctx context.Context, s *Store) error {
				return s.SetCaptureDesign(ctx, magnumCapture, magnumCaptureDesign)
			},
			read: magnumReadCapture,
			want: CapturePieces{Design: magnumCaptureDesign},
		},
		{
			subtest: "capture sheet",
			write: func(ctx context.Context, s *Store) error {
				return s.SetCaptureSheet(ctx, magnumCapture, magnumCaptureSheet)
			},
			read: magnumReadCapture,
			want: CapturePieces{Sheet: magnumCaptureSheet},
		},
		{
			subtest: "capture kind",
			write: func(ctx context.Context, s *Store) error {
				return s.SetCaptureKind(ctx, magnumCapture, magnumCaptureKind)
			},
			read: magnumReadCapture,
			want: CapturePieces{Kind: magnumCaptureKind},
		},
	}
}

// openMagnumHeadStore returns a store at the newest version, opened on a migrated store and holding the rows
// seedMagnumRows writes, so each new column reads its empty default. Every design contract of the seed is given a
// state, as a stored contract always has one, so the store's reads of the design succeed. The store is not closed: its
// Close would check for writes made outside a store write, and the seed writes rows directly.
func openMagnumHeadStore(t *testing.T) *Store {
	t.Helper()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "orrery.db")
	seedMigrated(t, path)
	s, err := Open(ctx, path, noSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	seedMagnumRows(ctx, t, s)
	for _, m := range magnumMembersSeed() {
		if m.design != magnumDesign {
			continue
		}
		const query = `INSERT INTO contract_states (contract, seq, state, version, session, words, at)
			VALUES ($1, 1, $2, 1, '', '', $3)`
		if _, err := s.db.ExecContext(ctx, query, m.contract, ContractProposed, magnumDay); err != nil {
			t.Fatalf("seed a state of contract %s: %v", m.contract, err)
		}
	}
	return s
}

// magnumExistingReads are what the store's existing reads return for the rows the new columns are written to.
type magnumExistingReads struct {
	design    DesignRecord
	designs   []DesignRecord
	epic      ChangeRow
	questions []EpicQuestion
	capture   Capture
	host      string
	hosted    bool
}

// readMagnumExisting returns the existing reads of the rows the new columns belong to.
func readMagnumExisting(ctx context.Context, t *testing.T, s *Store) magnumExistingReads {
	t.Helper()
	var out magnumExistingReads
	var err error
	if out.design, err = s.Design(ctx, magnumDesign); err != nil {
		t.Fatalf("Design: %v", err)
	}
	if out.designs, err = s.Designs(ctx); err != nil {
		t.Fatalf("Designs: %v", err)
	}
	if out.epic, err = s.Epic(ctx, magnumTreeEpic); err != nil {
		t.Fatalf("Epic: %v", err)
	}
	if out.questions, err = s.OpenQuestions(ctx, magnumTreeEpic); err != nil {
		t.Fatalf("OpenQuestions: %v", err)
	}
	if out.capture, err = s.Capture(ctx, magnumCapture); err != nil {
		t.Fatalf("Capture: %v", err)
	}
	if out.host, out.hosted, err = s.SessionHost(ctx, magnumSession); err != nil {
		t.Fatalf("SessionHost: %v", err)
	}
	return out
}

// TestMagnumMigrationsColumnsStore checks that the store writes and reads each of Magnum's new columns on designs,
// epics, sessions, epic questions and evidence captures: that a value written to a column reads back in its row with
// every other new column still empty, that a design with no conversation and a capture with no epic read their pieces
// as the empty string, and that the existing reads of those rows are unchanged by the writes. Every time the test
// uses is a fixed instant from the seed, so no clock runs in it.
func TestMagnumMigrationsColumnsStore(t *testing.T) {
	t.Parallel()

	for _, piece := range magnumPieces() {
		t.Run(piece.subtest+" is written and read back", func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			s := openMagnumHeadStore(t)
			if err := piece.write(ctx, s); err != nil {
				t.Fatalf("write %s: %v", piece.subtest, err)
			}
			got, err := piece.read(ctx, s)
			if err != nil {
				t.Fatalf("read %s: %v", piece.subtest, err)
			}
			if !reflect.DeepEqual(got, piece.want) {
				t.Errorf("%s read back = %+v, want %+v", piece.subtest, got, piece.want)
			}
		})
	}

	t.Run(
		"a design with no conversation reads its pieces as the empty string until they are written",
		func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			s := openMagnumHeadStore(t)
			rec, err := s.Design(ctx, magnumNoConvoDesign)
			if err != nil {
				t.Fatalf("Design: %v", err)
			}
			if rec.Conversation != "" {
				t.Fatalf("conversation of %s = %q, want none", magnumNoConvoDesign, rec.Conversation)
			}
			got, err := s.DesignPiecesOf(ctx, magnumNoConvoDesign)
			if err != nil {
				t.Fatalf("DesignPiecesOf before any write: %v", err)
			}
			if got != (DesignPieces{}) {
				t.Errorf("pieces before any write = %+v, want the empty string in each", got)
			}
			if err = s.SetDesignDescription(ctx, magnumNoConvoDesign, magnumDesignDesc); err != nil {
				t.Fatalf("SetDesignDescription: %v", err)
			}
			got, err = s.DesignPiecesOf(ctx, magnumNoConvoDesign)
			if err != nil {
				t.Fatalf("DesignPiecesOf after the write: %v", err)
			}
			if want := (DesignPieces{Description: magnumDesignDesc}); got != want {
				t.Errorf("pieces after the description write = %+v, want %+v", got, want)
			}
		},
	)

	t.Run("a capture with no epic reads its pieces as the empty string until they are written", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		s := openMagnumHeadStore(t)
		capture, err := s.Capture(ctx, magnumNoEpicCapture)
		if err != nil {
			t.Fatalf("Capture: %v", err)
		}
		if capture.Epic != "" {
			t.Fatalf("epic of %s = %q, want none", magnumNoEpicCapture, capture.Epic)
		}
		got, err := s.CapturePiecesOf(ctx, magnumNoEpicCapture)
		if err != nil {
			t.Fatalf("CapturePiecesOf before any write: %v", err)
		}
		if got != (CapturePieces{}) {
			t.Errorf("pieces before any write = %+v, want the empty string in each", got)
		}
		if err = s.SetCaptureDesign(ctx, magnumNoEpicCapture, magnumCaptureDesign); err != nil {
			t.Fatalf("SetCaptureDesign: %v", err)
		}
		got, err = s.CapturePiecesOf(ctx, magnumNoEpicCapture)
		if err != nil {
			t.Fatalf("CapturePiecesOf after the write: %v", err)
		}
		if want := (CapturePieces{Design: magnumCaptureDesign}); got != want {
			t.Errorf("pieces after the design write = %+v, want %+v", got, want)
		}
	})

	t.Run("a question stored before its pieces reads no reversibility flags", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		s := openMagnumHeadStore(t)
		got, err := s.EpicQuestionPiecesOf(ctx, magnumTreeEpic, magnumQuestionSeq)
		if err != nil {
			t.Fatalf("EpicQuestionPiecesOf: %v", err)
		}
		if got.Difference != "" || got.NeedKey != "" || len(got.Reversible) != 0 {
			t.Errorf("pieces before any write = %+v, want no difference, no need key and no flags", got)
		}
	})

	t.Run("a nil reversibility is stored as a JSON array with no flags", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		s := openMagnumHeadStore(t)
		if err := s.SetEpicQuestionReversibility(ctx, magnumTreeEpic, magnumQuestionSeq, nil); err != nil {
			t.Fatalf("SetEpicQuestionReversibility of nil: %v", err)
		}
		const query = `SELECT reversibility FROM epic_questions WHERE epic = $1 AND seq = $2`
		var stored string
		if err := s.read.QueryRowContext(ctx, query, magnumTreeEpic, magnumQuestionSeq).Scan(&stored); err != nil {
			t.Fatalf("read reversibility: %v", err)
		}
		if stored != "[]" {
			t.Errorf("stored reversibility = %q, want %q", stored, "[]")
		}
	})

	t.Run("a write to a row that is not stored is refused with its error", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		s := openMagnumHeadStore(t)
		if err := s.SetDesignSigil(ctx, "no-such-design", magnumDesignSigil); !errors.Is(err, ErrNoDesign) {
			t.Errorf("SetDesignSigil of an unknown design = %v, want ErrNoDesign", err)
		}
		if err := s.SetSessionCode(ctx, "no-such-session", magnumSessionCode); !errors.Is(err, ErrNoSession) {
			t.Errorf("SetSessionCode of an unknown session = %v, want ErrNoSession", err)
		}
		if err := s.SetEpicQuestionNeedKey(ctx, magnumTreeEpic, 99, magnumNeedKey); !errors.Is(err, ErrNoQuestion) {
			t.Errorf("SetEpicQuestionNeedKey of an unknown question = %v, want ErrNoQuestion", err)
		}
		if err := s.SetCaptureKind(ctx, "no-such-capture", magnumCaptureKind); !errors.Is(err, ErrNoCapture) {
			t.Errorf("SetCaptureKind of an unknown capture = %v, want ErrNoCapture", err)
		}
	})

	t.Run("existing reads of the rows are unchanged by the new columns", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		s := openMagnumHeadStore(t)
		before := readMagnumExisting(ctx, t, s)
		for _, piece := range magnumPieces() {
			if err := piece.write(ctx, s); err != nil {
				t.Fatalf("write %s: %v", piece.subtest, err)
			}
		}
		after := readMagnumExisting(ctx, t, s)
		// The store's epic revision counts each write that names the epic, so the writes that name the Android tree
		// epic or its question move its revision by one each. No other existing value moves.
		before.epic.Revision += magnumTreeEpicWrites
		if !reflect.DeepEqual(after, before) {
			t.Errorf("existing reads after the writes = %+v, want %+v", after, before)
		}
	})
}
