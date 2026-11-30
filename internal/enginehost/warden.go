package enginehost

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/store"
)

// WardenChoice is what the warden decides to do with a wake.
type WardenChoice string

// The choices a warden step makes. WardenReorder moves the host's waiting requests into a new order. WardenCancel cancels
// a capture. WardenAsk sends a question to the gatherers of an epic. WardenWait does nothing and checks again later.
// WardenTell tells the owner of the host what the warden has seen.
const (
	WardenReorder WardenChoice = "reorder"
	WardenCancel  WardenChoice = "cancel"
	WardenAsk     WardenChoice = "ask"
	WardenWait    WardenChoice = "wait"
	WardenTell    WardenChoice = "tell"
)

// WardenReturn is what a warden step returns. Choice names the decision, and the fields after it carry the arguments of
// that choice: Requests for WardenReorder, Capture for WardenCancel, Epic, Briefs and Ask for WardenAsk, and Words for
// WardenTell. Reason says why the step decided as it did. NextCheckSeconds asks for a check of the host after that many
// seconds.
type WardenReturn struct {
	Choice           WardenChoice `json:"choice"`
	Requests         []string     `json:"requests"`
	Capture          string       `json:"capture"`
	Epic             string       `json:"epic"`
	Briefs           []string     `json:"briefs"`
	Ask              string       `json:"ask"`
	Words            string       `json:"words"`
	Reason           string       `json:"reason"`
	NextCheckSeconds int64        `json:"nextCheckSeconds"`
}

// WardenBroker is the part of the grant broker the warden reads and acts on: a host's board, the queue order of its
// waiting requests, and a check of the host after a delay. *grants.Broker satisfies it.
type WardenBroker interface {
	Board(host string) grants.Board
	Reorder(host string, requests []string) error
	WardenCheck(host string, after time.Duration)
}

// WardenCaptures is the part of the capture runner the warden cancels captures with. *Captures satisfies it.
type WardenCaptures interface {
	Cancel(ctx context.Context, capture, reason string) error
}

// WardenGatherers is the part of the gatherers the warden asks questions with. *Gatherers satisfies it.
type WardenGatherers interface {
	Ask(ctx context.Context, epic string, briefs []string, text string) error
}

// WardenOwner is how the warden tells the owner of a host what it has seen, with the board it read.
type WardenOwner interface {
	Tell(ctx context.Context, host, words, board string)
}

// WardenStore is the part of the store the warden reads epics and their open steps from.
type WardenStore interface {
	Epic(ctx context.Context, id string) (store.EpicRow, error)
	EpicHost(ctx context.Context, epic string) (string, error)
	OpenSteps(ctx context.Context) ([]store.StepRow, error)
}

// WardenConfig is what a Warden runs with. Broker, Captures, Gatherers, Owner, Steps and Store are the parts it acts on
// and reads from. HostLoad reads the load of a host, and Getenv reads an environment variable. Now stamps the wakes, and
// Logger receives the warden's messages.
type WardenConfig struct {
	Broker    WardenBroker
	Captures  WardenCaptures
	Gatherers WardenGatherers
	Owner     WardenOwner
	Steps     EvidenceSteps
	Store     WardenStore
	HostLoad  func(ctx context.Context, host string) (node.Load, error)
	Getenv    func(string) string
	Now       func() time.Time
	Logger    *slog.Logger
}

// Warden is the short-lived model that reads a host's board when the broker wakes it, and carries out what it decides. Each
// wake runs as a new step: no session carries over from one wake to the next.
type Warden struct {
	cfg WardenConfig
}

// NewWarden returns a Warden for cfg.
func NewWarden(cfg WardenConfig) *Warden {
	return &Warden{cfg: cfg}
}

// Wake runs one step of the warden for wake: the step reads the board of wake's host, and the engine carries out what the
// step decides.
func (w *Warden) Wake(_ context.Context, _ grants.WardenWake) {}

// Resume starts again the steps that a previous orreryd left under way when it stopped.
func (w *Warden) Resume(_ context.Context) error {
	return errors.ErrUnsupported
}

// Close stops the warden, so that no wake starts a step after it.
func (w *Warden) Close() {}
