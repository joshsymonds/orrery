package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// KindService shares the conversation event log but has no holder to adopt,
// resume or age out. A service session is only created on first message.
const KindService = "service"

const serviceAssistant = "assistant"

// ServiceSay is stamped on admission after checking both peer and device.
// A pending ordinary send from before upgrade cannot impersonate a role turn.
const ServiceSay = "service_say"

// ConversationProject contains only session metadata for controller discovery.
type ConversationProject = sqlcgen.ConversationProjectsRow

// ConversationProjects includes idle and older projects. Include services for a targeted read that can join multiple service histories.
func (s *Store) ConversationProjects(ctx context.Context, id string, services bool) ([]ConversationProject, error) {
	rows, err := sqlcgen.New(s.read).
		ConversationProjects(ctx, sqlcgen.ConversationProjectsParams{SessionID: id, Services: services})
	if err != nil {
		return nil, fmt.Errorf("read conversation projects: %w", err)
	}
	return rows, nil
}

// HostConversationDirs lists ordinary and materialized service sessions on one node, grouped by directory.
func (s *Store) HostConversationDirs(ctx context.Context, host string) ([]sqlcgen.HostConversationDirsRow, error) {
	rows, err := sqlcgen.New(s.read).HostConversationDirs(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("read session directories: %w", err)
	}
	return rows, nil
}

// ServiceSources lists Design versions (including historical workspace mappings) and open lanes.
func (s *Store) ServiceSources(ctx context.Context) ([]sqlcgen.ServiceSourcesRow, error) {
	rows, err := sqlcgen.New(s.read).ServiceSources(ctx)
	if err != nil {
		return nil, fmt.Errorf("read shipping sources: %w", err)
	}
	return rows, nil
}

// ServiceTurn is the role's view of a trusted exchange, including its private
// references to the operational state it showed. A missing reply is resumable.
type ServiceTurn struct {
	ID         string `json:"-"`
	Owner      string `json:"owner"`
	Reply      string `json:"reply"`
	References string `json:"references,omitempty"`
}

// ServiceTurns reads the exchanges in commit order.
func (s *Store) ServiceTurns(ctx context.Context, id string) ([]ServiceTurn, error) {
	return s.serviceHistory(ctx, id, 0)
}

const exchangeAndPrompt = 3

// ServiceContext reads the preceding exchange and any interrupted prompt.
// Older turns remain available to conversation readers, but never participate
// in implicit target selection.
func (s *Store) ServiceContext(ctx context.Context, id string) ([]ServiceTurn, error) {
	return s.serviceHistory(ctx, id, exchangeAndPrompt)
}

func (s *Store) serviceHistory(ctx context.Context, id string, count int64) ([]ServiceTurn, error) {
	events, err := sqlcgen.New(s.read).
		ServiceHistory(ctx, sqlcgen.ServiceHistoryParams{SessionID: id, EventCount: count})
	if err != nil {
		return nil, fmt.Errorf("read service turns: %w", err)
	}
	if count != 0 && len(events) == exchangeAndPrompt && events[0].Kind == EventEngineBlock {
		events = events[1:]
	}
	turns := make([]ServiceTurn, 0)
	for _, e := range events {
		if e.Kind == EventEnginePrompt {
			var p enginePromptPayload
			if err = json.Unmarshal(
				[]byte(e.Payload),
				&p,
			); err != nil || !p.OwnerVerified || p.Sender != PromptSenderOwner ||
				p.PromptID == "" {
				return nil, errors.New("invalid service prompt")
			}
			turns = append(turns, ServiceTurn{ID: p.PromptID, Owner: p.Text})
			continue
		}
		var b engineBlockPayload
		if err = json.Unmarshal([]byte(e.Payload), &b); err != nil || len(turns) == 0 || b.Role != serviceAssistant {
			return nil, errors.New("invalid service reply")
		}
		t := &turns[len(turns)-1]
		t.Reply, t.References = b.Text, string(e.Refs)
	}
	return turns, nil
}

// ServiceReply commits the rendered text and private reference in the same
// transaction. The latter is a closed record, never part of reconciliation.
type ServiceReply struct{ ID, Message, Text, References string }

func (r ServiceReply) applyEngine(ctx context.Context, q *sqlcgen.Queries, now time.Time) error {
	if r.References != "" {
		n, err := q.InsertDelivery(
			ctx,
			sqlcgen.InsertDeliveryParams{ID: "thread/" + r.Message, Data: []byte(r.References), Closed: true},
		)
		if err != nil {
			return fmt.Errorf("store service references: %w", err)
		}
		if n != 1 {
			return ErrDeliveryConflict
		}
	}
	return (EngineBlock{ID: r.ID, Kind: "text", Role: serviceAssistant, MessageID: r.Message, Text: r.Text}).applyEngine(
		ctx,
		q,
		now,
	)
}

// ServiceSeen records a read without creating a row for an empty thread.
type ServiceSeen struct{ ID, Seen string }

func (r ServiceSeen) applyEngine(ctx context.Context, q *sqlcgen.Queries, now time.Time) error {
	err := (EngineSet{ID: r.ID, Changes: EngineChanges{Seen: &r.Seen}}).applyEngine(ctx, q, now)
	if errors.Is(err, ErrNoEngineSession) {
		return nil
	}
	return err
}

// PendingScheduleProjects includes idle checkouts without a conversation yet.
func (s *Store) PendingScheduleProjects(ctx context.Context) ([]sqlcgen.PendingScheduleProjectsRow, error) {
	rows, err := sqlcgen.New(s.read).PendingScheduleProjects(ctx)
	if err != nil {
		return nil, fmt.Errorf("read schedule projects: %w", err)
	}
	return rows, nil
}
