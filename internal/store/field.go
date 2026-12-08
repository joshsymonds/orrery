package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"google.golang.org/protobuf/proto"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// ErrNoFieldPlace reports that no piece of the field has the place asked for.
var ErrNoFieldPlace = errors.New("no field place")

// ErrNoFieldCluster reports that the field has no cluster with the id asked for.
var ErrNoFieldCluster = errors.New("no field cluster")

// ErrNoFieldLooked reports that the owner has not looked at the field.
var ErrNoFieldLooked = errors.New("no field look")

// ErrNoFieldWords reports that no piece of the field has the words asked for.
var ErrNoFieldWords = errors.New("no field piece words")

// ErrNoFieldSuggestion reports that the field has no Reorganize suggestion with the id asked for.
var ErrNoFieldSuggestion = errors.New("no field suggestion")

// ErrFieldEventPayload reports that a field event has no payload, so it has no kind to store.
var ErrFieldEventPayload = errors.New("field event has no payload")

// FieldCell is a cell of a field's grid, by its column and row.
type FieldCell struct {
	Col, Row int64
}

// FieldCluster is one of a field's clusters, by its stable id: its name, its tint (Hue), who named it (NamedBy, empty
// while the model named it) and the piece its name is stored against (Anchor), which keeps the name when the cluster
// splits. A cluster's pieces are not stored: they follow from where the pieces stand.
type FieldCluster struct {
	ID, Name, Hue, NamedBy, Anchor string
}

// FieldLooked is the place an owner last looked to in a field: Seq is the last event he has seen, and At is when he
// looked.
type FieldLooked struct {
	Seq int64
	At  time.Time
}

// FieldWords are a piece's words on the field: its title, its description, the real name it was given, and the login
// of the owner who edited the title, empty while the model wrote it.
type FieldWords struct {
	Title, Description, RealName, TitleBy string
}

// FieldMove is the cell a Reorganize suggestion would move a piece to.
type FieldMove struct {
	Piece string
	Cell  FieldCell
}

// FieldSuggestion is one of a field's Reorganize suggestions: its id, name, reason and tint, its position among the
// suggestions, and the cell each piece it would move stands on. Accepted is nil while the owner has not decided it, and
// otherwise says whether he accepted it. SetFieldSuggestion does not write Accepted; SettleFieldSuggestion does.
type FieldSuggestion struct {
	ID, Name, Reason, Hue string
	Position              int64
	Moves                 []FieldMove
	Accepted              *bool
}

// SetFieldPlace stores cell as the place of piece on the field of dir, replacing the place it had.
func (s *Store) SetFieldPlace(ctx context.Context, dir, piece string, cell FieldCell) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		params := sqlcgen.SetFieldPlaceParams{Dir: dir, Piece: piece, CellCol: cell.Col, CellRow: cell.Row}
		if err := queries.SetFieldPlace(ctx, params); err != nil {
			return fmt.Errorf("set place of %s on field %s: %w", piece, dir, err)
		}
		return nil
	})
}

// FieldPlaceOf returns the cell piece stands on in the field of dir. A piece with no place is ErrNoFieldPlace.
func (s *Store) FieldPlaceOf(ctx context.Context, dir, piece string) (FieldCell, error) {
	row, err := sqlcgen.New(s.read).GetFieldPlace(ctx, sqlcgen.GetFieldPlaceParams{Dir: dir, Piece: piece})
	if errors.Is(err, sql.ErrNoRows) {
		return FieldCell{}, fmt.Errorf("place of %s on field %s: %w", piece, dir, ErrNoFieldPlace)
	}
	if err != nil {
		return FieldCell{}, fmt.Errorf("get place of %s on field %s: %w", piece, dir, err)
	}
	return FieldCell{Col: row.CellCol, Row: row.CellRow}, nil
}

// SetFieldCluster stores cluster as a cluster of the field of dir, replacing the one with its id.
func (s *Store) SetFieldCluster(ctx context.Context, dir string, cluster FieldCluster) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		params := sqlcgen.SetFieldClusterParams{
			Dir: dir, ID: cluster.ID, Name: cluster.Name, Hue: cluster.Hue,
			NamedBy: cluster.NamedBy, Anchor: cluster.Anchor,
		}
		if err := queries.SetFieldCluster(ctx, params); err != nil {
			return fmt.Errorf("set cluster %s of field %s: %w", cluster.ID, dir, err)
		}
		return nil
	})
}

