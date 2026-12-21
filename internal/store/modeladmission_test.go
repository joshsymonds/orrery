package store

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

// A post-commit listener can check admission synchronously. It must
// observe the durable pause without waiting for its own callback.
func TestPauseAdmissionWake(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(claimEpic))
	seen := false
	stop := s.ListenEpicsChanged(func([]string) {
		seen = true
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			result := make(chan error, 1)
			go func() {
				release, err := s.AdmitModel(ctx, claimEpic, NewModelWork)
				if release != nil {
					release()
				}
				result <- err
			}()
			synctest.Wait()
			cancel()
			if err := <-result; !errors.Is(err, ErrChangePaused) {
				t.Errorf("synchronous listener got %v, want paused", err)
			}
		})
	})
	defer stop()
	if err := s.PauseEpic(t.Context(), claimEpic, Maker{By: MakerOwner}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if !seen {
		t.Fatal("pause never notified the listener")
	}
}
