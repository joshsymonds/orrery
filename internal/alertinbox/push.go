package alertinbox

import (
	"context"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/store"
)

// pushKey names one push's retry loop: the push of an alert to a device's endpoint.
type pushKey struct {
	alert    string
	device   string
	endpoint string
}

// hold is the wait of an alert's push while some devices are in the foreground. foreground holds those devices, and
// waiting the ones whose stream has not ended and that have not left the foreground. settled holds the raises that
// wait for the decision.
type hold struct {
	alert      Alert
	foreground map[string]bool
	waiting    map[string]bool
	settled    []func()
	stop       func() bool
}

// decide decides the push of alert, and calls settled once the decision is made. An alert with a push already, or one
// that is cleared, is settled at once and pushes nothing. With no device in the foreground the push goes at once. With
// some, the push waits for their acks, as await describes.
func (in *Inbox) decide(ctx context.Context, alert Alert, settled func()) {
	ctx = context.WithoutCancel(ctx)
	done, err := in.pushedOrCleared(ctx, alert.ID)
	if err != nil {
		in.cfg.Logger.ErrorContext(ctx, "read alert before its push", "alert", alert.ID, "error", err)
		settled()
		return
	}
	if done {
		settled()
		return
	}
	foreground := in.foregroundDevices(ctx)
	if len(foreground) == 0 {
		in.pushAlert(ctx, alert)
		settled()
		return
	}
	in.await(ctx, alert, foreground, settled)
}

// await holds alert's push for the acks of the foreground devices. It registers the hold before it reads the acks
// already stored, so an ack that lands meanwhile is seen either by delivered or by that read. A second raise of a held
// alert joins its hold, and its settled runs with the hold's decision.
func (in *Inbox) await(ctx context.Context, alert Alert, foreground []string, settled func()) {
	in.mu.Lock()
	if held, ok := in.holds[alert.ID]; ok {
		held.settled = append(held.settled, settled)
		in.mu.Unlock()
		return
	}
	held := &hold{
		alert: alert, foreground: toSet(foreground), waiting: toSet(foreground), settled: []func(){settled},
	}
	in.holds[alert.ID] = held
	held.stop = in.cfg.After(AckWait, func() { in.resolve(ctx, held, true) })
	in.mu.Unlock()

	acks, err := in.cfg.Store.AlertAcks(ctx, alert.ID)
	if err != nil {
		// The hold stays: AckWait, or the foreground devices ending, still decides the push.
		in.cfg.Logger.ErrorContext(ctx, "list acks before a push", "alert", alert.ID, "error", err)
		return
	}
	for _, ack := range acks {
		if ack.Delivered != 0 && held.foreground[ack.Device] {
			in.resolve(ctx, held, false)
			return
		}
	}
}

// resolve ends held's wait: it pushes the alert when send is set, and then calls each raise that waited on it. A hold
// that has ended already, or that Close dropped, is left as it is.
func (in *Inbox) resolve(ctx context.Context, held *hold, send bool) {
	if !in.detach(held) {
		return
	}
	if send {
		in.pushAlert(ctx, held.alert)
	}
	settle(held)
}

// detach takes held off the holds and stops its timer. It reports whether held was still held.
func (in *Inbox) detach(held *hold) bool {
	in.mu.Lock()
	defer in.mu.Unlock()
	if in.holds[held.alert.ID] != held {
		return false
	}
	delete(in.holds, held.alert.ID)
	if held.stop != nil {
		held.stop()
	}
	return true
}

// settle calls each raise that waited on held. It runs once a hold has been detached, so no raise joins it after.
func settle(held *hold) {
	for _, settled := range held.settled {
		settled()
	}
}

// delivered records that device received the alert with id. When device is one the alert's push waits for in the
// foreground, its ack drops the push, and the raise that waited on it is settled. Any other device's ack changes
// nothing.
func (in *Inbox) delivered(id, device string) {
	in.mu.Lock()
	held, ok := in.holds[id]
	in.mu.Unlock()
	if !ok || !held.foreground[device] {
		return
	}
	if in.detach(held) {
		settle(held)
	}
}

