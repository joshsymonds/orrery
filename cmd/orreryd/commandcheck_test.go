package main

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
)

func TestWriterCheckWithdrawal(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var p productionStages
		first, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan struct{})
		var starts int
		drive := func(ctx context.Context) error {
			starts++
			select {
			case <-done:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		early, returned := make(chan error, 1), make(chan error, 1)
		go func() { early <- p.driveWriter(first, "same", drive) }()
		synctest.Wait()
		go func() { returned <- p.driveWriter(t.Context(), "same", drive) }()
		synctest.Wait()
		cancel()
		synctest.Wait()
		if err := <-early; !errors.Is(err, context.Canceled) {
			t.Fatal("early request", err)
		}
		close(done)
		if err := <-returned; err != nil || starts != 1 {
			t.Fatalf("withdrawing the first subscriber affected return: %v, %d launches", err, starts)
		}
	})
}

func TestWriterCheckLastWithdrawal(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var p productionStages
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		result := make(chan error, 1)
		stopped := make(chan struct{})
		go func() {
			result <- p.driveWriter(ctx, "one", func(shared context.Context) error {
				<-shared.Done()
				close(stopped)
				return shared.Err()
			})
		}()
		synctest.Wait()
		cancel()
		if err := <-result; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		select {
		case <-stopped:
		default:
			t.Fatal("abandoned driver")
		}
	})
}
