package alertinbox

import (
	"context"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	"github.com/joshsymonds/orrery/internal/deskstream"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/store"
)

// supersededReason is the reason an alert is cleared when a newer alert of its key is raised.
const supersededReason = "superseded"

// Raise records alert as an alert of the owner's inbox and queues it to each of the owner's devices, then decides its
// push. settled is called once the raise is settled, so the notice that raised alert can be settled with it. An alert
// already recorded queues nothing: a cleared one is settled at once, and an open one is decided again.
func (in *Inbox) Raise(ctx context.Context, alert Alert, settled func()) error {
	row := store.AlertRow{
		ID: alert.ID, User: "", Key: store.NoticeHistoryKey(alert.Key), State: alert.State, Title: alert.Title,
		Body: alert.Body, Block: alert.Block, BlockRef: alert.BlockRef, Message: alert.Message, Quiet: alert.Quiet,
		Time: in.cfg.Now().Unix(),
	}
	recorded, err := in.cfg.Store.RecordAlert(ctx, row)
	if err != nil {
		return fmt.Errorf("alertinbox: record alert %s: %w", alert.ID, err)
	}
	if !recorded {
		return in.reraise(ctx, alert, settled)
	}
	return in.raised(ctx, alert, row, settled)
}

// raised does the steps of a new alert after it is recorded: it clears the open alerts of its key that it supersedes,
// shows it unless it is quiet, queues it to the owner's devices and hands it to decide.
func (in *Inbox) raised(ctx context.Context, alert Alert, row store.AlertRow, settled func()) error {
	if err := in.clearSuperseded(ctx, row); err != nil {
		return err
	}
	if !row.Quiet {
		in.show(row)
	}
	if err := in.queueAlert(ctx, alert.ID); err != nil {
		return err
	}
	in.decide(ctx, alert, settled)
	return nil
}

// List returns the open alerts whose user is ” or the caller's login, oldest first.
func (in *Inbox) List(
	ctx context.Context,
	caller clientinbox.Caller,
	_ *orreryv1.InboxListRequest,
) (*orreryv1.InboxListResponse, error) {
	open, err := in.cfg.Store.OpenAlerts(ctx)
	if err != nil {
		return nil, fmt.Errorf("alertinbox: list open alerts: %w", err)
	}
	alerts := make([]*orreryv1.Alert, 0, len(open))
	for _, row := range open {
		if row.User != "" && row.User != caller.Login {
			continue
		}
		var a *orreryv1.Alert
		if a, err = in.alertOf(ctx, row); err != nil {
			return nil, err
		}
		alerts = append(alerts, a)
	}
	return &orreryv1.InboxListResponse{Alerts: alerts}, nil
}

// Item returns the response a Take sends for item of kind: an alert, or an alert cleared. Its seq is left 0. Any other
// kind is an error.
func (in *Inbox) Item(
	ctx context.Context,
	kind clientinbox.ItemKind,
	item string,
) (*orreryv1.InboxTakeResponse, error) {
	switch kind {
	case clientinbox.ItemAlert:
		row, err := in.cfg.Store.Alert(ctx, item)
		if err != nil {
			return nil, fmt.Errorf("alertinbox: read alert %s: %w", item, err)
		}
		a, err := in.alertOf(ctx, row)
		if err != nil {
			return nil, err
		}
		return &orreryv1.InboxTakeResponse{Item: &orreryv1.InboxTakeResponse_Alert{Alert: a}}, nil
	case clientinbox.ItemCleared:
		row, err := in.cfg.Store.Alert(ctx, item)
		if err != nil {
			return nil, fmt.Errorf("alertinbox: read alert %s: %w", item, err)
		}
		a, err := in.alertOf(ctx, row)
		if err != nil {
			return nil, err
		}
		cleared := &orreryv1.AlertCleared{Id: row.ID, Reason: row.ClearedReason, Seen: a.GetSeen()}
		return &orreryv1.InboxTakeResponse{Item: &orreryv1.InboxTakeResponse_Cleared{Cleared: cleared}}, nil
	default:
		return nil, fmt.Errorf("alertinbox: item of kind %q is not an alert or a cleared alert", kind)
	}
}

// History returns the notice history rows whose time is at or after since.
func (in *Inbox) History(ctx context.Context, since int64) ([]store.NoticeHistoryRow, error) {
	rows, err := in.cfg.Store.NoticeHistory(ctx, since)
	if err != nil {
		return nil, fmt.Errorf("alertinbox: notice history since %d: %w", since, err)
	}
	return rows, nil
}

// reraise handles an alert that is already recorded. It queues nothing: a cleared alert is settled at once, and an
// open one is decided again.
func (in *Inbox) reraise(ctx context.Context, alert Alert, settled func()) error {
	row, err := in.cfg.Store.Alert(ctx, alert.ID)
	if err != nil {
		return fmt.Errorf("alertinbox: read alert %s: %w", alert.ID, err)
	}
	if row.Cleared != 0 {
		settled()
		return nil
	}
	in.decide(ctx, alert, settled)
	return nil
}

