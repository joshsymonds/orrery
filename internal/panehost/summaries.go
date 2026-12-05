package panehost

import (
	"context"
	"fmt"

	"github.com/joshsymonds/orrery/internal/daemon"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/summary"
	"github.com/joshsymonds/orrery/internal/tmuxctl"
)

// serverSummarizer is the summarizer of one tmux server, as the host calls it. Its methods are held as func values, so
// the observers, which hold a context, reach the summarizer through no static call that contextcheck would report: the
// summarizer's forget and wait create their own contexts.
type serverSummarizer struct {
	request func(ctx context.Context, req summary.Request) <-chan struct{}
	forget  func(pane string)
	wait    func()
}

// observe runs the observers of one state change of transition, on the tmux server the pane runs on. A session's end
// forgets the pane on its summarizer, and a working transition requests the pane's summary. A done transition is held
// by holdDone instead. The caller holds mu.
func (h *Host) observe(ctx context.Context, server tmuxctl.Server, transition daemon.Transition) {
	if transition.To == "" {
		h.forget(context.WithoutCancel(ctx), server, transition.PaneID)
	}
	if transition.To == protocol.StateWorking {
		h.summarize(ctx, server, transition)
	}
}

// summarize requests the summary of transition's pane from the summarizer of its server, and returns the channel that
// closes once the request settles. A working request is a periodic refresh. A done request is the Stop run, and carries
// the turn's last message. The request settles on the summarizer's own goroutine, so summarize does not wait for it. It
// returns nil when the summarizer cannot be made, which is logged. The caller holds mu.
func (h *Host) summarize(ctx context.Context, server tmuxctl.Server, transition daemon.Transition) <-chan struct{} {
	summarizer, err := h.summarizerFor(server)
	if err != nil {
		h.logger.ErrorContext(ctx, "create summarizer", "pane", transition.PaneID, "error", err)
		return nil
	}
	req := summary.Request{
		PaneID:         transition.PaneID,
		BaseURL:        transition.BaseURL,
		Dir:            h.paneDir(ctx, server, transition),
		TranscriptPath: transition.Transcript,
	}
	if transition.To == protocol.StateDone {
		req.Stop = true
		req.LastAssistantMessage = transition.LastMessage
	}
	return summarizer.request(ctx, req)
}

// heldKey names the pane of a held done: its server column and its tmux pane id.
type heldKey struct {
	server string
	pane   string
}

// heldDone is a done transition that waits for its turn's Stop summary to settle. Its event carries the transition, with
// the auto-seen reading the done took, and the pane's snapshot as the done left it.
type heldDone struct {
	server tmuxctl.Server
	event  node.PaneEvent
}

// holdDone holds the done transition of event's pane until the Stop summary that the transition requests settles, so
// the done notice reads the summary its transition's snapshot carries. The pane's snapshot goes out at once, with no
// transition. The held done goes out when the summary settles, or when the pane changes state before then: the change
// releases it ahead of its own event (see applyAndPublish). The caller holds mu.
func (h *Host) holdDone(
	ctx context.Context,
	server tmuxctl.Server,
	transition daemon.Transition,
	event node.PaneEvent,
) {
	settled := h.summarize(ctx, server, transition)
	if settled == nil {
		h.publish(event)
		return
	}
	h.publish(node.PaneEvent{Pane: event.Pane})
	key := heldKey{server: server.Column(), pane: transition.PaneID}
	held := &heldDone{server: server, event: event}
	h.held[key] = held
	flushCtx := context.WithoutCancel(ctx)
	go func() {
		<-settled
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.held[key] == held {
			h.publishHeld(flushCtx, key, held)
		}
	}()
}

// releaseHeld publishes the held done at key ahead of a change to its pane, with the snapshot the done left: the pane's
// state has moved on, so a snapshot read now would not be the done's. The caller holds mu.
func (h *Host) releaseHeld(key heldKey, held *heldDone) {
	delete(h.held, key)
	h.publish(held.event)
}

// publishHeld ends the hold of held and publishes its event, with the pane's snapshot as it reads now. A pane that is
// not listed keeps the snapshot the done left, so a held done is never dropped. The caller holds mu.
func (h *Host) publishHeld(ctx context.Context, key heldKey, held *heldDone) {
	delete(h.held, key)
	event := held.event
	if snapshot, ok := h.paneSnapshot(ctx, held.server, key.pane); ok {
		event.Pane = &snapshot
	}
	h.publish(event)
}