// resume retries each push that no endpoint has accepted yet, whose alert is open and whose subscription is still
// listed. Each notification is rebuilt from the stored alert.
func (in *Inbox) resume(ctx context.Context) error {
	ctx = context.WithoutCancel(ctx)
	rows, err := in.cfg.Store.UnacceptedAlertPushes(ctx)
	if err != nil {
		return fmt.Errorf("alertinbox: list unaccepted alert pushes: %w", err)
	}
	if len(rows) == 0 {
		return nil
	}
	subs, err := in.cfg.Relay.Subscriptions()
	if err != nil {
		return fmt.Errorf("alertinbox: list push subscriptions: %s", push.RedactEndpoints(err))
	}
	for _, row := range rows {
		sub, listed := subscriptionOf(subs, row.Endpoint)
		if !listed {
			continue
		}
		alert, readErr := in.cfg.Store.Alert(ctx, row.Alert)
		if readErr != nil {
			return fmt.Errorf("alertinbox: read alert %s: %w", row.Alert, readErr)
		}
		if alert.Cleared != 0 {
			continue
		}
		note := in.stamp(
			alertNotification(alert.State, alert.Title, alert.Body, alert.Block, alert.BlockRef),
			alert.ID, alert.Quiet, alert.Key, row.Published,
		)
		in.startLoop(ctx, pushKey{alert: row.Alert, device: row.Device, endpoint: row.Endpoint}, sub, note)
	}
	return nil
}

// listenRegistry listens for the registry's changes until the stop it returns is called. A device whose stream ends, or
// that leaves the foreground, stops holding the pushes that wait for it.
func (in *Inbox) listenRegistry(ctx context.Context) (stop func()) {
	ctx = context.WithoutCancel(ctx)
	return in.cfg.Registry.Listen(func(e clientinbox.RegistryEvent) {
		if e.StreamEnded || (e.ForegroundChanged && !e.Foreground) {
			in.leftForeground(ctx, e.Device)
		}
	})
}

// leftForeground takes device off each hold that waits for it. A hold that waits for no other device is resolved with
// its push.
func (in *Inbox) leftForeground(ctx context.Context, device string) {
	in.mu.Lock()
	var ready []*hold
	for _, held := range in.holds {
		if !held.waiting[device] {
			continue
		}
		delete(held.waiting, device)
		if len(held.waiting) == 0 {
			ready = append(ready, held)
		}
	}
	in.mu.Unlock()
	for _, held := range ready {
		in.resolve(ctx, held, true)
	}
}

// pushedOrCleared reports whether the alert with id is settled for its push: it has a push already, or it is cleared.
func (in *Inbox) pushedOrCleared(ctx context.Context, id string) (bool, error) {
	row, err := in.cfg.Store.Alert(ctx, id)
	if err != nil {
		return false, fmt.Errorf("alertinbox: read alert %s: %w", id, err)
	}
	if row.Cleared != 0 {
		return true, nil
	}
	pushes, err := in.cfg.Store.AlertPushes(ctx, id)
	if err != nil {
		return false, fmt.Errorf("alertinbox: list pushes of alert %s: %w", id, err)
	}
	return len(pushes) > 0, nil
}

// foregroundDevices returns the devices, of every known user, that the registry reports in the foreground. A device
// whose foreground cannot be read is logged and taken as out of the foreground, and when the devices cannot be listed,
// none is in the foreground.
func (in *Inbox) foregroundDevices(ctx context.Context) []string {
	devices, err := in.devices(ctx)
	if err != nil {
		in.cfg.Logger.ErrorContext(ctx, "list devices before a push", "error", err)
		return nil
	}
	var foreground []string
	for _, device := range devices {
		on, readErr := in.cfg.Registry.Foreground(ctx, device.GetId())
		if readErr != nil {
			in.cfg.Logger.ErrorContext(ctx, "read a device's foreground", "device", device.GetId(), "error", readErr)
			continue
		}
		if on {
			foreground = append(foreground, device.GetId())
		}
	}
	return foreground
}

