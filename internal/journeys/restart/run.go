package restart

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"connectrpc.com/connect"
	"golang.org/x/sys/unix"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/inotify"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/device"
	"github.com/joshsymonds/orrery/internal/journeys/fixture"
)

// The session's launch, and how the actor reads it.
const (
	harness = "claude"
	model   = "fixture-claude"
	// deviceSeq is the device's sequence number of its one message.
	deviceSeq = 1
	// watchLimit asks a reset for every item of the short conversation.
	watchLimit = 100
	// The headless session states a watch settles or fails on.
	sessionDone        = "done"
	sessionFailed      = "failed"
	sessionInterrupted = "interrupted"
	// spoolEvents are the events of the session's holder directory the rotation wait reads.
	spoolEvents = unix.IN_DELETE | unix.IN_DELETE_SELF | unix.IN_MOVE_SELF | unix.IN_ONLYDIR
	// spoolGone are the events that end the wait without the first segment's deletion.
	spoolGone = unix.IN_DELETE_SELF | unix.IN_MOVE_SELF | unix.IN_IGNORED | unix.IN_Q_OVERFLOW
)

// Run plays the restart in w, a fresh world, through c, the registered device DeviceID, and records the actor's events
// on rec. It stops at the first call, stream, process step or wait that fails. Checks judges what was recorded.
func Run(ctx context.Context, w *fixture.World, c *device.Client, rec journeys.Recorder) error {
	const replayAttempt = 2
	a := &actor{w: w, c: c, rec: rec}
	for _, step := range []func(context.Context) error{
		a.start,
		a.settle(func(text string) bool { return strings.HasPrefix(text, ReplyOne) }),
		a.awaitRotation,
		a.stop(nameNode),
		a.stop(nameDaemon),
		a.relaunch(nameDaemon),
		a.send(1),
		a.relaunch(nameNode),
		a.awaitDelivered,
		a.send(replayAttempt),
		a.settle(func(text string) bool { return text == ReplyTwo }),
		a.readSnapshot,
	} {
		if err := step(ctx); err != nil {
			return err
		}
	}
	return nil
}

// actor is the device's side of the restart.
type actor struct {
	w   *fixture.World
	c   *device.Client
	rec journeys.Recorder
}

// emit records e as the actor's, with data as its JSON Data when data is not nil.
func (a *actor) emit(e journeys.Event, data any) (journeys.Event, error) {
	e.Source = actorSource
	if data != nil {
		raw, err := json.Marshal(data)
		if err != nil {
			return e, fmt.Errorf("restart: encode the %s event: %w", e.Name, err)
		}
		e.Data = raw
	}
	return a.rec.Emit(e), nil
}

// start starts SessionID through Control.Start.
func (a *actor) start(ctx context.Context) error {
	begin, err := a.emit(journeys.Event{Kind: journeys.Protocol, Name: nameStart, Phase: phaseStart}, nil)
	if err != nil {
		return err
	}
	res, err := a.c.Control.Start(ctx, connect.NewRequest(&orreryv1.StartRequest{
		Id: SessionID, Dir: a.w.Repo, Harness: harness, Model: model, Prompt: First,
	}))
	if err == nil && res.Msg.GetId() != SessionID {
		err = fmt.Errorf("the answer names session %q", res.Msg.GetId())
	}
	end := journeys.Event{Kind: journeys.Protocol, Name: nameStart, Phase: phaseEnd, Cause: begin.ID}
	if err != nil {
		end.Outcome = outcomeFailed
		err = fmt.Errorf("restart: start session %s: %w", SessionID, err)
	}
	_, emitErr := a.emit(end, nil)
	return errors.Join(err, emitErr)
}

