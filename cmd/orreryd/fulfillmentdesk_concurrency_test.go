package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// Hold the store write for contract c before it returns the event a reader must finish.
type blockedDeskBell struct {
	deskBell
	once    sync.Once
	writing chan struct{}
	release chan struct{}
}

func (b *blockedDeskBell) FulfillmentAssessments(
	ctx context.Context, delivery *v1.DeliveryRecord, at time.Time,
) (string, error) {
	if delivery.GetContract() == "c" {
		b.once.Do(func() { close(b.writing) })
		<-b.release
	}
	return b.deskBell.FulfillmentAssessments(ctx, delivery, at)
}

func TestDeskBlockedWakeAllowsAnotherContractToReadAndAnswer(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	bell := &blockedDeskBell{writing: make(chan struct{}), release: make(chan struct{})}
	d := newFulfillmentDesk(bell, deskNow)
	defer d.collecting(deskDelivery("k.1")).end("k.1", collectionOutcome{})
	defer d.post(t.Context(), "other", "b", deskQuestion("apply-b"), acceptAnswer)()

	// The last read fails without returning its question and must wake the Director as it leaves.
	release, leaving, _ := presentRead(t, d, "director")
	defer d.post(t.Context(), "director", "c", deskQuestion("apply-c"), acceptAnswer)()
	failed := errors.New("delivery read failed")
	release <- failed
	<-bell.writing

	done := make(chan struct{})
	guard, stop := waittest.Guard(t)
	defer stop()
	go func() {
		select {
		case <-done:
		case <-guard:
			t.Error("another contract could not read and answer while the wake write was blocked")
		}
		close(bell.release)
	}()
	page, err := d.Outstanding(ctx, "other", "b", fixedCombination("b.1"))
	if err != nil || len(page.Assessments) != 1 {
		t.Errorf("other contract read: %+v, %v", page, err)
	} else if err = d.Answer(ctx, "other", "b", page.Assessments[0].Request.GetId(), nil); err != nil {
		t.Error(err)
	}
	close(done)
	if err = <-leaving; !errors.Is(err, failed) {
		t.Fatalf("leaving read: %v", err)
	}
}

func TestDeskReadAndSecondSummonWaitForOneWake(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		bell := &blockedDeskBell{writing: make(chan struct{}), release: make(chan struct{})}
		d := newFulfillmentDesk(bell, deskNow)
		defer d.collecting(deskDelivery("k.1")).end("k.1", collectionOutcome{})
		defer d.post(t.Context(), "director", "c", deskQuestion("apply-c"), acceptAnswer)()

		writes := make(chan error, 2)
		go func() { writes <- d.summon(ctx, "director", "c") }()
		<-bell.writing
		go func() { writes <- d.summon(ctx, "director", "c") }()
		read := make(chan error, 1)
		go func() {
			page, err := d.Outstanding(ctx, "director", "c", fixedCombination("k.1"))
			if err == nil && len(page.Assessments) != 1 {
				err = fmt.Errorf("got %d assessments, want one", len(page.Assessments))
			}
			read <- err
		}()
		synctest.Wait()
		if len(read) != 0 {
			t.Error("read returned before it could finish the wake")
		}
		close(bell.release)
		if err := errors.Join(<-writes, <-writes, <-read); err != nil {
			t.Fatal(err)
		}
		raised, marked := bell.seen()
		if !slices.Equal(raised, []string{"delivery:c:1"}) || !slices.Equal(marked, []string{"director delivery:c:1"}) {
			t.Fatalf("want one wake raised and finished, got %v and %v", raised, marked)
		}
	})
}
