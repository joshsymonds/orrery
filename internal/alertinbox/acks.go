package alertinbox

import (
	"context"
	"errors"
	"fmt"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/store"
)

// seenReason is the reason an alert is cleared once the owner has seen it.
const seenReason = "seen"

// AckAlerts records the caller's acks of alerts: each device's delivered and seen times for them. A delivered ack is
// recorded and then handed to delivered. A seen ack is recorded and clears the alert on the caller's other devices. An
// ack for an unknown alert is logged and skipped. A caller with no device is refused with clientinbox.ErrNoDevice, and an
// ack with no state is an invalid argument, refused before any ack is recorded.
func (in *Inbox) AckAlerts(ctx context.Context, caller clientinbox.Caller, acks []*orreryv1.AlertAck) error {
	if caller.Device == "" {
		return clientinbox.ErrNoDevice
	}
	for _, ack := range acks {
		switch ack.GetState() {
		case orreryv1.AlertAckState_ALERT_ACK_STATE_DELIVERED, orreryv1.AlertAckState_ALERT_ACK_STATE_SEEN:
		default:
			return unackedState(ack)
		}
	}
	now := in.cfg.Now().Unix()
	for _, ack := range acks {
		id := ack.GetAlertId()
		if _, err := in.cfg.Store.Alert(ctx, id); err != nil {
			if errors.Is(err, store.ErrNoAlert) {
				in.cfg.Logger.WarnContext(ctx, "ack of unknown alert", "alert", id, "device", caller.Device)
				continue
			}
			return fmt.Errorf("alertinbox: read alert %s: %w", id, err)
		}
		at := ack.GetTime()
		if at == 0 {
			at = now
		}
		if err := in.recordAck(ctx, ack, id, caller.Device, at); err != nil {
			return err
		}
	}
	return nil
}

// unackedState is the invalid-argument error of an ack that has no state the inbox acts on.
func unackedState(ack *orreryv1.AlertAck) *connect.Error {
	return connect.NewError(connect.CodeInvalidArgument,
		fmt.Errorf("alertinbox: ack of alert %s has state %s", ack.GetAlertId(), ack.GetState()))
}

// recordAck records the ack of alert id by device at at, and then acts on its state: a delivered ack is handed to
// delivered, and a seen ack clears the alert on the device's other devices.
func (in *Inbox) recordAck(ctx context.Context, ack *orreryv1.AlertAck, id, device string, at int64) error {
	seen := ack.GetState() == orreryv1.AlertAckState_ALERT_ACK_STATE_SEEN
	row := store.AlertAckRow{Alert: id, Device: device}
	if seen {
		row.Seen = at
	} else {
		row.Delivered = at
	}
	if _, err := in.cfg.Store.AckAlert(ctx, row); err != nil {
		return fmt.Errorf("alertinbox: ack alert %s by device %s: %w", id, device, err)
	}
	if seen {
		return in.clear(ctx, id, seenReason, device)
	}
	in.delivered(id, device)
	return nil
}

// SeenKey records that the owner saw the notice keyed by key. Every open alert of key is cleared as seen, on every
// device. A failed clear is logged, since a notice has no caller to return it to.
func (in *Inbox) SeenKey(ctx context.Context, key notice.Key, _ int64) {
	open, err := in.cfg.Store.OpenAlerts(ctx)
	if err != nil {
		in.cfg.Logger.ErrorContext(ctx, "list open alerts of a seen key", "error", err)
		return
	}
	for _, row := range open {
		if row.Key != store.NoticeHistoryKey(key) {
			continue
		}
		if err = in.clear(ctx, row.ID, seenReason, ""); err != nil {
			in.cfg.Logger.ErrorContext(ctx, "clear seen alert", "alert", row.ID, "error", err)
		}
	}
}

// resolvedReason is the reason an alert is cleared once what it asked for is over.
const resolvedReason = "resolved"

// Resolve clears the alert with id, because nothing is left to decide about it. It reports whether the inbox ever took
// that alert, so a caller whose raise was cut short learns what became of it. An alert that is cleared already is left
// as it is.
func (in *Inbox) Resolve(ctx context.Context, id string) (taken bool, err error) {
	err = in.clear(ctx, id, resolvedReason, "")
	if errors.Is(err, store.ErrNoAlert) {
		return false, nil
	}
	return err == nil, err
}

// listenAcks listens for the acks the client inbox's queue reports, for as long as ctx lives. Each acknowledged alert
// item is recorded as the device's delivered ack, and then handed to delivered. It returns the stop that ends the
// listening.
func (in *Inbox) listenAcks(ctx context.Context) (stop func()) {
	return in.cfg.Queue.Listen(func(acked clientinbox.Acked) {
		for _, item := range acked.Items {
			if item.Kind != clientinbox.ItemAlert {
				continue
			}
			row := store.AlertAckRow{Alert: item.Item, Device: acked.Device, Delivered: in.cfg.Now().Unix()}
			if _, err := in.cfg.Store.AckAlert(ctx, row); err != nil {
				in.cfg.Logger.ErrorContext(ctx, "record acked alert", "alert", item.Item, "error", err)
				continue
			}
			in.delivered(item.Item, acked.Device)
		}
	})
}
