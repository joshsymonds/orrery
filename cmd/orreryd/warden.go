package main

import (
	"context"

	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/route"
)

// wardenAlert heads the alert a warden's tell is keyed by. The alert names the host whose queue the warden reads.
const wardenAlert = "queue warden on "

// wardenOwner is how a warden tells the owner of a host what it has seen: each tell is one notice through router.
type wardenOwner struct {
	router enginehost.Router
}

// Tell routes the notice of a tell about host, with the warden's words and the board it read (see wardenNotice).
func (o wardenOwner) Tell(ctx context.Context, host, words, board string) {
	o.router.Notify(ctx, wardenNotice(host, words, board))
}

// wardenNotice is the notice of a warden's tell about host. It is keyed as the alert "queue warden on <host>" and is
// firing, as registryNotice is. Its desk body and its push summary carry the warden's words, then the board it read. It
// offers no choice, and it is never watched or judged.
func wardenNotice(host, words, board string) route.Notice {
	title := wardenAlert + host
	text := words + "\n" + board
	return route.Notice{
		Key:   notice.Key{Alert: title},
		State: firing,
		Desk: func(context.Context) (deskstream.Notice, error) {
			return deskstream.Notice{Title: title, Body: text}, nil
		},
		Push: func(context.Context) (push.Notification, error) {
			return push.Notification{Project: title, State: protocol.State(firing), Summary: text}, nil
		},
	}
}