// settle watches the conversation from 0 until it holds a reply that matches and the session's turn is done. A session
// that fails or is interrupted first fails the wait.
func (a *actor) settle(match func(string) bool) func(context.Context) error {
	return func(ctx context.Context) (err error) {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		stream, err := a.c.Sessions.WatchConversation(ctx, connect.NewRequest(
			&orreryv1.SessionsWatchConversationRequest{Id: SessionID, Limit: watchLimit}))
		if err != nil {
			return fmt.Errorf("restart: watch session %s: %w", SessionID, err)
		}
		defer func() { err = errors.Join(err, closed(stream.Close())) }()
		replied, state := false, ""
		for stream.Receive() {
			msg := stream.Msg()
			if msg.GetReset_() {
				replied = false
			}
			replied = replied || slices.ContainsFunc(msg.GetItems(),
				func(it *orreryv1.ConversationItem) bool { return it.GetKind() == kindReply && match(it.GetText()) })
			if s := msg.GetState(); s != nil {
				state = s.GetSession().GetState()
			}
			switch {
			case state == sessionFailed, state == sessionInterrupted:
				return fmt.Errorf("restart: session %s is %s before it settled", SessionID, state)
			case replied && state == sessionDone:
				return nil
			}
		}
		return fmt.Errorf("restart: the watch of %s ended before it settled: %w", SessionID, stream.Err())
	}
}

// awaitRotation waits until the session's holder has discarded its first spool segment, and records the segments it
// holds then. It watches the holder's directory before it lists it, so a discard is never missed.
func (a *actor) awaitRotation(ctx context.Context) (err error) {
	holders, err := holder.HoldersDir(worldEnv)
	if err != nil {
		return fmt.Errorf("restart: %w", err)
	}
	dir, err := holder.SessionDir(holders, SessionID)
	if err != nil {
		return fmt.Errorf("restart: %w", err)
	}
	watch, err := inotify.New()
	if err != nil {
		return fmt.Errorf("restart: %w", err)
	}
	defer func() { err = errors.Join(err, watch.Close()) }()
	if _, err = watch.Add(dir, spoolEvents); err != nil {
		return fmt.Errorf("restart: %w", err)
	}
	segments, err := segmentsIn(dir)
	if err != nil {
		return err
	}
	if slices.Contains(segments, firstSegment) {
		gone := make(chan error, 1)
		go func() { gone <- deleted(watch, firstSegment) }()
		select {
		case err = <-gone:
		case <-ctx.Done():
			err = fmt.Errorf("restart: wait for the holder to discard %s: %w", firstSegment, ctx.Err())
		}
		if err != nil {
			return err
		}
		if segments, err = segmentsIn(dir); err != nil {
			return err
		}
	}
	_, err = a.emit(journeys.Event{Kind: journeys.Barrier, Name: nameSpool, Phase: phaseEnd},
		spool{Segments: segments})
	return err
}

// stop stops the world's process name.
func (a *actor) stop(name string) func(context.Context) error {
	return func(ctx context.Context) error {
		if err := a.w.Stop(ctx, name); err != nil {
			return fmt.Errorf("restart: stop the %s: %w", name, err)
		}
		return nil
	}
}

// relaunch starts the world's stopped process name again.
func (a *actor) relaunch(name string) func(context.Context) error {
	return func(ctx context.Context) error {
		if err := a.w.Restart(ctx, name); err != nil {
			return fmt.Errorf("restart: restart the %s: %w", name, err)
		}
		return nil
	}
}

// send sends Second as message MessageID through Inbox.Send, the same request on every attempt.
func (a *actor) send(attempt int) func(context.Context) error {
	return func(ctx context.Context) error {
		msg := sent{ID: MessageID, DeviceSeq: deviceSeq, Session: SessionID, Text: Second, PromptID: MessageID}
		label := strconv.Itoa(attempt)
		begin, err := a.emit(journeys.Event{Kind: journeys.Protocol, Name: nameSend, Phase: phaseStart, Attempt: label},
			msg)
		if err != nil {
			return err
		}
		res, err := a.c.Inbox.Send(ctx, connect.NewRequest(&orreryv1.InboxSendRequest{Message: &orreryv1.ClientMessage{
			Id: msg.ID, DeviceSeq: msg.DeviceSeq,
			Body: &orreryv1.ClientMessage_Say{Say: &orreryv1.SayRequest{
				Id: msg.Session, Text: msg.Text, PromptId: msg.PromptID,
			}},
		}}))
		end := journeys.Event{Kind: journeys.Protocol, Name: nameSend, Phase: phaseEnd, Attempt: label, Cause: begin.ID}
		if err != nil {
			end.Outcome = outcomeFailed
			err = fmt.Errorf("restart: send %s, attempt %s: %w", MessageID, label, err)
		} else {
			msg.Receipt = receiptOf(res.Msg.GetReceipt())
		}
		_, emitErr := a.emit(end, msg)
		return errors.Join(err, emitErr)
	}
}

