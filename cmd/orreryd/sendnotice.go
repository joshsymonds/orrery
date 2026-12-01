package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/joshsymonds/orrery/internal/deskstream"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/route"
)

// observeUndelivered routes the notice of a send to host whose landing failed after its caller was answered queued: work
// is the send the host was given, and result is the failed Result it answered with. The notice goes through the
// router under its own alert key, so it neither replaces nor silences the pane's own notice.
func (r *relay) observeUndelivered(ctx context.Context, host string, work *fleetv1.Work, result *fleetv1.Result) {
	r.router.Notify(ctx, undeliveredNotice(host, work, result))
}

// undeliveredNotice is the notice of a queued send to host that did not land, with the failed result's detail as its
// reason. It is keyed as the alert "queued send <id> on <host>", where id is the send's inbox id, and is firing, as
// registryNotice is. Its desk title names the host and the pane, and its desk body and push summary carry the reason,
// then the text the send carried: a send_text's text, or a send_keys' keys, so nothing has to be typed again. It offers
// no choice, and it is never watched or judged.
func undeliveredNotice(host string, work *fleetv1.Work, result *fleetv1.Result) route.Notice {
	pane, text := sendContent(work)
	title := fmt.Sprintf("send to pane %s on %s did not land", pane, host)
	body := "reason: " + result.GetDetail()
	if text != "" {
		body += "\n" + text
	}
	return route.Notice{
		Key:   notice.Key{Alert: fmt.Sprintf("queued send %s on %s", work.GetId(), host)},
		State: firing,
		Desk: func(context.Context) (deskstream.Notice, error) {
			return deskstream.Notice{State: firing, Title: title, Body: body}, nil
		},
		Push: func(context.Context) (push.Notification, error) {
			return push.Notification{Project: title, State: protocol.State(firing), Summary: body}, nil
		},
	}
}

// sendContent returns the pane a send Work names, and the text it carries: a send_text's text, or a send_keys' keys
// joined by spaces. A mark_seen or a rename carries no text, so its text is empty.
func sendContent(work *fleetv1.Work) (pane, text string) {
	switch kind := work.GetKind().(type) {
	case *fleetv1.Work_SendText:
		return kind.SendText.GetPane(), kind.SendText.GetText()
	case *fleetv1.Work_SendKeys:
		return kind.SendKeys.GetPane(), strings.Join(kind.SendKeys.GetKeys(), " ")
	case *fleetv1.Work_MarkSeen:
		return kind.MarkSeen.GetPane(), ""
	case *fleetv1.Work_Rename:
		return kind.Rename.GetPane(), ""
	}
	return "", ""
}
