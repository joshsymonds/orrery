package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// UpkeepNotices returns the upkeep notices not yet told to the owner, oldest first.
func (s *Store) UpkeepNotices(ctx context.Context) ([]UpkeepNotice, error) {
	rows, err := sqlcgen.New(s.read).ListUntoldUpkeepNotices(ctx)
	if err != nil {
		return nil, fmt.Errorf("list untold upkeep notices: %w", err)
	}
	notices := make([]UpkeepNotice, 0, len(rows))
	for _, row := range rows {
		notice, decodeErr := upkeepNoticeOf(row)
		if decodeErr != nil {
			return nil, decodeErr
		}
		notices = append(notices, notice)
	}
	return notices, nil
}

// MarkUpkeepNoticeTold records that the owner was told the upkeep notice id at at. It returns an error when no untold
// upkeep notice has that id, and writes nothing then.
func (s *Store) MarkUpkeepNoticeTold(ctx context.Context, id int64, at time.Time) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		marked, err := queries.MarkUpkeepNoticeTold(ctx, sqlcgen.MarkUpkeepNoticeToldParams{Told: at.Unix(), ID: id})
		if err != nil {
			return fmt.Errorf("mark upkeep notice %d told: %w", id, err)
		}
		if marked == 0 {
			return fmt.Errorf("upkeep notice %d is not an untold upkeep notice", id)
		}
		return nil
	})
}

// upkeepNoticeOf returns row as an upkeep notice. Its items are decoded from the JSON array they are stored as.
func upkeepNoticeOf(row sqlcgen.UpkeepNotice) (UpkeepNotice, error) {
	var items []int64
	if err := json.Unmarshal([]byte(row.Items), &items); err != nil {
		return UpkeepNotice{}, fmt.Errorf("decode the items of upkeep notice %d: %w", row.ID, err)
	}
	notice := UpkeepNotice{
		ID: row.ID, Repository: row.Repository, Kind: row.Kind, Epic: row.Epic, Items: items, Text: row.Text,
		At: time.Unix(row.At, 0),
	}
	if row.Told != 0 {
		notice.Told = time.Unix(row.Told, 0)
	}
	return notice, nil
}
