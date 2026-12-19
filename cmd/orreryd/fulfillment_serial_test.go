package main

import (
	"context"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
)

type listedDeliveries struct{ collectionStore }

func (listedDeliveries) PendingFulfillments(context.Context, ...string) ([]string, error) {
	return []string{"first", "second"}, nil
}

// A normal controller must not fan out a boot scan into concurrent collections.
func TestCollectionWithoutDirectorDeskStaysSerial(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := newFulfillmentCollector(&productionStages{})
		c.store = listedDeliveries{}
		var mu sync.Mutex
		var starts []string
		resume := make(chan struct{})
		c.collectRound = func(_ context.Context, id string, _ *fulfillmentLane) error {
			mu.Lock()
			starts = append(starts, id)
			mu.Unlock()
			if id == "first" {
				<-resume
			}
			return nil
		}
		done := make(chan error, 1)
		go func() { done <- c.pass(t.Context(), nil) }()
		synctest.Wait()
		if !slices.Equal(starts, []string{"first"}) {
			t.Errorf("while the first collection waited, started %v", starts)
		}
		close(resume)
		if err := <-done; err != nil || !slices.Equal(starts, []string{"first", "second"}) {
			t.Fatalf("started %v, error %v", starts, err)
		}
	})
}
