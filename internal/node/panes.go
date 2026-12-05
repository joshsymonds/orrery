package node

import (
	"context"
	"errors"
	"net/http"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/open"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// Load is the load of a host. LoadPercent is the one-minute load average over the online CPUs, times 100, and it is
// uncapped, so a host busier than its CPUs reads above 100. MemoryPercent is (MemTotal - MemAvailable) / MemTotal,
// times 100.
type Load struct {
	LoadPercent   float64 `json:"loadPercent"`
	MemoryPercent float64 `json:"memoryPercent"`
}

// PaneSnapshot is one pane of a host's tmux servers, as a controller lists it. Server is the tmux socket, as
// tmuxctl.Server.Column gives it. Pane is the tmux pane id, and ID is the pane's @orrery_id. Session and Window
// locate the pane in tmux, and Fields holds the ten options that orrery mirrors onto the pane.
type PaneSnapshot struct {
	Server  string       `json:"server"`
	Pane    string       `json:"pane"`
	ID      string       `json:"id"`
	Session string       `json:"session"`
	Window  int          `json:"window"`
	Fields  store.Fields `json:"fields"`
}

// PaneTransition is a change of one pane's state, with the facts of the update that caused it. From and To are the
// states either side of the change. Cwd, BaseURL, Transcript and LastMessage are the facts that update carried, and
// Failed and APIError say whether the turn ended in an API error and what it was. Viewed says whether a client of the
// pane's tmux server showed the pane with recent input when it went done, and ViewError says why that check failed,
// empty when it did not.
type PaneTransition struct {
	From        protocol.State `json:"from"`
	To          protocol.State `json:"to"`
	Cwd         string         `json:"cwd"`
	BaseURL     string         `json:"baseUrl"`
	Transcript  string         `json:"transcript"`
	LastMessage string         `json:"lastMessage"`
	Failed      bool           `json:"failed"`
	APIError    string         `json:"apiError"`
	Viewed      bool           `json:"viewed"`
	ViewError   string         `json:"viewError"`
}

// PaneEvent is one event of a host's pane watch. Full is set on a full listing, which Listing holds: every pane of
// the host's tmux servers. Otherwise Pane is one pane after a change, and Transition is set with it when that change
// moved the pane's state.
type PaneEvent struct {
	Full       bool            `json:"full,omitempty"`
	Listing    []PaneSnapshot  `json:"listing,omitempty"`
	Pane       *PaneSnapshot   `json:"pane,omitempty"`
	Transition *PaneTransition `json:"transition,omitempty"`
}

// DefaultBound is how long a host op waits for its host's answer when the op has no context of its own to wait within.
const DefaultBound = 15 * time.Second

// ErrQuestionNotOpen reports a pane decline whose pane does not ask the question it names, or whose guard refused it.
// Nothing is sent to the pane.
var ErrQuestionNotOpen = errors.New("question not open")

// ErrPaneInMode reports a pane decline of a pane in a tmux mode, such as copy mode, which would take the Escape in
// place of the pane. Nothing is sent to the pane.
var ErrPaneInMode = errors.New("pane is in a tmux mode")

// ErrRefused is the error of an op that an agent answered with a Code, so that the agent refused it. The Response's
// Message says why.
var ErrRefused = errors.New("node: agent refused the op")

// ErrNoServer reports a picker action on a host whose tmux has no server running. Nothing is opened.
var ErrNoServer = errors.New("no tmux server running")

// HostPanes is the panes of one host: the panes of this machine's own tmux servers. An AgentConfig names one, and the
// agent's decline-pane and open_pane ops answer with it.
type HostPanes interface {
	// Handler serves orrery.v1.Panes for this host's own panes.
	Handler() http.Handler
	// Watch sends a full listing of the host's panes first, then each change, until ctx ends or send fails. It returns the
	// error that ended the watch.
	Watch(ctx context.Context, send func(PaneEvent) error) error
	// DeclinePane declines the open question of pane on this host's own tmux by sending it a guarded Escape, when the
	// pane asks the question whose protocol.QuestionHash is questionHash. A refusal wraps ErrQuestionNotOpen or
	// ErrPaneInMode, and sends nothing.
	DeclinePane(ctx context.Context, pane, questionHash string) error
}

// PaneOpener is a HostPanes that can also carry out a picker action on the host's own tmux: the open_pane op of an agent
// answers with it. An agent whose HostPanes is not a PaneOpener fails each open_pane op.
type PaneOpener interface {
	// Open carries out the picker action req names on this host's own tmux, or, when req names no action, only looks up
	// the pane of the session it names. It answers with the session and pane reached, and with Acted set once the action
	// has run, even when err is not nil; the answer is never nil. A host whose tmux has no server running wraps ErrNoServer,
	// and opens nothing.
	Open(ctx context.Context, req *fleetv1.OpenPane) (*fleetv1.OpenAnswer, error)
}

// OpenKindOf returns the OpenKind that carries the picker action kind in an open_pane Work. A kind no OpenKind names is
// OpenKind unspecified.
func OpenKindOf(kind open.ActionKind) fleetv1.OpenKind {
	switch kind {
	case open.ActionJump:
		return fleetv1.OpenKind_OPEN_KIND_JUMP
	case open.ActionPane:
		return fleetv1.OpenKind_OPEN_KIND_PANE
	case open.ActionResume:
		return fleetv1.OpenKind_OPEN_KIND_RESUME
	case open.ActionContinue:
		return fleetv1.OpenKind_OPEN_KIND_CONTINUE
	case open.ActionFresh:
		return fleetv1.OpenKind_OPEN_KIND_FRESH
	default:
		return fleetv1.OpenKind_OPEN_KIND_UNSPECIFIED
	}
}

// ActionKindOf returns the picker action kind that kind names. OpenKind unspecified, and any kind no action names,
// is the empty kind, which open.ExecuteAction refuses.
func ActionKindOf(kind fleetv1.OpenKind) open.ActionKind {
	switch kind {
	case fleetv1.OpenKind_OPEN_KIND_JUMP:
		return open.ActionJump
	case fleetv1.OpenKind_OPEN_KIND_PANE:
		return open.ActionPane
	case fleetv1.OpenKind_OPEN_KIND_RESUME:
		return open.ActionResume
	case fleetv1.OpenKind_OPEN_KIND_CONTINUE:
		return open.ActionContinue
	case fleetv1.OpenKind_OPEN_KIND_FRESH:
		return open.ActionFresh
	default:
		return ""
	}
}
