package upkeep

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/store"
)

// SourceKind is the source kind of an upkeep notice. Its data is the upkeepNotice JSON that the pass stored with it.
const SourceKind = "upkeep"

// defaultTick is how often a NoticePass runs when its Config names no positive Tick.
const defaultTick = 5 * time.Second

// Store is what a NoticePass reads the untold upkeep notices through, and marks them told in. *store.Store satisfies
// it.
type Store interface {
	UpkeepNotices(ctx context.Context) ([]store.UpkeepNotice, error)
	MarkUpkeepNoticeTold(ctx context.Context, id int64, at time.Time) error
}

// Router routes notices to the owner. *route.Router satisfies it.
type Router interface {
	Notify(ctx context.Context, n route.Notice)
}

// Config configures a NoticePass. A Tick that is not positive means five seconds, and a nil Now means time.Now. A nil
// Logger discards.
type Config struct {
	Store  Store
	Router Router
	Tick   time.Duration
	Now    func() time.Time
	Logger *slog.Logger
}

// NoticePass routes each untold upkeep notice to the owner once, and then marks it told.
type NoticePass struct {
	store  Store
	router Router
	tick   time.Duration
	now    func() time.Time
	logger *slog.Logger
}

// upkeepNotice is an upkeep notice as it is stored: its kind, and what the desk shows of it. It is the Source data of
// the notice, which RestoreNotice rebuilds the notice from after a restart.
type upkeepNotice struct {
	Kind  string `json:"kind"`
	Title string `json:"title"`
	Body  string `json:"body"`
}

// NewNoticePass returns a NoticePass for cfg.
func NewNoticePass(cfg Config) *NoticePass {
	pass := &NoticePass{store: cfg.Store, router: cfg.Router, tick: cfg.Tick, now: cfg.Now, logger: cfg.Logger}
	if pass.tick <= 0 {
		pass.tick = defaultTick
	}
	if pass.now == nil {
		pass.now = time.Now
	}
	if pass.logger == nil {
		pass.logger = slog.New(slog.DiscardHandler)
	}
	return pass
}

// Run makes a pass at once, then one per tick, until ctx ends.
func (p *NoticePass) Run(ctx context.Context) {
	ticker := time.NewTicker(p.tick)
	defer ticker.Stop()
	for {
		p.Once(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Once makes one pass: it routes each untold upkeep notice, oldest first, and marks it told. A notice whose mark fails
// is logged, and the next pass routes it again.
func (p *NoticePass) Once(ctx context.Context) {
	notices, err := p.store.UpkeepNotices(ctx)
	if err != nil {
		p.logger.ErrorContext(ctx, "list upkeep notices", "err", err)
		return
	}
	for _, untold := range notices {
		p.raise(ctx, untold)
	}
}

// raise routes untold through the router under its key, with the text the notice says, and then marks it told. A
// notice that fails to marshal is logged and not routed, so the next pass tries it again.
func (p *NoticePass) raise(ctx context.Context, untold store.UpkeepNotice) {
	content := upkeepNotice{Kind: untold.Kind, Title: titleOf(untold), Body: untold.Text}
	data, err := json.Marshal(content)
	if err != nil {
		p.logger.ErrorContext(ctx, "marshal upkeep notice", "notice", untold.ID, "err", err)
		return
	}
	p.router.Notify(ctx, route.Notice{
		Key:    keyOf(untold.ID),
		State:  stateOf(content.Kind),
		Source: route.Source{Kind: SourceKind, Data: data},
		Desk:   deskOf(content),
		Push:   pushOf(content),
	})
	if err = p.store.MarkUpkeepNoticeTold(ctx, untold.ID, p.now()); err != nil {
		p.logger.ErrorContext(ctx, "mark upkeep notice told", "notice", untold.ID, "err", err)
	}
}

// RestoreNotice rebuilds the upkeep notice a stored row holds, from its Source data. It is the route.Rebuild for
// SourceKind, and its desk notice is the one the pass routed with the same content.
func RestoreNotice(_ context.Context, data []byte, _ int64) (route.Notice, error) {
	var stored upkeepNotice
	if err := json.Unmarshal(data, &stored); err != nil {
		return route.Notice{}, fmt.Errorf("%s notice: %w", SourceKind, err)
	}
	return route.Notice{State: stateOf(stored.Kind), Desk: deskOf(stored), Push: pushOf(stored)}, nil
}

// keyOf is the key an upkeep notice routes under: the notice's id, named in the epic field. The router keeps a stored
// row's host, pane, session, epic and design fields, but not its alert or account, so an alert key would not survive a
// restart with the notice it names, and restored notices would collapse into one.
func keyOf(id int64) notice.Key {
	return notice.Key{Epic: fmt.Sprintf("upkeep-notice-%d", id)}
}

// titleOf is the title of an upkeep notice: what kind of notice it is, and the repository it is about.
func titleOf(untold store.UpkeepNotice) string {
	return titleOfKind(untold.Kind) + " · " + untold.Repository
}

// titleOfKind names the kind of an upkeep notice for its title.
func titleOfKind(kind string) string {
	switch kind {
	case store.UpkeepNoticeDraftFailed:
		return "Upkeep draft failed"
	case store.UpkeepNoticeSetAside:
		return "Failure set aside"
	case store.UpkeepNoticeEpicCreated:
		return "Upkeep epic made"
	default:
		return "Upkeep notice"
	}
}

// pushOf returns the push of content: its title and body, and its state, as an epic notice's push gives them.
func pushOf(content upkeepNotice) func(context.Context) (push.Notification, error) {
	return func(context.Context) (push.Notification, error) {
		return push.Notification{
			Project: content.Title, State: protocol.State(stateOf(content.Kind)), Summary: content.Body,
		}, nil
	}
}

// deskOf returns the desk notice of content, which is what the desk shows and the Router builds when it routes.
func deskOf(content upkeepNotice) func(context.Context) (deskstream.Notice, error) {
	return func(context.Context) (deskstream.Notice, error) {
		return deskstream.Notice{State: stateOf(content.Kind), Title: content.Title, Body: content.Body}, nil
	}
}

// stateOf is the state of an upkeep notice of kind: an epic that was made is working, and every other kind is waiting
// for the owner.
func stateOf(kind string) string {
	if kind == store.UpkeepNoticeEpicCreated {
		return string(protocol.StateWorking)
	}
	return string(protocol.StateWaiting)
}
