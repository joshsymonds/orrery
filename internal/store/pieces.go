package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// ErrNoSession reports that no session has the id asked for.
var ErrNoSession = errors.New("no session")

// DesignPieces is a design's pieces as its columns hold them: its description, its sigil (the drawn mark), the short
// name of its area and its place in the field. A design stored before they were written reads "" for each.
type DesignPieces struct {
	Description, Sigil, AreaName, Place string
}

// EpicPieces is an epic's pieces as its columns hold them: its short title, its description and its sigil. An epic
// stored before they were written reads "" for each.
type EpicPieces struct {
	ShortTitle, Description, Sigil string
}

// SessionPieces is a session's pieces as its columns hold them: its code, its colour, its symbol, its place, its
// description, and TitleByOwner, true when the owner wrote its title and false when orrery named it. A session stored
// before they were written reads "" for each text piece and false for TitleByOwner.
type SessionPieces struct {
	Code, Colour, Symbol, Place, Description string
	TitleByOwner                             bool
}

// QuestionPieces is an epic question's pieces as its columns hold them: its difference, the one line that says what
// changes between its choices, its need key, the need it raises, and Reversible, one flag for each choice, true when
// that choice can be undone. A question stored before they were written reads "" and no flags.
type QuestionPieces struct {
	Difference, NeedKey string
	Reversible          []bool
}

// CapturePieces is an evidence capture's pieces as its columns hold them: its design, its sheet of the design's
// blueprint and its kind. A capture stored before they were written reads "" for each.
type CapturePieces struct {
	Design, Sheet, Kind string
}

// pieceWritten is the outcome of one write of a piece, named what: err when the write failed, and missing, wrapped,
// when it changed no row, which means the row the piece belongs to is not stored.
func pieceWritten(what string, affected int64, err error, missing error) error {
	if err != nil {
		return fmt.Errorf("set %s: %w", what, err)
	}
	if affected == 0 {
		return fmt.Errorf("set %s: %w", what, missing)
	}
	return nil
}

// SetDesignDescription stores description as design's description. An unknown design is ErrNoDesign.
func (s *Store) SetDesignDescription(ctx context.Context, design, description string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		affected, err := queries.SetDesignDescription(ctx, sqlcgen.SetDesignDescriptionParams{
			Description: description, ID: design,
		})
		return pieceWritten("description of design "+design, affected, err, ErrNoDesign)
	})
}

// SetDesignSigil stores sigil as design's sigil. An unknown design is ErrNoDesign.
func (s *Store) SetDesignSigil(ctx context.Context, design, sigil string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		affected, err := queries.SetDesignSigil(ctx, sqlcgen.SetDesignSigilParams{Sigil: sigil, ID: design})
		return pieceWritten("sigil of design "+design, affected, err, ErrNoDesign)
	})
}

// SetDesignAreaName stores area as the short name of design's area. An unknown design is ErrNoDesign.
func (s *Store) SetDesignAreaName(ctx context.Context, design, area string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		affected, err := queries.SetDesignAreaName(ctx, sqlcgen.SetDesignAreaNameParams{AreaName: area, ID: design})
		return pieceWritten("area name of design "+design, affected, err, ErrNoDesign)
	})
}

// SetDesignPlace stores place as design's place in the field. An unknown design is ErrNoDesign.
func (s *Store) SetDesignPlace(ctx context.Context, design, place string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		affected, err := queries.SetDesignPlace(ctx, sqlcgen.SetDesignPlaceParams{Place: place, ID: design})
		return pieceWritten("place of design "+design, affected, err, ErrNoDesign)
	})
}

// DesignPiecesOf returns the pieces of design. An unknown design is ErrNoDesign.
func (s *Store) DesignPiecesOf(ctx context.Context, design string) (DesignPieces, error) {
	row, err := sqlcgen.New(s.read).GetDesignPieces(ctx, design)
	if errors.Is(err, sql.ErrNoRows) {
		return DesignPieces{}, fmt.Errorf("design %s: %w", design, ErrNoDesign)
	}
	if err != nil {
		return DesignPieces{}, fmt.Errorf("get pieces of design %s: %w", design, err)
	}
	return DesignPieces{Description: row.Description, Sigil: row.Sigil, AreaName: row.AreaName, Place: row.Place}, nil
}

// SetEpicShortTitle stores title as epic's short title. An unknown epic is ErrNoEpic.
func (s *Store) SetEpicShortTitle(ctx context.Context, epic, title string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		affected, err := queries.SetEpicShortTitle(ctx, sqlcgen.SetEpicShortTitleParams{ShortTitle: title, ID: epic})
		return pieceWritten("short title of epic "+epic, affected, err, ErrNoEpic)
	})
}

// SetEpicDescription stores description as epic's description. An unknown epic is ErrNoEpic.
func (s *Store) SetEpicDescription(ctx context.Context, epic, description string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		affected, err := queries.SetEpicDescription(ctx, sqlcgen.SetEpicDescriptionParams{
			Description: description, ID: epic,
		})
		return pieceWritten("description of epic "+epic, affected, err, ErrNoEpic)
	})
}

