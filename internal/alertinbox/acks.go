package alertinbox

import (
	"context"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/notice"
)

// AckAlerts records the caller's acks of alerts: each device's delivered and seen times for them. A delivered ack goes to
// delivered, and a seen ack clears the alert on the caller's other devices. Not built yet, so no ack is recorded.
func (in *Inbox) AckAlerts(ctx context.Context, caller clientinbox.Caller, acks []*orreryv1.AlertAck) error {
	for _, ack := range acks {
		if ack.GetState() == orreryv1.AlertAckState_ALERT_ACK_STATE_DELIVERED {
			in.delivered(ack.GetAlertId(), caller.Device)
		}
		if ack.GetState() == orreryv1.AlertAckState_ALERT_ACK_STATE_SEEN {
			if err := in.clear(ctx, ack.GetAlertId(), "seen", caller.Device); err != nil {
				return err
			}
		}
	}
	return notBuilt("AckAlerts")
}

// SeenKey records that the owner saw the notice keyed by key at at. A seen clears the alert the key names on every
// device. Not built yet, so it does nothing.
func (in *Inbox) SeenKey(_ context.Context, _ notice.Key, _ int64) {}

// ReadAll marks every alert read. Not built yet.
func (in *Inbox) ReadAll(_ context.Context) error {
	return notBuilt("ReadAll")
}

// listenAcks listens for the acks the client inbox's queue reports, and returns the stop that ends the listening. Not
// built yet, so it listens for nothing.
func (in *Inbox) listenAcks() (stop func()) {
	return func() {}
}