// publishAllHeld publishes every held done, as Run ends, so that none waits on a summary once the host has stopped.
func (h *Host) publishAllHeld(ctx context.Context) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for key, held := range h.held {
		h.publishHeld(ctx, key, held)
	}
}

// paneDir returns the directory of transition's pane: the cwd its update carried, or else the cwd the pane stores, which
// an update with no cwd leaves in place. It returns "" when neither is known, and logs a read that fails. The caller
// holds mu.
func (h *Host) paneDir(ctx context.Context, server tmuxctl.Server, transition daemon.Transition) string {
	if transition.Cwd != "" {
		return transition.Cwd
	}
	client, err := tmuxctl.New(server)
	if err != nil {
		h.logger.ErrorContext(ctx, "read pane directory", "pane", transition.PaneID, "error", err)
		return ""
	}
	dir, _, err := client.PaneOption(ctx, transition.PaneID, protocol.OptionCwd)
	if err != nil {
		h.logger.ErrorContext(ctx, "read pane directory", "pane", transition.PaneID, "error", err)
		return ""
	}

	return dir
}

// forget ends pane's session on the summarizer of its server, which unsets the pane's summary and label, and then
// publishes the pane's snapshot, so the controller stores them unset. The caller holds mu.
func (h *Host) forget(ctx context.Context, server tmuxctl.Server, pane string) {
	summarizer, err := h.summarizerFor(server)
	if err != nil {
		h.logger.ErrorContext(ctx, "create summarizer", "pane", pane, "error", err)
		return
	}
	summarizer.forget(pane)
	h.publishPane(ctx, server, pane)
}

// summarizerFor returns the summarizer of the tmux server, created on first use. Its runs write each pane's options on
// the server, and its OnWrite publishes the pane's snapshot once they are written. The caller holds mu.
func (h *Host) summarizerFor(server tmuxctl.Server) (*serverSummarizer, error) {
	if s, ok := h.summarizers[server.Column()]; ok {
		return s, nil
	}
	client, err := tmuxctl.New(server)
	if err != nil {
		return nil, fmt.Errorf("tmux server: %w", err)
	}
	summarizer, err := summary.New(summary.Config{
		Claude:  h.cfg.Claude,
		Models:  h.cfg.Models,
		Home:    h.cfg.Home,
		Tmux:    client,
		Now:     h.cfg.Now,
		Logger:  h.logger,
		OnWrite: func(ctx context.Context, pane string) { h.paneWritten(ctx, server, pane) },
	})
	if err != nil {
		return nil, fmt.Errorf("summarizer: %w", err)
	}
	s := &serverSummarizer{request: summarizer.Request, forget: summarizer.Forget, wait: summarizer.Wait}
	h.summarizers[server.Column()] = s
	return s, nil
}

// paneWritten publishes the snapshot of pane on server after a summary run has written the pane's options. The run's
// goroutine calls it, so it takes mu. While a done of the pane is held, the write is not published: the pane's run may
// be a working run, and the held done waits for its Stop summary, then publishes the snapshot as it reads then.
func (h *Host) paneWritten(ctx context.Context, server tmuxctl.Server, pane string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, held := h.held[heldKey{server: server.Column(), pane: pane}]; held {
		return
	}
	h.publishPane(ctx, server, pane)
}

// publishPane queues the snapshot of pane on server, as the server holds it now, for every watcher. A pane that is not
// listed queues nothing. The caller holds mu, so the snapshot falls in order with the events around it.
func (h *Host) publishPane(ctx context.Context, server tmuxctl.Server, pane string) {
	if snapshot, ok := h.paneSnapshot(ctx, server, pane); ok {
		h.publish(node.PaneEvent{Pane: &snapshot})
	}
}

// paneSnapshot returns the snapshot of pane on server as the server holds it now, and whether the server lists the pane.
func (h *Host) paneSnapshot(ctx context.Context, server tmuxctl.Server, pane string) (node.PaneSnapshot, bool) {
	for _, snapshot := range h.listServer(ctx, server) {
		if snapshot.Pane == pane {
			return snapshot, true
		}
	}
	return node.PaneSnapshot{}, false
}

// waitSummaries returns once every summary run has finished, so no run writes after Run returns. It takes no lock: a
// run's write takes mu to publish, and Run calls waitSummaries after its last apply, outside any hold of mu.
func (h *Host) waitSummaries() {
	for _, summarizer := range h.summarizers {
		summarizer.wait()
	}
}
