package delivery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/clientsend"
	public "github.com/joshsymonds/vada/internal/gen/vada/v1"
	"github.com/joshsymonds/vada/internal/protocol"
	"github.com/joshsymonds/vada/internal/store"
)

// ServiceSay runs only inside the per-target Inbox dispatcher. Check the exact
// durable send again on recovery. No session RPC, model input, login header or
// assistant prose can manufacture this turn.
func (c *Controller) ServiceSay(ctx context.Context, msg store.ClientMessage, client string) error {
	say, err := c.trustedSay(ctx, msg)
	if err != nil {
		return err
	}
	id := say.Id
	d, unlock, err := c.lockThread(ctx, id)
	if err != nil {
		return err
	}
	defer unlock()
	project := d.shipper(id)
	if project == nil && id != schedulerID() {
		return invalid("unknown service conversation; refresh your inbox")
	}
	turns, err := c.db.ServiceContext(ctx, id)
	if err != nil {
		return refuse(connect.CodeUnavailable, "cannot read service history")
	}
	prior := slices.IndexFunc(turns, func(t store.ServiceTurn) bool { return t.ID == msg.ID })
	if prior >= 0 {
		if turns[prior].Owner != say.Text {
			return denied("the message ID already names a different turn")
		}
		if turns[prior].Reply != "" {
			return nil
		}
		if prior != len(turns)-1 {
			return stale("the conversation has moved on")
		}
	}
	if msg.State != "sent" {
		return denied("send a new message from the owner device")
	}
	if prior >= 0 {
		turns = turns[:len(turns)-1]
	} else {
		if failure := c.finishFailedTurn(ctx, id, turns); failure != nil {
			return failure
		}
		if failure := c.beginService(ctx, d, id, msg.ID, say.Text, client); failure != nil {
			return failure
		}
	}
	return c.answerService(ctx, project, msg, say, turns, prior >= 0)
}

// Different receipt targets can now share a conversation. Acquire its gate
// and check the mapping again after waiting for an earlier turn.
func (c *Controller) lockThread(ctx context.Context, id string) (*threadDirectory, func(), error) {
	key := id
	for {
		gate := c.gate("thread/" + key)
		gate.Lock()
		d, err := c.projectDirectory(ctx, id, false)
		if err != nil {
			gate.Unlock()
			return nil, nil, refuse(connect.CodeUnavailable, "cannot resolve service conversation")
		}
		p := d.shipper(id)
		if p == nil || key == p.location.threadID() {
			return d, gate.Unlock, nil
		}
		gate.Unlock()
		key = p.location.threadID()
	}
}

// Pending receipts are recovered in sender order. A terminal failure (for
// example a lost reply commit) must neither replay an effect nor strand chat.
func (c *Controller) finishFailedTurn(ctx context.Context, id string, turns []store.ServiceTurn) error {
	if len(turns) == 0 {
		return nil
	}
	last := &turns[len(turns)-1]
	if last.Reply != "" {
		return nil
	}
	msg, err := c.db.ClientMessage(ctx, last.ID)
	if err != nil || msg.State != "failed" || msg.Kind != store.ServiceSay ||
		msg.Target != clientsend.SessionTarget(id) {
		return stale("an earlier turn still needs recovery")
	}
	last.Reply = "I couldn't confirm the previous result. Check current status before requesting another change."
	r := store.ServiceReply{ID: id, Message: digestID(id, msg.Device, msg.ID), Text: last.Reply}
	if err = c.db.ApplyEngine(ctx, []store.EngineOp{r}, c.now()); err != nil {
		return refuse(connect.CodeUnavailable, "could not record interrupted reply")
	}
	return nil
}

func (c *Controller) trustedSay(ctx context.Context, msg store.ClientMessage) (*public.SayRequest, error) {
	saved, err := c.db.ClientMessage(ctx, msg.ID)
	if err != nil || saved.Kind != store.ServiceSay || saved.Device != msg.Device || saved.Device == "" ||
		saved.State != msg.State || saved.Target != msg.Target || !bytes.Equal(saved.Body, msg.Body) {
		return nil, denied("use a registered owner device to message a service")
	}
	body := new(public.ClientMessage)
	if err = proto.Unmarshal(saved.Body, body); err != nil {
		return nil, invalid("unreadable service message")
	}
	say := body.GetSay()
	id := say.GetId()
	if !protocol.ServiceThread(id) || body.Id != saved.ID || saved.Target != clientsend.SessionTarget(id) ||
		strings.TrimSpace(say.GetText()) == "" {
		return nil, invalid("select a service conversation and send a message")
	}
	return say, nil
}