// FieldClusterOf returns the cluster with id of the field of dir. A field with no such cluster is ErrNoFieldCluster.
func (s *Store) FieldClusterOf(ctx context.Context, dir, id string) (FieldCluster, error) {
	row, err := sqlcgen.New(s.read).GetFieldCluster(ctx, sqlcgen.GetFieldClusterParams{Dir: dir, ID: id})
	if errors.Is(err, sql.ErrNoRows) {
		return FieldCluster{}, fmt.Errorf("cluster %s of field %s: %w", id, dir, ErrNoFieldCluster)
	}
	if err != nil {
		return FieldCluster{}, fmt.Errorf("get cluster %s of field %s: %w", id, dir, err)
	}
	return FieldCluster{ID: id, Name: row.Name, Hue: row.Hue, NamedBy: row.NamedBy, Anchor: row.Anchor}, nil
}

// FieldClustersOf returns the clusters of the field of dir in id order. A field with none returns none.
func (s *Store) FieldClustersOf(ctx context.Context, dir string) ([]FieldCluster, error) {
	rows, err := sqlcgen.New(s.read).ListFieldClusters(ctx, dir)
	if err != nil {
		return nil, fmt.Errorf("list clusters of field %s: %w", dir, err)
	}
	out := make([]FieldCluster, 0, len(rows))
	for _, row := range rows {
		out = append(out, FieldCluster{
			ID: row.ID, Name: row.Name, Hue: row.Hue, NamedBy: row.NamedBy, Anchor: row.Anchor,
		})
	}
	return out, nil
}

// RemoveFieldCluster removes the cluster with id from the field of dir. A field with no such cluster is
// ErrNoFieldCluster.
func (s *Store) RemoveFieldCluster(ctx context.Context, dir, id string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		rows, err := queries.DeleteFieldCluster(ctx, sqlcgen.DeleteFieldClusterParams{Dir: dir, ID: id})
		if err != nil {
			return fmt.Errorf("remove cluster %s of field %s: %w", id, dir, err)
		}
		if rows == 0 {
			return fmt.Errorf("cluster %s of field %s: %w", id, dir, ErrNoFieldCluster)
		}
		return nil
	})
}

// AppendFieldEvent appends event to the field of dir and returns its sequence, one more than the last append's. The
// event's payload kind is the name of the payload it holds, and its stored body is the event without its sequence,
// which the sequence column holds. An event with no payload is ErrFieldEventPayload.
func (s *Store) AppendFieldEvent(ctx context.Context, dir string, event *orreryv1.FieldEvent) (int64, error) {
	kind, err := fieldEventKind(event)
	if err != nil {
		return 0, err
	}
	body := &orreryv1.FieldEvent{Time: event.GetTime(), Payload: event.Payload}
	payload, err := proto.Marshal(body)
	if err != nil {
		return 0, fmt.Errorf("marshal %s event of field %s: %w", kind, dir, err)
	}
	var seq int64
	err = s.write(ctx, func(queries *sqlcgen.Queries) error {
		params := sqlcgen.AppendFieldEventParams{Dir: dir, Time: event.GetTime(), Kind: kind, Event: payload}
		appended, appendErr := queries.AppendFieldEvent(ctx, params)
		if appendErr != nil {
			return fmt.Errorf("append %s event to field %s: %w", kind, dir, appendErr)
		}
		seq = appended
		return nil
	})
	if err != nil {
		return 0, err
	}
	return seq, nil
}

// FieldEventsAfter returns the events of the field of dir with a sequence after seq, in the order the field saw them.
// Each event carries its sequence.
func (s *Store) FieldEventsAfter(ctx context.Context, dir string, seq int64) ([]*orreryv1.FieldEvent, error) {
	rows, err := sqlcgen.New(s.read).ListFieldEventsAfter(ctx, sqlcgen.ListFieldEventsAfterParams{Dir: dir, Seq: seq})
	if err != nil {
		return nil, fmt.Errorf("list events of field %s after %d: %w", dir, seq, err)
	}
	events := make([]*orreryv1.FieldEvent, 0, len(rows))
	for _, row := range rows {
		event := &orreryv1.FieldEvent{}
		if err = proto.Unmarshal(row.Event, event); err != nil {
			return nil, fmt.Errorf("unmarshal event %d of field %s: %w", row.Seq, dir, err)
		}
		event.Seq = row.Seq
		events = append(events, event)
	}
	return events, nil
}

