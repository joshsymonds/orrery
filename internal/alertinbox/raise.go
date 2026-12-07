package alertinbox

import (
	"context"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// Raise records a as an alert of the owner's inbox and queues it to each of the owner's devices, then decides its push.
// settled is called once the raise is settled, so the notice that raised a can be settled with it. Not built yet.
func (in *Inbox) Raise(ctx context.Context, a Alert, settled func()) error {
	in.decide(ctx, a, settled)
	return notBuilt("Raise")
}

// List returns the open alerts of the caller's user. Not built yet.
func (in *Inbox) List(
	_ context.Context,
	_ clientinbox.Caller,
	_ *orreryv1.InboxListRequest,
) (*orreryv1.InboxListResponse, error) {
	return nil, notBuilt("List")
}

// Item returns the response a Take sends for item of kind, an alert or an alert cleared, with its seq left 0. Not built
// yet.
func (in *Inbox) Item(
	_ context.Context,
	_ clientinbox.ItemKind,
	_ string,
) (*orreryv1.InboxTakeResponse, error) {
	return nil, notBuilt("Item")
}

// History returns the notice history rows whose time is at or after since. Not built yet, so it returns no row.
func (in *Inbox) History(_ context.Context, _ int64) ([]store.NoticeHistoryRow, error) {
	return []store.NoticeHistoryRow{}, notBuilt("History")
}

// clear clears the alert id for reason on every device of its user, except the device named except, and ends its
// pushes. Not built yet, so it clears nothing and ends no push.
func (in *Inbox) clear(ctx context.Context, id, _, _ string) error {
	in.clearPushes(ctx, id)
	return notBuilt("clear")
}

// clearPushes ends the pushes of the alert id that are still in flight. Not built yet, so it does nothing.
func (in *Inbox) clearPushes(_ context.Context, _ string) {}

// showOpen shows each open alert on the desk and in-app. Not built yet.
func (in *Inbox) showOpen(_ context.Context) error {
	return notBuilt("showOpen")
}