// pushAlert pushes alert to each subscription the relay lists. Each push is recorded before it is published, and a push
// already recorded for a subscription is skipped. An alert that is already pushed or cleared pushes nothing.
func (in *Inbox) pushAlert(ctx context.Context, alert Alert) {
	done, err := in.pushedOrCleared(ctx, alert.ID)
	if err != nil {
		in.cfg.Logger.ErrorContext(ctx, "read alert before its push", "alert", alert.ID, "error", err)
		return
	}
	if done {
		return
	}
	subs, err := in.cfg.Relay.Subscriptions()
	if err != nil {
		in.cfg.Logger.ErrorContext(
			ctx, "list push subscriptions", "alert", alert.ID, "error", push.RedactEndpoints(err),
		)
		return
	}
	if len(subs) == 0 {
		return
	}
	note, err := in.noteOf(ctx, alert)
	if err != nil {
		in.cfg.Logger.ErrorContext(ctx, "build alert push", "alert", alert.ID, "error", err)
		return
	}
	deviceOf := in.deviceByEndpoint(ctx)
	now := in.cfg.Now().Unix()
	key := store.NoticeHistoryKey(alert.Key)
	for _, sub := range subs {
		device := deviceOf[sub.Endpoint]
		recorded, recErr := in.cfg.Store.RecordAlertPush(ctx, store.AlertPushRow{
			Alert: alert.ID, Device: device, Endpoint: sub.Endpoint, Published: now,
		})
		if recErr != nil {
			in.cfg.Logger.ErrorContext(ctx, "record alert push", "alert", alert.ID, "error", recErr)
			continue
		}
		if !recorded {
			continue
		}
		in.startLoop(ctx, pushKey{alert: alert.ID, device: device, endpoint: sub.Endpoint}, sub,
			in.stamp(note, alert.ID, alert.Quiet, key, now))
	}
}

// noteOf returns the notification of alert: what alert.Push builds, or else the notification the alert's own fields
// make.
func (in *Inbox) noteOf(ctx context.Context, alert Alert) (push.Notification, error) {
	if alert.Push == nil {
		return alertNotification(alert.State, alert.Title, alert.Body, alert.Block, alert.BlockRef), nil
	}
	note, err := alert.Push(ctx)
	if err != nil {
		return push.Notification{}, fmt.Errorf("alertinbox: build push of alert %s: %w", alert.ID, err)
	}
	return note, nil
}

// alertNotification returns the notification an alert's fields make: its state, its title as the project, its body as
// the summary, and its block.
func alertNotification(state, title, body, block, blockRef string) push.Notification {
	return push.Notification{
		State: protocol.State(state), Project: title, Summary: body, Block: block, BlockRef: blockRef,
	}
}

// stamp sets what every push of an alert carries: its id, whether it is silent, its time, and the host and key fields
// that notice.Notices sets.
func (in *Inbox) stamp(
	note push.Notification,
	id string,
	quiet bool,
	key store.NoticeHistoryKey,
	at int64,
) push.Notification {
	note.ID = id
	note.Silent = note.Silent || quiet
	note.Time = at
	note.Host = in.pushHost(key)
	note.Pane = key.Pane
	note.Session = key.Session
	note.Epic = key.Epic
	note.Alert = key.Alert
	note.Design = key.Design
	note.DesignEpic = key.DesignEpic
	note.DesignContract = key.DesignContract
	note.DesignQuestion = key.DesignQuestion
	note.DesignStep = key.DesignStep
	return note
}

// deviceByEndpoint returns the id of each known device, by its push endpoint. A device with no endpoint has none.
func (in *Inbox) deviceByEndpoint(ctx context.Context) map[string]string {
	deviceOf := map[string]string{}
	devices, err := in.devices(ctx)
	if err != nil {
		in.cfg.Logger.ErrorContext(ctx, "list devices of a push", "error", err)
		return deviceOf
	}
	for _, device := range devices {
		if device.GetPush() != "" {
			deviceOf[device.GetPush()] = device.GetId()
		}
	}
	return deviceOf
}

// startLoop starts the publish of note to sub for the push key names, unless a loop for it already runs. The loop
// publishes at once, and again after each refusal, until the relay accepts it.
func (in *Inbox) startLoop(ctx context.Context, key pushKey, sub push.Subscription, note push.Notification) {
	in.mu.Lock()
	defer in.mu.Unlock()
	if _, running := in.loops[key]; running || in.closed {
		return
	}
	in.loops[key] = nil
	in.inflight++
	go func() {
		defer in.done()
		in.attempt(ctx, key, sub, note, RetryFirst)
	}()
}

