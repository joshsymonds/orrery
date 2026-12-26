package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/alertinbox"
	"github.com/joshsymonds/orrery/internal/delivery"
	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/store"
)

// incidentAlerts raises the alerts of Release incidents in the owner's inbox, and shows each new one on the open desks
// as the notice router does. The incident's own record repeats a raise that was cut short, so no notice row is kept.
type incidentAlerts struct {
	*alertinbox.Inbox

	store *store.Store
	desk  route.DeskSink
}

// wireAlerts gives the delivery controller the inbox its incidents are raised in. Without one it raises none.
func wireAlerts(controller *delivery.Controller, st *store.Store, opts options) {
	if opts.clientParts.inbox == nil {
		return
	}
	alerts := incidentAlerts{Inbox: opts.clientParts.inbox, store: st}
	if opts.fleet != nil && opts.fleet.Desk != nil {
		alerts.desk = opts.fleet.Desk
	}
	controller.Alerts = alerts
}

// Raise records a in the inbox. A desk is told once the inbox holds an alert that it did not hold before, and not of
// one the owner heard of already.
func (r incidentAlerts) Raise(ctx context.Context, a alertinbox.Alert, settled func()) error {
	_, err := r.store.Alert(ctx, a.ID)
	if err != nil && !errors.Is(err, store.ErrNoAlert) {
		return fmt.Errorf("read the alert of an incident: %w", err)
	}
	fresh := err != nil
	if err = r.Inbox.Raise(ctx, a, settled); err != nil {
		return fmt.Errorf("raise the alert of an incident: %w", err)
	}
	if fresh && !a.Told && r.desk != nil {
		r.desk.Post(deskstream.Notice{State: a.State, Title: a.Title, Body: a.Body, Quiet: a.Quiet})
	}
	return nil
}