// awaitDelivered takes the inbox from its start and records each receipt of MessageID, until one is delivered. A
// failed receipt fails the wait.
func (a *actor) awaitDelivered(ctx context.Context) (err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := a.c.Inbox.Take(ctx, connect.NewRequest(&orreryv1.InboxTakeRequest{}))
	if err != nil {
		return fmt.Errorf("restart: take the inbox: %w", err)
	}
	defer func() { err = errors.Join(err, closed(stream.Close())) }()
	for stream.Receive() {
		got := stream.Msg().GetReceipt()
		if got.GetId() != MessageID {
			continue
		}
		r := receiptOf(got)
		if _, err = a.emit(journeys.Event{Kind: journeys.Protocol, Name: nameReceipt, Phase: phaseEnd}, r); err != nil {
			return err
		}
		switch {
		case isDelivered(r.State):
			return nil
		case isFailed(r.State):
			return fmt.Errorf("restart: message %s failed: %s %s", MessageID, got.GetCode(), got.GetReason())
		}
	}
	return fmt.Errorf("restart: the take ended before %s was delivered: %w", MessageID, stream.Err())
}

// readSnapshot records the first response of a fresh watch of SessionID after 0.
func (a *actor) readSnapshot(ctx context.Context) (err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := a.c.Sessions.WatchConversation(ctx, connect.NewRequest(
		&orreryv1.SessionsWatchConversationRequest{Id: SessionID, Limit: watchLimit}))
	if err != nil {
		return fmt.Errorf("restart: watch session %s: %w", SessionID, err)
	}
	defer func() { err = errors.Join(err, closed(stream.Close())) }()
	if !stream.Receive() {
		return fmt.Errorf("restart: the snapshot watch of %s ended before it answered: %w", SessionID, stream.Err())
	}
	var s snapshot
	for _, it := range stream.Msg().GetItems() {
		s.Items = append(s.Items, item{Kind: it.GetKind(), Text: it.GetText(), PromptID: it.GetPromptId()})
	}
	_, err = a.emit(journeys.Event{Kind: journeys.Protocol, Name: nameSnapshot, Phase: phaseEnd}, s)
	return err
}

// receiptOf is a MessageReceipt as the actor records it.
func receiptOf(r *orreryv1.MessageReceipt) *receipt {
	return &receipt{ID: r.GetId(), State: r.GetState().String(), Queued: r.GetQueued()}
}

// worldEnv is the environment the world's processes find their state by: the private HOME the fixture checked, and no
// XDG_STATE_HOME.
func worldEnv(key string) string {
	if key == "HOME" {
		return os.Getenv("HOME")
	}
	return ""
}

// segmentsIn lists the spool segments in the holder directory dir, in name order.
func segmentsIn(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("restart: list the holder spool: %w", err)
	}
	segments := []string{}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), segmentPrefix) {
			segments = append(segments, e.Name())
		}
	}
	return segments, nil
}

// deleted reads watch until name is deleted from the watched directory. The directory going away, or a lost event,
// fails it.
func deleted(watch *inotify.Inotify, name string) error {
	for {
		events, err := watch.Read()
		if err != nil {
			return fmt.Errorf("restart: watch the holder spool: %w", err)
		}
		for _, e := range events {
			switch {
			case e.Mask&unix.IN_DELETE != 0 && e.Name == name:
				return nil
			case e.Mask&spoolGone != 0:
				return fmt.Errorf(
					"restart: the holder spool ended its watch (mask %#x) before %s was discarded",
					e.Mask,
					name,
				)
			}
		}
	}
}

// closed wraps the error of closing a stream.
func closed(err error) error {
	if err != nil {
		return fmt.Errorf("restart: close stream: %w", err)
	}
	return nil
}
