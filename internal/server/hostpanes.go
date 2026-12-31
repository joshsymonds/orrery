package server

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/joshsymonds/vada/internal/conversation"
	enginev1connect "github.com/joshsymonds/vada/internal/gen/vada/engine/v1/enginev1connect"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
	"github.com/joshsymonds/vada/internal/tmuxctl"
)

// SeenReporter reports the stored time and the optional Vada session checked by MarkSeen.
type SeenReporter func(pane string, seen int64, expectedSession string) error

// LiveSeenReporter confirms settlement of a guarded read with the controller.
type LiveSeenReporter func(*v1.LivePaneRead) error

// HostPanesConfig configures HostPanesHandler: the tmux client of this machine, the Vada name that each listed pane
// names as its host, the clock, the timer that its streams run on, the sends that mark each echo, and the reporters of
// each seen mark and read.
type HostPanesConfig struct {
	// Tmux runs tmux against this machine's own servers.
	Tmux *tmuxctl.Client
	// Host is the Vada name written into each listed Pane's host.
	Host string
	// Now is the clock the handler reads. Nil takes time.Now.
	Now func() time.Time
	// NewTimer arms the keepalive timers of the handler's streams, as Config.NewTimer does. Nil takes time.NewTimer.
	NewTimer func(time.Duration) (<-chan time.Time, func() bool)
	// ConversationKeepalive is the time without a message after which a WatchConversation stream sends a keepalive, as
	// Config.ConversationKeepalive is. Zero takes the default.
	ConversationKeepalive time.Duration
	// Changes is the change feed that wakes the handler's streams, as Config.Changes is. Nil wakes none, and a node in
	// production leaves it nil.
	Changes enginev1connect.ChangesClient
	// Sends reads the sends to pane between the unix seconds from and to, oldest first, for the echo marking of each
	// conversation. Nil marks no echo.
	Sends func(ctx context.Context, pane string, from, to int64) ([]conversation.Send, error)
	// Seen receives the pane and the seen time it holds after each MarkSeen succeeds, or is nil to report nothing.
	Seen SeenReporter
	// LiveSeen reports only the verified occupant and activity, never a later stored time.
	LiveSeen LiveSeenReporter
	// Read receives the pane and the read time after each Screen, Conversation or WatchConversation read, dated by Now,
	// or is nil to report nothing.
	Read ReadReporter
}

// HostPanesHandler returns the path and handler that serve vada.v1.Panes over one machine's own tmux and transcripts.
// Every call acts on this machine's panes. The controller has already routed each call here by its host, so the host a
// call names is not checked. The handler has no login guard and no store reader, and reports each seen mark and read to
// the reporters it is given, which is what an agent serves behind node.v1's admission. Its streams step on the change
// feed it is given, on their transcript's watch and on their keepalive.
func HostPanesHandler(cfg HostPanesConfig) (string, http.Handler) {
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	keepalive := cfg.ConversationKeepalive
	if keepalive == 0 {
		keepalive = defaultConversationKeepalive
	}
	local := newPanesServer(
		cfg.Host, cfg.Tmux, nil, conversation.NewNewest(), conversation.NewQueues(),
		&paneLocks{locks: make(map[string]*sync.Mutex)}, &paneLocks{locks: make(map[string]*sync.Mutex)},
		cfg.Seen, cfg.Read, cfg.Sends, now, newChangeHub(cfg.Changes, cfg.NewTimer), cfg.NewTimer,
		keepalive, defaultEventSendTimeout, nil,
	)
	local.liveSeen = cfg.LiveSeen
	return newPanesHandler(local)
}