// attempt makes one try of key's push. It publishes note to sub, and records the acceptance. When the relay refuses the
// publish, the next try is armed after wait. A try that finds the loop ended stops it.
func (in *Inbox) attempt(
	ctx context.Context,
	key pushKey,
	sub push.Subscription,
	note push.Notification,
	wait time.Duration,
) {
	if in.ended(ctx, key, sub) {
		in.finish(key)
		return
	}
	if err := in.cfg.Relay.PublishTo(ctx, sub, note); err != nil {
		in.cfg.Logger.ErrorContext(ctx, "publish alert push", "alert", key.alert, "error", push.RedactEndpoints(err))
		in.later(key, wait, func() { in.attempt(ctx, key, sub, note, nextWait(wait)) })
		return
	}
	in.accept(ctx, key, RetryFirst)
}

// accept records that the relay accepted key's push, so it is never published again. A record the store refuses is
// tried again after wait, and the publish is not repeated.
func (in *Inbox) accept(ctx context.Context, key pushKey, wait time.Duration) {
	if err := in.cfg.Store.AcceptAlertPush(ctx, key.alert, key.device, key.endpoint, in.cfg.Now().Unix()); err != nil {
		in.cfg.Logger.ErrorContext(ctx, "record accepted alert push", "alert", key.alert, "error", err)
		in.later(key, wait, func() { in.accept(ctx, key, nextWait(wait)) })
		return
	}
	in.finish(key)
}

// ended reports whether key's loop ends before its next try: the inbox is closed, the alert is cleared, or sub is no
// longer listed. A read that fails is logged, and the loop goes on.
func (in *Inbox) ended(ctx context.Context, key pushKey, sub push.Subscription) bool {
	in.mu.Lock()
	closed := in.closed
	in.mu.Unlock()
	if closed {
		return true
	}
	row, err := in.cfg.Store.Alert(ctx, key.alert)
	if err != nil {
		in.cfg.Logger.ErrorContext(ctx, "read alert of a push", "alert", key.alert, "error", err)
	} else if row.Cleared != 0 {
		return true
	}
	subs, err := in.cfg.Relay.Subscriptions()
	if err != nil {
		in.cfg.Logger.ErrorContext(
			ctx, "list push subscriptions", "alert", key.alert, "error", push.RedactEndpoints(err),
		)
		return false
	}
	_, listed := subscriptionOf(subs, sub.Endpoint)
	return !listed
}

// later arms run as key's next step, after wait. run is counted as an attempt in flight. A loop that Close has ended
// arms nothing.
func (in *Inbox) later(key pushKey, wait time.Duration, run func()) {
	in.mu.Lock()
	defer in.mu.Unlock()
	if in.closed {
		delete(in.loops, key)
		return
	}
	in.loops[key] = in.cfg.After(wait, func() {
		in.mu.Lock()
		in.loops[key] = nil
		in.inflight++
		in.mu.Unlock()
		defer in.done()
		run()
	})
}

// finish ends key's loop, so a later raise of its alert starts one again only if a push is still owed.
func (in *Inbox) finish(key pushKey) {
	in.mu.Lock()
	defer in.mu.Unlock()
	delete(in.loops, key)
}

// done ends an attempt in flight, and wakes Wait when none is left.
func (in *Inbox) done() {
	in.mu.Lock()
	defer in.mu.Unlock()
	in.inflight--
	if in.inflight == 0 {
		in.idle.Broadcast()
	}
}

// nextWait is the wait after wait: it doubles, up to RetryMax.
func nextWait(wait time.Duration) time.Duration {
	return min(wait+wait, RetryMax)
}

// subscriptionOf returns the subscription of subs whose endpoint is endpoint, and whether there is one.
func subscriptionOf(subs []push.Subscription, endpoint string) (push.Subscription, bool) {
	for _, sub := range subs {
		if sub.Endpoint == endpoint {
			return sub, true
		}
	}
	return push.Subscription{}, false
}

// toSet returns the set of the devices.
func toSet(devices []string) map[string]bool {
	set := make(map[string]bool, len(devices))
	for _, device := range devices {
		set[device] = true
	}
	return set
}
