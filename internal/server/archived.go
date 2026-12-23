package server

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/store"
)

// The kinds of list row an archive mark names. They are the kinds store.ArchiveRow accepts.
const (
	archiveKindSession  = "session"
	archiveKindHeadless = "headless"
)

// stateStopped is the headless state of a session the owner stopped. stateFailed is the state of one that failed.
const stateStopped = "stopped"

// floorAge is the seven-day floor: how long any list row must go unchanged before it ages out, whatever its state and
// whether or not it is live (see floorAged).
const floorAge = 7 * 24 * time.Hour

// archiveKey names one list row by its kind and id.
type archiveKey struct {
	kind, id string
}

// archiveMarks maps each row that has an archive mark to that mark. A row with no mark is absent, and reads as the zero
// mark.
type archiveMarks map[archiveKey]store.ArchiveMark

// readArchiveMarks reads every archive mark through reader into a map keyed by kind and id. A nil reader has no marks,
// so the rows are judged by aging alone. A failed read answers unavailable for store.ErrUnavailable and internal
// otherwise, with fixed messages.
func readArchiveMarks(ctx context.Context, reader *store.Reader) (archiveMarks, error) {
	marks := archiveMarks{}
	if reader == nil {
		return marks, nil
	}
	rows, err := reader.ArchivedRows(ctx)
	if errors.Is(err, store.ErrUnavailable) {
		return nil, listError(connect.CodeUnavailable, "store unavailable")
	}
	if err != nil {
		return nil, listError(connect.CodeInternal, "read archive marks")
	}
	for _, row := range rows {
		marks[archiveKey{kind: row.Kind, id: row.ID}] = row
	}
	return marks, nil
}

// archivedRow is the archive rule every list applies at its now. changed is the row's change time in unix seconds, mark
// is its mark, and aged reports whether the row ages out at now (see floorAged and endedAged). A mark with
// an archived_at archives the row while changed is at or before archived_at, so a row that changes after its archive
// comes back. Otherwise an aged row is archived unless the owner unarchived it at or after its last change, so an
// unarchived row stays out of aging until it changes.
func archivedRow(mark store.ArchiveMark, changed int64, aged bool) bool {
	if !mark.ArchivedAt.IsZero() && changed <= mark.ArchivedAt.Unix() {
		return true
	}
	if !aged {
		return false
	}
	return !unarchivedAtChange(mark, changed)
}

// unarchivedAtChange reports whether the owner unarchived the row mark marks at or after its change time changed, unix
// seconds. Such a row stays out of aging, and out of ended, until it changes again.
func unarchivedAtChange(mark store.ArchiveMark, changed int64) bool {
	return !mark.UnarchivedAt.IsZero() && mark.UnarchivedAt.Unix() >= changed
}

// floorAged reports whether a row changed at changed, unix seconds, ages out at now by the seven-day floor: it changed
// at least floorAge before now. The floor applies to every list row, whatever its state and whether or not it is live,
// and is added to each row's other rules.
func floorAged(changed int64, now time.Time) bool {
	return changed <= now.Add(-floorAge).Unix()
}

// sessionChanged reads a session row's changed column as unix seconds. A column that is not unix seconds reads as 0,
// so a mark the row has stands until the row carries a change time after it.
func sessionChanged(value string) int64 {
	changed, err := parseStamp(value)
	if err != nil {
		return 0
	}
	return changed
}
