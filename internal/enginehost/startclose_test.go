package enginehost

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// silentHost is a host that stops answering during a launch. It closes asked when it is asked what it does not answer.
type silentHost struct {
	holderhost.Host
	launches bool
	asked    chan struct{}
}

// Launch never answers, unless the host launches: its session then never answers a prompt.
func (h silentHost) Launch(ctx context.Context, spec holderhost.Spec) (*session.Attached, error) {
	if !h.launches {
		close(h.asked)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	sess, err := h.Host.Launch(ctx, spec)
	if err != nil {
		return nil, err
	}
	sess.Driver = silentDriver{Driver: sess.Driver, asked: h.asked, left: make(chan struct{}), once: &sync.Once{}}
	return sess, nil
}

// silentDriver holds each prompt until the session is detached.
type silentDriver struct {
	session.Driver
	asked, left chan struct{}
	once        *sync.Once
}

func (d silentDriver) Prompt(string, string) error {
	close(d.asked)
	<-d.left
	return errors.New("detached before the host answered")
}

func (d silentDriver) Detach() error {
	d.once.Do(func() { close(d.left) })
	return d.Driver.Detach()
}

// orreryd stops while the host of a new conversation answers nothing. Close returns, nothing is reported failed, and the
// next orreryd gives the conversation its first prompt once.
func TestCloseDuringAStartLeavesItToTheNextOrreryd(t *testing.T) {
	t.Parallel()
	for name, launches := range map[string]bool{"before the launch is answered": false, "before the prompt is taken": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			scope, stateHost, stateCtl := fakeSystemdRunPath(t), holderRoot(t), t.TempDir()
			s, path := openStore(t)
			writer := NewWriter(WriterConfig{Applier: s})
			startRun(t, writer)
			fake := newControllerFake(t, scope, stateHost)
			local, asked := fake.Host, make(chan struct{})
			fake.Host = silentHost{Host: local, launches: launches, asked: asked}
			first := newControllerManager(t, s, writer, fake, scope, stateCtl)
			const id, prompt = "0123456789abcdef0123456789abcdef", "Compare the groups."
			dir := t.TempDir()
			if _, err := first.Start(t.Context(), StartRequest{ID: id, Dir: dir, Prompt: prompt}); err != nil {
				t.Fatalf("Start: %v", err)
			}
			<-asked
			// The host reads reachable again, as it does after a silence. That reconcile waits for the start.
			first.watchHostAdopting(t.Context(), placedHost{name: controllerHostName, host: fake}, nil)
			waittest.Until(t, nil, "the reconcile of the starting session", func() bool {
				first.mu.Lock()
				defer first.mu.Unlock()
				return first.processLocks[id].refs == 2
			})
			first.Close()
			row, err := s.EngineSession(t.Context(), id)
			if err != nil || row.State != string(protocol.StateWorking) || row.Reason != "" {
				t.Fatalf("after Close the conversation is %q, %q (%v), want working", row.State, row.Reason, err)
			}

			fake.Host = local
			second := newControllerManager(t, s, writer, fake, scope, stateCtl)
			if err = second.Reconcile(t.Context()); err != nil {
				t.Fatalf("Reconcile: %v", err)
			}
			waittest.Until(t, nil, "the first prompt's reply", func() bool {
				row, err = s.EngineSession(t.Context(), id)
				return err == nil && row.State == string(protocol.StateDone)
			})
			if n := stdinLinesWith(t, dir, prompt); n != 1 {
				t.Fatalf("the conversation read its first prompt %d times, want once (%s)", n, path)
			}
		})
	}
}