// clearSuperseded clears each other open alert of row's key, as superseded by row.
func (in *Inbox) clearSuperseded(ctx context.Context, row store.AlertRow) error {
	open, err := in.cfg.Store.OpenAlerts(ctx)
	if err != nil {
		return fmt.Errorf("alertinbox: list open alerts: %w", err)
	}
	var errs []error
	for _, other := range open {
		if other.ID == row.ID || other.Key != row.Key {
			continue
		}
		if err = in.clear(ctx, other.ID, supersededReason, ""); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// queueAlert queues the alert id to each device of each known user, once per device.
func (in *Inbox) queueAlert(ctx context.Context, id string) error {
	devices, err := in.devices(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, d := range devices {
		if _, err = in.cfg.Queue.Queue(ctx, d.GetId(), clientinbox.ItemAlert, id); err != nil {
			errs = append(errs, fmt.Errorf("alertinbox: queue alert %s to device %s: %w", id, d.GetId(), err))
		}
	}
	return errors.Join(errs...)
}

// devices returns the devices of each login the client inbox knows.
func (in *Inbox) devices(ctx context.Context) ([]*orreryv1.Device, error) {
	users, err := in.cfg.Users.Users(ctx)
	if err != nil {
		return nil, fmt.Errorf("alertinbox: list users: %w", err)
	}
	var all []*orreryv1.Device
	for _, user := range users {
		var devices []*orreryv1.Device
		if devices, err = in.cfg.Registry.Devices(ctx, user); err != nil {
			return nil, fmt.Errorf("alertinbox: list devices of a user: %w", err)
		}
		all = append(all, devices...)
	}
	return all, nil
}

// clear clears the alert id for reason, when it is open. It then queues the clear to each device of each known user
// except the device named except, and ends the alert's pushes. Last, it ends the alert's key on Pages when no other
// open alert the Pages shows holds it. Nothing is done when the alert is not open.
func (in *Inbox) clear(ctx context.Context, id, reason, except string) error {
	row, err := in.cfg.Store.Alert(ctx, id)
	if err != nil {
		return fmt.Errorf("alertinbox: read alert %s: %w", id, err)
	}
	changed, err := in.cfg.Store.ClearAlert(ctx, id, in.cfg.Now().Unix(), reason)
	if err != nil {
		return fmt.Errorf("alertinbox: clear alert %s: %w", id, err)
	}
	if !changed {
		return nil
	}
	queueErr := in.queueClear(ctx, id, except)
	in.clearPushes(ctx, id)
	return errors.Join(queueErr, in.endKey(ctx, row))
}

// queueClear queues the clear of the alert id to each device of each known user except the device named except. A
// device that took the alert, by a delivered or a seen ack, gets its cleared item. Any other device has its alert item
// settled, so it is never sent the alert. A settle the queue refuses is logged and passed over: a device registered
// after the alert was raised holds no alert item to settle.
func (in *Inbox) queueClear(ctx context.Context, id, except string) error {
	acks, err := in.cfg.Store.AlertAcks(ctx, id)
	if err != nil {
		return fmt.Errorf("alertinbox: list acks of alert %s: %w", id, err)
	}
	took := map[string]bool{}
	for _, ack := range acks {
		if ack.Delivered != 0 || ack.Seen != 0 {
			took[ack.Device] = true
		}
	}
	devices, err := in.devices(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, d := range devices {
		device := d.GetId()
		if device == except {
			continue
		}
		if took[device] {
			if _, err = in.cfg.Queue.Queue(ctx, device, clientinbox.ItemCleared, id); err != nil {
				errs = append(errs, fmt.Errorf("alertinbox: queue cleared %s to device %s: %w", id, device, err))
			}
			continue
		}
		if err = in.cfg.Queue.Settle(ctx, device, clientinbox.ItemAlert, id); err != nil {
			in.cfg.Logger.ErrorContext(ctx, "settle alert item", "alert", id, "device", device, "error", err)
		}
	}
	return errors.Join(errs...)
}

// clearPushes sends one clear to each subscription that has an accepted push of the alert id, so the push is ended. A
// failed clear is logged.
func (in *Inbox) clearPushes(ctx context.Context, id string) {
	pushes, err := in.cfg.Store.AlertPushes(ctx, id)
	if err != nil {
		in.cfg.Logger.ErrorContext(ctx, "list alert pushes", "alert", id, "error", err)
		return
	}
	accepted := map[string]bool{}
	for _, p := range pushes {
		if p.Accepted != 0 {
			accepted[p.Endpoint] = true
		}
	}
	if len(accepted) == 0 {
		return
	}
	subs, err := in.cfg.Relay.Subscriptions()
	if err != nil {
		in.cfg.Logger.ErrorContext(ctx, "list push subscriptions", "alert", id, "error", push.RedactEndpoints(err))
		return
	}
	row, err := in.cfg.Store.Alert(ctx, id)
	if err != nil {
		in.cfg.Logger.ErrorContext(ctx, "read alert of a clear", "alert", id, "error", err)
		return
	}
	for _, sub := range subs {
		if !accepted[sub.Endpoint] {
			continue
		}
		clearing := push.Clear{
			Host: in.pushHost(row.Key), Pane: row.Key.Pane, Session: row.Key.Session, Epic: row.Key.Epic,
			Alert: row.Key.Alert, ID: id, Seen: in.cfg.Now().Unix(),
			Design: row.Key.Design, DesignEpic: row.Key.DesignEpic, DesignContract: row.Key.DesignContract,
			DesignQuestion: row.Key.DesignQuestion, DesignStep: row.Key.DesignStep,
		}
		if err = in.cfg.Relay.PublishClearTo(ctx, sub, clearing); err != nil {
			in.cfg.Logger.ErrorContext(ctx, "publish alert clear", "alert", id, "error", push.RedactEndpoints(err))
		}
	}
}

// pushHost is the host a push or clear of key names: the key's host when key is a pane's and names one, else the
// inbox's own host, as notice.Notices names it.
func (in *Inbox) pushHost(key store.NoticeHistoryKey) string {
	if key.Pane != "" && key.Host != "" {
		return key.Host
	}
	return in.cfg.Host
}

// endKey ends row's key on Pages, unless another open alert that Pages shows holds the same key.
func (in *Inbox) endKey(ctx context.Context, row store.AlertRow) error {
	open, err := in.cfg.Store.OpenAlerts(ctx)
	if err != nil {
		return fmt.Errorf("alertinbox: list open alerts: %w", err)
	}
	for _, other := range open {
		if other.Key == row.Key && !other.Quiet {
			return nil
		}
	}
	in.cfg.Pages.End(notice.Key(row.Key))
	return nil
}

// show shows row on Pages under its key.
func (in *Inbox) show(row store.AlertRow) {
	in.cfg.Pages.Show(notice.Key(row.Key), deskstream.Notice{
		State: row.State, Title: row.Title, Body: row.Body, Block: row.Block, BlockRef: row.BlockRef,
		Message: row.Message,
	})
}

// showOpen shows each open alert that is not quiet on Pages.
func (in *Inbox) showOpen(ctx context.Context) error {
	open, err := in.cfg.Store.OpenAlerts(ctx)
	if err != nil {
		return fmt.Errorf("alertinbox: list open alerts: %w", err)
	}
	for _, row := range open {
		if !row.Quiet {
			in.show(row)
		}
	}
	return nil
}

// alertOf returns row as an Alert message, with the earliest seen time of its acks, or 0 when none is set.
func (in *Inbox) alertOf(ctx context.Context, row store.AlertRow) (*orreryv1.Alert, error) {
	acks, err := in.cfg.Store.AlertAcks(ctx, row.ID)
	if err != nil {
		return nil, fmt.Errorf("alertinbox: list acks of alert %s: %w", row.ID, err)
	}
	return &orreryv1.Alert{
		Id: row.ID, Key: keyString(row.Key), State: row.State, Title: row.Title, Body: row.Body, Block: row.Block,
		Message: row.Message, Time: row.Time, Quiet: row.Quiet, Seen: earliestSeen(acks),
	}, nil
}

// earliestSeen returns the earliest non-zero seen time of acks, or 0 when none is set.
func earliestSeen(acks []store.AlertAckRow) int64 {
	var earliest int64
	for _, ack := range acks {
		if ack.Seen != 0 && (earliest == 0 || ack.Seen < earliest) {
			earliest = ack.Seen
		}
	}
	return earliest
}

// keyString returns key as an Alert message names it: '<field>:<value>' for the one field key sets. A pane is
// 'pane:<host>:<pane>' and a design is 'design:<design>:<part>:<id>', where part names the design's one set part.
func keyString(key store.NoticeHistoryKey) string {
	switch {
	case key.Pane != "":
		return "pane:" + key.Host + ":" + key.Pane
	case key.Session != "":
		return "session:" + key.Session
	case key.Epic != "":
		return "epic:" + key.Epic
	case key.Alert != "":
		return "alert:" + key.Alert
	case key.Account != "":
		return "account:" + key.Account
	case key.Design != "":
		return designKeyString(key)
	default:
		return ""
	}
}

// designKeyString returns the key of a design notice: 'design:<design>:<part>:<id>', where part is the one design part
// that is set.
func designKeyString(key store.NoticeHistoryKey) string {
	part, id := "", ""
	switch {
	case key.DesignEpic != "":
		part, id = "epic", key.DesignEpic
	case key.DesignContract != "":
		part, id = "contract", key.DesignContract
	case key.DesignQuestion != "":
		part, id = "question", key.DesignQuestion
	case key.DesignStep != "":
		part, id = "step", key.DesignStep
	}
	return "design:" + key.Design + ":" + part + ":" + id
}
