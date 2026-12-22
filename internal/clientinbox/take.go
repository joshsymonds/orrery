package clientinbox

import (
	"context"
	"errors"
	"fmt"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// Take streams the device's unsettled inbox items after req's sequence number to send, in sequence order, until ctx
// ends or a send fails. It is a TakePart. It refuses a device that another login holds, and an unknown device, before
// it opens a stream. While the stream is open it is counted by the StreamTracker, which the stream ends when Take
// returns.
func (q *DeviceQueue) Take(
	ctx context.Context,
	caller Caller,
	req *orreryv1.InboxTakeRequest,
	send func(*orreryv1.InboxTakeResponse) error,
) error {
	if err := q.owns(ctx, caller); err != nil {
		return err
	}
	ended := q.streams.StreamOpened(ctx, caller.Device)
	defer ended()
	return q.takeLoop(ctx, caller.Device, req.GetAfter(), send)
}

// takeLoop sends the device's items after the cursor after, a page at a time, until ctx ends or a send fails. It
// follows Events.Watch: it reads the next page at once after a full page, and otherwise waits for an item to be queued
// for the device, or for the keepalive, and then reads again from the last seq it sent.
func (q *DeviceQueue) takeLoop(
	ctx context.Context,
	device string,
	after int64,
	send func(*orreryv1.InboxTakeResponse) error,
) error {
	for {
		// The wake channel is taken before the read, so an item queued after the read ends the wait at once.
		wake := q.wakeChan(device)
		stored, err := q.st.DeviceItems(ctx, device, after, TakePage)
		if err != nil {
			// Cancellation can interrupt a PostgreSQL socket write before the
			// driver returns the context error. Honor the stream lifetime.
			if cause := ctx.Err(); cause != nil {
				return fmt.Errorf("take: %w", cause)
			}
			return internalError("clientinbox: read device items", err)
		}
		if after, err = q.sendItems(ctx, stored, after, send); err != nil {
			return err
		}
		if len(stored) == TakePage {
			continue
		}
		if awaitErr := q.await(ctx, wake, send); awaitErr != nil {
			return awaitErr
		}
	}
}

// sendItems renders and sends each of stored in order, and returns the seq of the last item it read, or after when
// stored holds none. An item whose renderer reports ErrItemGone is settled and passed over.
func (q *DeviceQueue) sendItems(
	ctx context.Context,
	stored []store.DeviceItem,
	after int64,
	send func(*orreryv1.InboxTakeResponse) error,
) (int64, error) {
	for _, row := range stored {
		item := Item{Device: row.Device, Kind: ItemKind(row.Kind), Item: row.Item}
		resp, renderErr := q.renderItem(ctx, item)
		switch {
		case errors.Is(renderErr, ErrItemGone):
			if settleErr := q.Settle(ctx, item.Device, item.Kind, item.Item); settleErr != nil {
				return after, internalError("clientinbox: settle gone item", settleErr)
			}
		case renderErr != nil:
			return after, renderErr
		default:
			resp.Seq = row.Seq
			if sendErr := send(resp); sendErr != nil {
				return after, fmt.Errorf("send item %d: %w", row.Seq, sendErr)
			}
		}
		after = row.Seq
	}
	return after, nil
}

// await waits until wake closes, which means an item was queued for the device, or until ctx ends. If Keepalive passes
// first, it sends a keepalive and returns, so the caller reads the device's items again.
func (q *DeviceQueue) await(
	ctx context.Context,
	wake <-chan struct{},
	send func(*orreryv1.InboxTakeResponse) error,
) error {
	fired, stop := q.clock.NewTimer(Keepalive)
	defer stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("take: %w", ctx.Err())
	case <-wake:
		return nil
	case <-fired:
		if err := send(&orreryv1.InboxTakeResponse{Item: &orreryv1.InboxTakeResponse_None{None: true}}); err != nil {
			return fmt.Errorf("send keepalive: %w", err)
		}
		return nil
	}
}

// renderItem renders item with the renderer of its kind. ErrItemGone passes through, wrapped. A missing renderer, a
// renderer error, or a renderer that returns no response ends the stream with an Internal error that names the kind.
func (q *DeviceQueue) renderItem(ctx context.Context, item Item) (*orreryv1.InboxTakeResponse, error) {
	renderer, ok := q.render[item.Kind]
	if !ok {
		return nil, internalError(fmt.Sprintf("clientinbox: no renderer for %s item", item.Kind), nil)
	}
	resp, err := renderer(ctx, item)
	if errors.Is(err, ErrItemGone) {
		return nil, fmt.Errorf("render %s item: %w", item.Kind, err)
	}
	if err != nil {
		return nil, internalError(fmt.Sprintf("clientinbox: render %s item", item.Kind), err)
	}
	if resp == nil {
		return nil, internalError(fmt.Sprintf("clientinbox: render %s item: no response", item.Kind), nil)
	}
	return resp, nil
}
