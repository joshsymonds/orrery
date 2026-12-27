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

	"github.com/joshsymonds/orrery/internal/clientsend"
	public "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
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
	gate := c.gate("thread/" + id)
	gate.Lock()
	defer gate.Unlock()
	d, err := c.directory(ctx)
	if err != nil {
		return refuse(connect.CodeUnavailable, "cannot resolve service conversation")
	}
	project := d.projects[id]
	if project == nil && id != schedulerID() {
		return invalid("unknown service conversation; refresh your inbox")
	}
	turns, err := c.db.ServiceTurns(ctx, id)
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
	return c.answerService(ctx, project, msg, say, turns)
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

func (c *Controller) answerService(
	ctx context.Context,
	project *projectView,
	msg store.ClientMessage,
	say *public.SayRequest,
	turns []store.ServiceTurn,
) error {
	id := say.Id
	history, err := json.Marshal(turns)
	if err != nil {
		return fmt.Errorf("encode service history: %w", err)
	}
	key := digestID(id, msg.Device, msg.ID)
	var reply, refs string
	switch {
	case id == schedulerID():
		reply, err = c.schedulerTurn(ctx, key, say.Text, string(history))
		c.notifyScheduler()
	case project.location.host != "":
		reply = "This checkout has no verified mapping to a delivery repository. Open the Shipper for the agreed repository to inspect or change its queue."
	default:
		reply, refs, err = c.shipperTurn(ctx, project.location.dir, key, say.Text, string(history))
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
		if p := d.projects[id]; p != nil {
			op.Dir = p.location.dir
			if p.location.host != "" {
				op.Host = p.location.host
			}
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
	return nil
}

// The model judges meaning. Delimited quotations and examples cannot be
// evidence of a direct instruction, even if the model treats them as one.
func quotedTurn(words string) bool {
	if strings.ContainsAny(words, "\"“”`‘«»") {
		return true
	}
	for line := range strings.Lines(words) {
		if strings.HasPrefix(strings.TrimSpace(line), ">") {
			return true
		}
	}
	for _, word := range strings.Fields(words) {
		if strings.HasPrefix(strings.TrimLeft(word, "([{"), "'") {
			return true
		}
	}
	return false
}