// SetFieldLooked stores looked as the place login last looked to in the field of dir, replacing the one stored.
func (s *Store) SetFieldLooked(ctx context.Context, dir, login string, looked FieldLooked) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		params := sqlcgen.SetFieldLookedParams{Dir: dir, Login: login, Seq: looked.Seq, At: looked.At.Unix()}
		if err := queries.SetFieldLooked(ctx, params); err != nil {
			return fmt.Errorf("set look of %s on field %s: %w", login, dir, err)
		}
		return nil
	})
}

// FieldLookedOf returns the place login last looked to in the field of dir. An owner who has not looked is
// ErrNoFieldLooked.
func (s *Store) FieldLookedOf(ctx context.Context, dir, login string) (FieldLooked, error) {
	row, err := sqlcgen.New(s.read).GetFieldLooked(ctx, sqlcgen.GetFieldLookedParams{Dir: dir, Login: login})
	if errors.Is(err, sql.ErrNoRows) {
		return FieldLooked{}, fmt.Errorf("look of %s on field %s: %w", login, dir, ErrNoFieldLooked)
	}
	if err != nil {
		return FieldLooked{}, fmt.Errorf("get look of %s on field %s: %w", login, dir, err)
	}
	return FieldLooked{Seq: row.Seq, At: time.Unix(row.At, 0)}, nil
}

// SetFieldWords stores words as the words of piece on the field of dir, replacing the words it had.
func (s *Store) SetFieldWords(ctx context.Context, dir, piece string, words FieldWords) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		params := sqlcgen.SetFieldPieceWordsParams{
			Dir: dir, Piece: piece, Title: words.Title, Description: words.Description,
			RealName: words.RealName, TitleBy: words.TitleBy,
		}
		if err := queries.SetFieldPieceWords(ctx, params); err != nil {
			return fmt.Errorf("set words of %s on field %s: %w", piece, dir, err)
		}
		return nil
	})
}

// FieldWordsOf returns the words of piece on the field of dir. A piece with no words is ErrNoFieldWords.
func (s *Store) FieldWordsOf(ctx context.Context, dir, piece string) (FieldWords, error) {
	row, err := sqlcgen.New(s.read).GetFieldPieceWords(ctx, sqlcgen.GetFieldPieceWordsParams{Dir: dir, Piece: piece})
	if errors.Is(err, sql.ErrNoRows) {
		return FieldWords{}, fmt.Errorf("words of %s on field %s: %w", piece, dir, ErrNoFieldWords)
	}
	if err != nil {
		return FieldWords{}, fmt.Errorf("get words of %s on field %s: %w", piece, dir, err)
	}
	return FieldWords{Title: row.Title, Description: row.Description, RealName: row.RealName, TitleBy: row.TitleBy}, nil
}

// SetFieldSuggestion stores suggestion's name, reason, tint, position and moves as a Reorganize suggestion of the field
// of dir. Its moves are replaced whole. A suggestion that is stored already keeps its Accepted decision.
func (s *Store) SetFieldSuggestion(ctx context.Context, dir string, suggestion FieldSuggestion) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		params := sqlcgen.SetFieldSuggestionParams{
			Dir: dir, Suggestion: suggestion.ID, Position: suggestion.Position,
			Name: suggestion.Name, Reason: suggestion.Reason, Hue: suggestion.Hue,
		}
		if err := queries.SetFieldSuggestion(ctx, params); err != nil {
			return fmt.Errorf("set suggestion %s of field %s: %w", suggestion.ID, dir, err)
		}
		moves := sqlcgen.DeleteFieldSuggestionMovesParams{Dir: dir, Suggestion: suggestion.ID}
		if err := queries.DeleteFieldSuggestionMoves(ctx, moves); err != nil {
			return fmt.Errorf("clear moves of suggestion %s of field %s: %w", suggestion.ID, dir, err)
		}
		for _, move := range suggestion.Moves {
			add := sqlcgen.AddFieldSuggestionMoveParams{
				Dir: dir, Suggestion: suggestion.ID, Piece: move.Piece, CellCol: move.Cell.Col, CellRow: move.Cell.Row,
			}
			if err := queries.AddFieldSuggestionMove(ctx, add); err != nil {
				return fmt.Errorf("add move of %s in suggestion %s of field %s: %w",
					move.Piece, suggestion.ID, dir, err)
			}
		}
		return nil
	})
}

