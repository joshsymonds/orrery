package store

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

func TestWriterFIFO(t *testing.T) {
	t.Parallel()
	f := newSlowCallFixture(t)
	synctest.Test(t, func(t *testing.T) {
		s := f.store
		held, err := s.db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		before := s.db.Stats().WaitCount
		var order []int
		queue := func(ctx context.Context, id int) <-chan error {
			done := make(chan error, 1)
			go func() {
				done <- s.writeDB(ctx, func(sqlcgen.DBTX) error {
					order = append(order, id)
					return nil
				})
			}()
			synctest.Wait()
			return done
		}

		ctx, cancel := context.WithCancel(t.Context())
		first := queue(t.Context(), 1)
		middle := queue(ctx, 2)
		third := queue(t.Context(), 3)
		last := queue(t.Context(), 4)
		// Only the head may enter database/sql, which picks a random waiter.
		if n := s.db.Stats().WaitCount - before; n != 1 {
			t.Errorf("%d writers competing in the pool, want only the first", n)
		}
		f.clock.advance(150 * time.Millisecond)
		cancel()
		if err := <-middle; !errors.Is(err, context.Canceled) {
			t.Errorf("canceled writer returned %v", err)
		}
		f.wantSlowCall(t, "wait=150ms", "run=0s")
		if err := held.Close(); err != nil {
			t.Fatal(err)
		}
		for _, done := range []<-chan error{first, third, last} {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
		if !slices.Equal(order, []int{1, 3, 4}) {
			t.Errorf("writer order = %v, want [1 3 4]", order)
		}
	})
}

func TestWriterReleasedBeforeSessionHook(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	synctest.Test(t, func(t *testing.T) {
		wrote := false
		s.OnSessionEvents(func(int64, []string) {
			if err := s.writeDB(t.Context(), func(sqlcgen.DBTX) error {
				wrote = true
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
		if err := s.SyncPane(t.Context(), "server", Pane{ID: "s1"}, time.Now()); err != nil {
			t.Fatal(err)
		}
		if !wrote {
			t.Fatal("session hook did not write")
		}
	})
}
