package grants

import (
	"context"
	"fmt"
	"slices"
)

// UnreadAdmit is the ruling that admits the waiting request Request on its hosts although their state cannot be read. A
// failed read means the broker has no readings of a host's pressure and memory to judge a request by, not that the host
// cannot run it, so whether to run it anyway is a judgement, and the ruling is that judgement: Plan grants the request
// once its members are admitted, with no readings to judge it by. Maker names who ruled, such as the warden of the
// request's host, and Reason says why. The broker keeps the ruling on the request for as long as it lives, so a rerun of
// it is admitted the same way, and the board shows the ruling on the request while it waits and on its run once granted.
// A host that reads again judges the request by its readings, as any other, whatever the ruling.
type UnreadAdmit struct {
	Request string
	Maker   string
	Reason  string
}

// AdmitUnread carries out ruling on the waiting request it names: the request is admitted on its hosts whether or not
// their state can be read, and the broker settles, so Plan judges the request at once. A later ruling on the request
// replaces the earlier one. It returns ErrNotWaiting, wrapped with the request id, when no request with that id waits,
// and ErrClosed after Close.
func (b *Broker) AdmitUnread(ruling UnreadAdmit) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return ErrClosed
	}
	i := slices.IndexFunc(b.waiting, func(entry *waiter) bool { return entry.id == ruling.Request })
	if i < 0 {
		return fmt.Errorf("admit request %s unread: %w", ruling.Request, ErrNotWaiting)
	}
	entry := b.waiting[i]
	entry.unreadAdmit = ruling
	ctx := context.Background()
	b.logger.InfoContext(ctx, "request admitted without host readings", "request", ruling.Request,
		"project", entry.req.Project, "kind", entry.req.Kind, "epic", entry.req.Epic, "ref", entry.req.Ref,
		"maker", ruling.Maker, "reason", ruling.Reason)
	b.settleLocked(ctx)
	return nil
}