// FieldSuggestionsOf returns the Reorganize suggestions of the field of dir, in position order, each with its moves in
// piece order. A field with none returns none.
func (s *Store) FieldSuggestionsOf(ctx context.Context, dir string) ([]FieldSuggestion, error) {
	queries := sqlcgen.New(s.read)
	rows, err := queries.ListFieldSuggestions(ctx, dir)
	if err != nil {
		return nil, fmt.Errorf("list suggestions of field %s: %w", dir, err)
	}
	moveRows, err := queries.ListFieldSuggestionMoves(ctx, dir)
	if err != nil {
		return nil, fmt.Errorf("list suggestion moves of field %s: %w", dir, err)
	}
	movesOf := map[string][]FieldMove{}
	for _, move := range moveRows {
		movesOf[move.Suggestion] = append(movesOf[move.Suggestion], FieldMove{
			Piece: move.Piece, Cell: FieldCell{Col: move.CellCol, Row: move.CellRow},
		})
	}
	out := make([]FieldSuggestion, 0, len(rows))
	for _, row := range rows {
		accepted, decided, decideErr := fieldAccepted(row.Accepted)
		if decideErr != nil {
			return nil, fmt.Errorf("suggestion %s of field %s: %w", row.Suggestion, dir, decideErr)
		}
		suggestion := FieldSuggestion{
			ID: row.Suggestion, Position: row.Position, Name: row.Name, Reason: row.Reason, Hue: row.Hue,
			Moves: movesOf[row.Suggestion],
		}
		if decided {
			suggestion.Accepted = &accepted
		}
		out = append(out, suggestion)
		delete(movesOf, row.Suggestion)
	}
	if len(movesOf) != 0 {
		return nil, fmt.Errorf("field %s holds moves of suggestions it does not hold", dir)
	}
	return out, nil
}

// SettleFieldSuggestion records whether the owner accepted suggestion of the field of dir. An unknown suggestion is
// ErrNoFieldSuggestion.
func (s *Store) SettleFieldSuggestion(ctx context.Context, dir, suggestion string, accepted bool) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		var value int64
		if accepted {
			value = 1
		}
		params := sqlcgen.SettleFieldSuggestionParams{Accepted: value, Dir: dir, Suggestion: suggestion}
		rows, err := queries.SettleFieldSuggestion(ctx, params)
		if err != nil {
			return fmt.Errorf("settle suggestion %s of field %s: %w", suggestion, dir, err)
		}
		if rows == 0 {
			return fmt.Errorf("suggestion %s of field %s: %w", suggestion, dir, ErrNoFieldSuggestion)
		}
		return nil
	})
}

// fieldEventKind returns the name of the payload event holds, which is the kind the field stores it by. An event with
// no payload is ErrFieldEventPayload.
func fieldEventKind(event *orreryv1.FieldEvent) (string, error) {
	m := event.ProtoReflect()
	payload := m.WhichOneof(m.Descriptor().Oneofs().ByName("payload"))
	if payload == nil {
		return "", ErrFieldEventPayload
	}
	return string(payload.Name()), nil
}

// fieldAccepted reads a suggestion's accepted column, which is NULL while undecided, 1 when accepted and 0 when
// skipped. decided is false while the column is NULL, and otherwise accepted says whether the owner accepted it.
func fieldAccepted(column any) (accepted, decided bool, err error) {
	switch value := column.(type) {
	case nil:
		return false, false, nil
	case int64:
		return value != 0, true, nil
	default:
		return false, false, fmt.Errorf("accepted is %v (%T), want NULL, 0 or 1", value, value)
	}
}
