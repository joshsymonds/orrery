package grants

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/fleet"
)

// AdmitRuling is the ruling that admits the waiting request Request on the machines it is judged on, whatever room they
// have. Admission holds a request for what the engine can count (see AdmitWaives): the memory, cores, GPUs and video
// memory its machine has free by the sizes of the runs counted on it, a machine that is settling, a host whose state
// cannot be read, or, for an unsized request, a reading newer than the last unsized grant or any reading at all. Each
// of those is the engine's count of the machine, not the machine: a run may use far less than its size, and a missing
// or failed reading means the broker has no figures, not that the machine cannot run work. Whether to run the request
// anyway is a judgement, and the ruling is that judgement: Plan grants the request once its members are admitted, and
// asks its machines nothing (see hostLedger.fits). It waives no pool rule: the request still waits for its pool's cap,
// for its members and for the listing of a class. Maker names who ruled, such as the warden of the request's host, and
// Reason says why. The broker keeps the ruling on the request for as long as it lives, so a rerun of it is admitted the
// same way, and the board shows the ruling on the request while it waits and on its run once granted.
type AdmitRuling struct {
	Request string
	Maker   string
	Reason  string
}

// AdmitWaives reports whether reason is a wait an admit ruling waives: one admission holds a request for on a machine
// it is judged on. A request that waits for its pool's cap, for its pool's members or for the listing of a class waits
// for no judgement of a machine, so a ruling changes nothing for it until that wait ends.
func AdmitWaives(reason WaitReason) bool {
	switch reason {
	case WaitCapacity: // Only for a currently eligible incarnation; Admit never opens the barrier.
		return true
	case WaitMemory, WaitCores, WaitGPU, WaitVRAM, WaitSettling, WaitHostUnread, WaitFreshReading, WaitNoReading:
		return true
	case WaitWarden, WaitCap, WaitMembers, WaitListing, "":
		return false
	}
	return false
}

// Admit carries out rulings, each on the waiting request it names: the request is admitted on the machines it is judged
// on whatever room they have, and the broker settles once, so Plan judges them all at once. A later ruling on a request
// replaces the earlier one. It returns ErrNotWaiting, naming each request that does not wait, and admits none when
// there is one, and it returns ErrClosed after Close.
func (b *Broker) Admit(rulings []AdmitRuling) error {
	if b.Ruled() {
		return fleet.ErrRulingsUnavailable
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return ErrClosed
	}
	admitted := make(map[*waiter]AdmitRuling, len(rulings))
	var missing []string
	for _, ruling := range rulings {
		i := slices.IndexFunc(b.waiting, func(entry *waiter) bool { return entry.id == ruling.Request })
		if i < 0 {
			missing = append(missing, ruling.Request)
			continue
		}
		admitted[b.waiting[i]] = ruling
	}
	if len(missing) > 0 {
		return fmt.Errorf("admit: %s not waiting: %w", strings.Join(missing, ", "), ErrNotWaiting)
	}
	// Pin only the incarnations open at this ruling. Do the whole batch's
	// validation first so a closed route cannot leave a partial admission.
	permits := make(map[*waiter][]*capacityPermit)
	if len(b.fleet.capacity) != 0 {
		for entry := range admitted {
			current, err := b.admissionPermitsLocked(entry)
			if err != nil {
				return err
			}
			permits[entry] = current
		}
	}
	ctx := context.Background()
	for _, entry := range b.waiting {
		ruling, ok := admitted[entry]
		if !ok {
			continue
		}
		entry.admit = ruling
		entry.permits = permits[entry]
		b.logger.InfoContext(ctx, "request admitted by a ruling", "request", ruling.Request,
			"project", entry.req.Project, "kind", entry.req.Kind, "epic", entry.req.Epic, "ref", entry.req.Ref,
			"waited_for", entry.reason, "maker", ruling.Maker, "reason", ruling.Reason)
	}
	b.settleLocked(ctx)
	return nil
}
