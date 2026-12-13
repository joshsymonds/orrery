package codex_test

import (
	"context"
	"errors"
	"io"
	"testing"
	"testing/synctest"

	"github.com/joshsymonds/orrery/internal/engine/codex"
	"github.com/joshsymonds/orrery/internal/engine/session"
)

// A fleet follow can lose reach while its write waits for the holder's acknowledgement.
type blockedFollow struct {
	*process
	began, released chan struct{}
}

func (f *blockedFollow) Stdin() io.WriteCloser { return f }
func (f *blockedFollow) WriteWithID(string, []byte) (int, error) {
	close(f.began)
	<-f.released
	return 0, io.ErrClosedPipe
}
func (f *blockedFollow) Close() error {
	close(f.released)
	return f.process.Close()
}

func TestCancelDuringHandshakeWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, adopt := range []bool{false, true} {
			follow := &blockedFollow{process: held(t, ""), began: make(chan struct{}), released: make(chan struct{})}
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)
			go func() {
				if adopt {
					_, _, err := codex.Readopt(ctx, follow, config(), session.ReadoptOptions{})
					done <- err
				} else {
					_, err := codex.New(ctx, follow, config())
					done <- err
				}
			}()
			<-follow.began
			cancel()
			synctest.Wait()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) || follow.detached != adopt || follow.stopped == adopt {
					t.Errorf("readopt=%v: %v stopped=%v detached=%v", adopt, err, follow.stopped, follow.detached)
				}
			default:
				t.Errorf("readopt=%v: cancellation blocked behind holder write", adopt)
				// Release the failed implementation so the test itself never hangs.
				follow.released <- struct{}{}
				<-done
			}
		}
	})
}