func observedServiceTurns(project *projectView, say *public.SayRequest, turns []store.ServiceTurn) []store.ServiceTurn {
	// References from the old address never authorize a queue operation.
	// A newer exchange at any joined address invalidates implicit context.
	if project != nil && project.latest.ID != say.Id {
		return nil
	}
	// The newest exchange is eligible only if this device saw its answer
	// before composing the message. Never rebind a delayed first delivery.
	if say.Id != schedulerID() && len(turns) > 0 && turns[len(turns)-1].ID != say.ObservedPromptId {
		return nil
	}
	return turns
}

func (c *Controller) answerService(
	ctx context.Context,
	project *projectView,
	msg store.ClientMessage,
	say *public.SayRequest,
	turns []store.ServiceTurn,
	recovering bool,
) error {
	id := say.Id
	history, err := json.Marshal(observedServiceTurns(project, say, turns))
	if err != nil {
		return fmt.Errorf("encode service history: %w", err)
	}
	key := digestID(id, msg.Device, msg.ID)
	if recovering && project != nil {
		// A prompt interrupted before its first snapshot (including on
		// older versions) can still read status or replay a saved decision.
		// If no snapshot exists, prevent a new edit against today's policy.
		if _, err = c.rememberBasis(ctx, key, repositoryBasis{}); err != nil {
			return err
		}
	}
	var reply, refs string
	switch {
	case id == schedulerID():
		reply, err = c.schedulerTurn(ctx, key, say.Text, string(history))
		c.notifyScheduler()
	case id != project.location.threadID():
		reply = "No change. This checkout was identified after you opened it. Reopen the project Shipper to ask about its current queue."
	default:
		reply, refs, err = c.repositoryTurn(ctx, project, key, say.Text, string(history))
	}
	if ctx.Err() != nil {
		return errors.Join(ctx.Err())
	}
	if err != nil || strings.TrimSpace(reply) == "" {
		c.log.WarnContext(ctx, "unconfirmed service reply", "thread", id, "error", err)
		reply = "I couldn't confirm an outcome. Check the current status before requesting another change."
		refs = ""
	}
	state := "done"
	err = c.db.ApplyEngine(ctx, []store.EngineOp{
		store.ServiceReply{ID: id, Message: key, Text: reply, References: refs},
		store.EngineSet{ID: id, Changes: store.EngineChanges{State: &state}},
	}, c.now())
	if err != nil {
		return refuse(connect.CodeUnavailable, "could not confirm the saved reply")
	}
	return nil
}

func (c *Controller) beginService(ctx context.Context, d *threadDirectory, id, message, text, client string) error {
	var ops []store.EngineOp
	working := "working"
	if _, exists := d.rows[id]; !exists {
		op := store.EngineAdd{ID: id, Kind: store.KindService, Host: c.host, State: working}
		loc := d.aliases[id]
		if p := d.projects[id]; p != nil {
			loc = p.location
		}
		op.Dir = loc.dir
		if loc.host != "" {
			op.Host = loc.host
		}
		ops = append(ops, op)
	} else {
		ops = append(ops, store.EngineSet{ID: id, Changes: store.EngineChanges{State: &working}})
	}
	ops = append(
		ops,
		store.EnginePrompt{
			ID:            id,
			OwnerVerified: true,
			Sender:        store.PromptSenderOwner,
			PromptID:      message,
			Text:          text,
			Client:        client,
		},
	)
	if err := c.db.ApplyEngine(ctx, ops, c.now()); err != nil {
		return refuse(connect.CodeUnavailable, "could not save service prompt")
	}
	// The first prompt at an alias creates a history that existing watches
	// of the canonical Shipper cannot yet be subscribed to.
	if _, exists := d.rows[id]; !exists && c.ThreadChanges != nil {
		if p := d.shipper(id); p != nil && p.location.threadID() != id {
			c.ThreadChanges(0, []string{p.location.threadID()})
		}
	}
	return nil
}
