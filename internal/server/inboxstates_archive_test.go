package server

import (
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// endConversations ends the pane and the headless session of the closure tests at endedAt, by a closed verdict for
// their change time, in the store at path. A non-zero seenAt marks both seen at that time, and a zero seenAt leaves
// both unseen.
func endConversations(t *testing.T, path string, endedAt, seenAt time.Time) {
	t.Helper()
	applyHeadlessAt(t, path, endedAt, store.EngineAdd{ID: closureHeadlessID, Dir: "/work/ended", State: "idle"})
	at, seen := endedAt, ""
	if !seenAt.IsZero() {
		at, seen = seenAt, stamp(seenAt)
		applyHeadlessAt(t, path, at, store.EngineSet{
			ID: closureHeadlessID, Changes: store.EngineChanges{Seen: optionalString(seen)},
		})
	}
	syncClosurePane(t, path, stamp(endedAt), seen, at)
	setClosureVerdict(t, path, closureVerdictOf(closureHeadlessID, endedAt, true), endedAt)
	setClosureVerdict(t, path, closureVerdictOf(closurePaneID, endedAt, true), endedAt)
}

// TestInboxStatesArchiveEnded ends a pane and a headless session, at the fixed clock closureStart, and checks when each
// lists archived. The two cases write the closure ids and the same clock, so each writes its own store.
func TestInboxStatesArchiveEnded(t *testing.T) {
	t.Parallel()
	// Ended and never seen, both list unarchived 23 hours after they ended and archived a day after.
	t.Run("EndedUnseen", func(t *testing.T) {
		t.Parallel()
		path := archiveStorePath(t)
		clock := &closureClock{now: closureStart()}
		endedAt := clock.now
		endConversations(t, path, endedAt, time.Time{})
		sessions := sessionsClientAt(t, pooledReader(t, path), clock.Now)

		clock.now = endedAt.Add(archiveDay - time.Hour)
		expectClosureArchived(t, sessions, "23 hours after it ended", false, false)

		clock.now = endedAt.Add(archiveDay)
		expectClosureArchived(t, sessions, "a day after it ended", true, true)
	})
	// Ended, then seen an hour later. Both list unarchived 23 hours after they ended and archived a day after.
	t.Run("EndedSeenAfterEnd", func(t *testing.T) {
		t.Parallel()
		path := archiveStorePath(t)
		clock := &closureClock{now: closureStart()}
		endedAt := clock.now
		endConversations(t, path, endedAt, endedAt.Add(time.Hour))
		sessions := sessionsClientAt(t, pooledReader(t, path), clock.Now)

		clock.now = endedAt.Add(archiveDay - time.Hour)
		expectClosureArchived(t, sessions, "23 hours after it ended", false, false)

		clock.now = endedAt.Add(archiveDay)
		expectClosureArchived(t, sessions, "a day after it ended", true, true)
	})
}