// SetEpicSigil stores sigil as epic's sigil. An unknown epic is ErrNoEpic.
func (s *Store) SetEpicSigil(ctx context.Context, epic, sigil string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		affected, err := queries.SetEpicSigil(ctx, sqlcgen.SetEpicSigilParams{Sigil: sigil, ID: epic})
		return pieceWritten("sigil of epic "+epic, affected, err, ErrNoEpic)
	})
}

// EpicPiecesOf returns the pieces of epic. An unknown epic is ErrNoEpic.
func (s *Store) EpicPiecesOf(ctx context.Context, epic string) (EpicPieces, error) {
	row, err := sqlcgen.New(s.read).GetEpicPieces(ctx, epic)
	if errors.Is(err, sql.ErrNoRows) {
		return EpicPieces{}, fmt.Errorf("epic %s: %w", epic, ErrNoEpic)
	}
	if err != nil {
		return EpicPieces{}, fmt.Errorf("get pieces of epic %s: %w", epic, err)
	}
	return EpicPieces{ShortTitle: row.ShortTitle, Description: row.Description, Sigil: row.Sigil}, nil
}

// SetSessionCode stores code as session's code. An unknown session is ErrNoSession.
func (s *Store) SetSessionCode(ctx context.Context, session, code string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		affected, err := queries.SetSessionCode(ctx, sqlcgen.SetSessionCodeParams{Code: code, ID: session})
		return pieceWritten("code of session "+session, affected, err, ErrNoSession)
	})
}

// SetSessionColour stores colour as session's colour. An unknown session is ErrNoSession.
func (s *Store) SetSessionColour(ctx context.Context, session, colour string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		affected, err := queries.SetSessionColour(ctx, sqlcgen.SetSessionColourParams{Colour: colour, ID: session})
		return pieceWritten("colour of session "+session, affected, err, ErrNoSession)
	})
}

// SetSessionSymbol stores symbol as session's symbol. An unknown session is ErrNoSession.
func (s *Store) SetSessionSymbol(ctx context.Context, session, symbol string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		affected, err := queries.SetSessionSymbol(ctx, sqlcgen.SetSessionSymbolParams{Symbol: symbol, ID: session})
		return pieceWritten("symbol of session "+session, affected, err, ErrNoSession)
	})
}

// SetSessionPlace stores place as session's place in the field. An unknown session is ErrNoSession.
func (s *Store) SetSessionPlace(ctx context.Context, session, place string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		affected, err := queries.SetSessionPlace(ctx, sqlcgen.SetSessionPlaceParams{Place: place, ID: session})
		return pieceWritten("place of session "+session, affected, err, ErrNoSession)
	})
}

// SetSessionDescription stores description as session's description. An unknown session is ErrNoSession.
func (s *Store) SetSessionDescription(ctx context.Context, session, description string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		affected, err := queries.SetSessionDescription(ctx, sqlcgen.SetSessionDescriptionParams{
			Description: description, ID: session,
		})
		return pieceWritten("description of session "+session, affected, err, ErrNoSession)
	})
}

// SetSessionTitleByOwner stores whether the owner wrote session's title: true when the owner did, false when orrery
// named it. An unknown session is ErrNoSession.
func (s *Store) SetSessionTitleByOwner(ctx context.Context, session string, byOwner bool) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		affected, err := queries.SetSessionTitleByOwner(ctx, sqlcgen.SetSessionTitleByOwnerParams{
			TitleByOwner: byOwner, ID: session,
		})
		return pieceWritten("owner-wrote title of session "+session, affected, err, ErrNoSession)
	})
}

// SessionPiecesOf returns the pieces of session. An unknown session is ErrNoSession.
func (s *Store) SessionPiecesOf(ctx context.Context, session string) (SessionPieces, error) {
	row, err := sqlcgen.New(s.read).GetSessionPieces(ctx, session)
	if errors.Is(err, sql.ErrNoRows) {
		return SessionPieces{}, fmt.Errorf("session %s: %w", session, ErrNoSession)
	}
	if err != nil {
		return SessionPieces{}, fmt.Errorf("get pieces of session %s: %w", session, err)
	}
	return SessionPieces{
		Code: row.Code, Colour: row.Colour, Symbol: row.Symbol, Place: row.Place, Description: row.Description,
		TitleByOwner: row.TitleByOwner,
	}, nil
}

// SetEpicQuestionDifference stores difference as the difference of epic's question seq. An unknown question is
// ErrNoQuestion.
func (s *Store) SetEpicQuestionDifference(ctx context.Context, epic string, seq int64, difference string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		affected, err := queries.SetEpicQuestionDifference(ctx, sqlcgen.SetEpicQuestionDifferenceParams{
			Difference: difference, Epic: epic, Seq: seq,
		})
		return pieceWritten(
			fmt.Sprintf("difference of question %d of epic %s", seq, epic),
			affected,
			err,
			ErrNoQuestion,
		)
	})
}

