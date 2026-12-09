package node

import (
	"strconv"
	"testing"

	"github.com/joshsymonds/orrery/internal/holder"
)

// TestFollowSettlesHolderEndedMidRetry follows a holder whose first attach fails while the holder is still ending: its socket is
// gone and it still holds its lock, so the follow waits AttachTimeout on the agent's clock. The holder then ends, with its exit
// record and spool written and its lock released, and the clock moves past that wait. The next attempt finds the holder ended, so
// the follow settles as an ended holder's, with its exit record, and no wall-clock wait is made.
func TestFollowSettlesHolderEndedMidRetry(t *testing.T) {
	for _, kind := range awaitFollows() {
		t.Run(kind.name, func(t *testing.T) {
			local, stateDir := nodeLocal(t)
			agent, clock := awaitAgent(t, local, stateDir)
			h := newAwaitHolder(t, stateDir, strconv.Itoa(holder.WireVersion))
			pushes := &followPushes{}
			run := startFollow(t, agent, kind.work(stateDir), pushes)
			run.awaitTimers(t, clock, awaitAttemptTimers)
			h.writeSpool(t)
			h.writeExit(t)
			clock.Advance(holder.AttachTimeout)
			if err := h.release(); err != nil {
				t.Fatalf("end the holder's lock: %v", err)
			}
			checkStreamed(t, run.await(), pushes, kind, true)
			h.check(t)
		})
	}
}