// SetEpicQuestionNeedKey stores needKey as the need key of epic's question seq. An unknown question is ErrNoQuestion.
func (s *Store) SetEpicQuestionNeedKey(ctx context.Context, epic string, seq int64, needKey string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		affected, err := queries.SetEpicQuestionNeedKey(ctx, sqlcgen.SetEpicQuestionNeedKeyParams{
			NeedKey: needKey, Epic: epic, Seq: seq,
		})
		return pieceWritten(fmt.Sprintf("need key of question %d of epic %s", seq, epic), affected, err, ErrNoQuestion)
	})
}

// SetEpicQuestionReversibility stores reversible as the flags of epic's question seq, one for each choice, true when
// that choice can be undone. A nil slice is stored as no flags, so the column always holds a JSON array. An unknown
// question is ErrNoQuestion.
func (s *Store) SetEpicQuestionReversibility(ctx context.Context, epic string, seq int64, reversible []bool) error {
	if reversible == nil {
		reversible = []bool{}
	}
	encoded, encodeErr := json.Marshal(reversible)
	if encodeErr != nil {
		return fmt.Errorf("encode reversibility of question %d of epic %s: %w", seq, epic, encodeErr)
	}
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		affected, err := queries.SetEpicQuestionReversibility(ctx, sqlcgen.SetEpicQuestionReversibilityParams{
			Reversibility: string(encoded), Epic: epic, Seq: seq,
		})
		return pieceWritten(
			fmt.Sprintf("reversibility of question %d of epic %s", seq, epic),
			affected,
			err,
			ErrNoQuestion,
		)
	})
}

// EpicQuestionPiecesOf returns the pieces of epic's question seq. An unknown question is ErrNoQuestion.
func (s *Store) EpicQuestionPiecesOf(ctx context.Context, epic string, seq int64) (QuestionPieces, error) {
	row, err := sqlcgen.New(s.read).
		GetEpicQuestionPieces(ctx, sqlcgen.GetEpicQuestionPiecesParams{Epic: epic, Seq: seq})
	if errors.Is(err, sql.ErrNoRows) {
		return QuestionPieces{}, fmt.Errorf("question %d of epic %s: %w", seq, epic, ErrNoQuestion)
	}
	if err != nil {
		return QuestionPieces{}, fmt.Errorf("get pieces of question %d of epic %s: %w", seq, epic, err)
	}
	var reversible []bool
	if err = json.Unmarshal([]byte(row.Reversibility), &reversible); err != nil {
		return QuestionPieces{}, fmt.Errorf("decode reversibility of question %d of epic %s: %w", seq, epic, err)
	}
	return QuestionPieces{Difference: row.Difference, NeedKey: row.NeedKey, Reversible: reversible}, nil
}

// SetCaptureDesign stores design as the design of evidence capture. An unknown capture is ErrNoCapture.
func (s *Store) SetCaptureDesign(ctx context.Context, capture, design string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		affected, err := queries.SetEvidenceCaptureDesign(ctx, sqlcgen.SetEvidenceCaptureDesignParams{
			Design: design, ID: capture,
		})
		return pieceWritten("design of capture "+capture, affected, err, ErrNoCapture)
	})
}

// SetCaptureSheet stores sheet as the sheet of evidence capture. An unknown capture is ErrNoCapture.
func (s *Store) SetCaptureSheet(ctx context.Context, capture, sheet string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		affected, err := queries.SetEvidenceCaptureSheet(ctx, sqlcgen.SetEvidenceCaptureSheetParams{
			Sheet: sheet, ID: capture,
		})
		return pieceWritten("sheet of capture "+capture, affected, err, ErrNoCapture)
	})
}

// SetCaptureKind stores kind as the kind of evidence capture. An unknown capture is ErrNoCapture.
func (s *Store) SetCaptureKind(ctx context.Context, capture, kind string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		affected, err := queries.SetEvidenceCaptureKind(
			ctx,
			sqlcgen.SetEvidenceCaptureKindParams{Kind: kind, ID: capture},
		)
		return pieceWritten("kind of capture "+capture, affected, err, ErrNoCapture)
	})
}

// CapturePiecesOf returns the pieces of evidence capture. An unknown capture is ErrNoCapture.
func (s *Store) CapturePiecesOf(ctx context.Context, capture string) (CapturePieces, error) {
	row, err := sqlcgen.New(s.read).GetEvidenceCapturePieces(ctx, capture)
	if errors.Is(err, sql.ErrNoRows) {
		return CapturePieces{}, fmt.Errorf("capture %s: %w", capture, ErrNoCapture)
	}
	if err != nil {
		return CapturePieces{}, fmt.Errorf("get pieces of capture %s: %w", capture, err)
	}
	return CapturePieces{Design: row.Design, Sheet: row.Sheet, Kind: row.Kind}, nil
}
