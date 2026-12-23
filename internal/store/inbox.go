package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// WorkOwner names the epic_host_calls row that owns a Work's inbox item: the epic the row is for, and the row's seq.
// The zero value names no row, and the item is stored with no owner.
type WorkOwner struct {
	Epic string
	Seq  int64
}

// InboxItem is one item of a host's inbox. ID is the item's id, which the host names in its Result. Host is the host
// whose inbox holds it, Kind the kind of work, Owner the row that owns it, and Work the marshaled
// orrery.fleet.v1.Work. Follow is the id, in decimal, of the follow a write or cursor item belongs to, and is empty for
// any other item. Queued is when the item was queued. Taken and Settled are when the host took the item and when its Result
// arrived, zero when not yet; Result is the marshaled orrery.fleet.v1.Result, nil when the item is not settled.
type InboxItem struct {
	ID      int64
	Host    string
	Kind    fleetv1.WorkKind
	Owner   WorkOwner
	Work    []byte
	Follow  string
	Queued  time.Time
	Taken   time.Time
	Settled time.Time
	Result  []byte
}

// InboxStat summarizes a host's untaken inbox items: Untaken is how many there are, and FirstQueued when the oldest
// of them was queued.
type InboxStat struct {
	Untaken     int
	FirstQueued time.Time
}

// QueueWork adds work of kind, owned by owner, to the inbox of host, queued at now, and returns the id the new item
// takes. The item starts untaken and unsettled.
func (s *Store) QueueWork(
	ctx context.Context,
	host string,
	kind fleetv1.WorkKind,
	owner WorkOwner,
	work []byte,
	now time.Time,
) (int64, error) {
	var id int64
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		var insertErr error
		id, insertErr = queries.InsertInboxItem(ctx, insertInboxParams(host, kind, owner, work, now))
		if insertErr != nil {
			return fmt.Errorf("insert inbox item: %w", insertErr)
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("queue work for %s: %w", host, err)
	}
	return id, nil
}

// QueueWorkSettling adds work of kind, owned by owner, to the inbox of host, queued at now, and settles each item of
// supersedes in the same write, so the queued item and the settles land together or not at all. It returns the id of
// the new item. Each superseded item is settled with the bytes resultOf returns for it, given the new item's id and its
// own; an item host does not hold unsettled is left as it is, as SettleWork leaves it.
func (s *Store) QueueWorkSettling(
	ctx context.Context,
	host string,
	kind fleetv1.WorkKind,
	owner WorkOwner,
	work []byte,
	now time.Time,
	supersedes []int64,
	resultOf func(queued, superseded int64) ([]byte, error),
) (int64, error) {
	var id int64
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		var insertErr error
		id, insertErr = queries.InsertInboxItem(ctx, insertInboxParams(host, kind, owner, work, now))
		if insertErr != nil {
			return fmt.Errorf("insert inbox item: %w", insertErr)
		}
		for _, superseded := range supersedes {
			result, resultErr := resultOf(id, superseded)
			if resultErr != nil {
				return fmt.Errorf("result of superseded item %d: %w", superseded, resultErr)
			}
			if _, settleErr := settleInboxItem(ctx, queries, host, superseded, result, now); settleErr != nil {
				return fmt.Errorf("settle superseded item %d: %w", superseded, settleErr)
			}
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("queue work for %s superseding %v: %w", host, supersedes, err)
	}
	return id, nil
}

// ErrUnknownMessage reports a QueueMessageWork for a client message that no client_messages row holds. A refused queue
// writes nothing.
var ErrUnknownMessage = errors.New("unknown client message")

// MessageSend is the pane send that a send_text Work of a client message records: the pane it is sent to, its text, and
// the client that sent it.
type MessageSend struct {
	Pane, Text, Client string
}

// QueueMessageWork queues work of kind for host as the Work of the client message message, in one write. It adds the item
// to host's inbox, untaken and unsettled as QueueWork's item is, sets the message's work to the item's id, and, when send is
// not nil, records send as a pane send to host at now, with its message set to message. A message whose work is already set
// queues nothing: it returns the id that is set, with queued false, however often the message is sent. It returns an error
// that matches ErrUnknownMessage when no client message holds message, and one that matches ErrEmptyPaneSend when send, or
// host, names an empty pane, text or client. A refused queue writes nothing.
func (s *Store) QueueMessageWork(
	ctx context.Context,
	message, host string,
	kind fleetv1.WorkKind,
	work []byte,
	now time.Time,
	send *MessageSend,
) (int64, bool, error) {
	if err := checkMessageSend(host, send); err != nil {
		return 0, false, fmt.Errorf("send of message %s to %s: %w", message, host, err)
	}
	var id int64
	queued := false
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		row, getErr := queries.GetClientMessage(ctx, message)
		if errors.Is(getErr, sql.ErrNoRows) {
			return fmt.Errorf("message %s: %w", message, ErrUnknownMessage)
		}
		if getErr != nil {
			return fmt.Errorf("read message %s: %w", message, getErr)
		}
		set, isSet, workErr := setWorkOf(row)
		if workErr != nil {
			return fmt.Errorf("work of message %s: %w", message, workErr)
		}
		if isSet {
			id = set
			return nil
		}
		itemID, insertErr := queries.InsertInboxItem(ctx, insertInboxParams(host, kind, WorkOwner{}, work, now))
		if insertErr != nil {
			return fmt.Errorf("insert inbox item: %w", insertErr)
		}
		if setErr := queries.SetClientMessageWork(ctx, sqlcgen.SetClientMessageWorkParams{
			Work: itemID, ID: message,
		}); setErr != nil {
			return fmt.Errorf("set work of message %s: %w", message, setErr)
		}
		if send != nil {
			if sendErr := insertMessageSend(ctx, queries, message, host, send, now); sendErr != nil {
				return sendErr
			}
		}
		id, queued = itemID, true
		return nil
	})
	if err != nil {
		return 0, false, fmt.Errorf("queue work of message %s for %s: %w", message, host, err)
	}
	return id, queued, nil
}

// checkMessageSend returns an ErrEmptyPaneSend error when send is not nil and names an empty host, pane, text or client.
func checkMessageSend(host string, send *MessageSend) error {
	if send != nil && (host == "" || send.Pane == "" || send.Text == "" || send.Client == "") {
		return ErrEmptyPaneSend
	}
	return nil
}

// setWorkOf returns the inbox item that the client message row names as its work, and whether it names one.
func setWorkOf(row sqlcgen.ClientMessage) (int64, bool, error) {
	if row.Work == nil {
		return 0, false, nil
	}
	id, ok := row.Work.(int64)
	if !ok {
		return 0, false, fmt.Errorf("work holds %T, want int64", row.Work)
	}
	return id, true, nil
}

// insertMessageSend records send as a pane send to host at now, with its message set to message, in the write queries runs in.
func insertMessageSend(
	ctx context.Context,
	queries *sqlcgen.Queries,
	message, host string,
	send *MessageSend,
	now time.Time,
) error {
	if err := queries.InsertMessagePaneSend(ctx, sqlcgen.InsertMessagePaneSendParams{
		Host: host, Pane: send.Pane, Text: capText(send.Text, maxPaneSendText),
		Client: capText(send.Client, maxPaneSendClient), At: now.Unix(), Message: message,
	}); err != nil {
		return fmt.Errorf("record send of message %s to pane %s: %w", message, send.Pane, err)
	}
	return nil
}

// MessageOfWork returns the id of the client message whose work is the inbox item id, and whether a message's work is that
// item. It reads on the store's read connection.
func (s *Store) MessageOfWork(ctx context.Context, id int64) (string, bool, error) {
	message, err := sqlcgen.New(s.read).GetClientMessageOfWork(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read the message of work %d: %w", id, err)
	}
	return message, true, nil
}

// insertInboxParams returns the row of an inbox item of host, of kind and owned by owner, queued at now. The owner's
// columns are NULL when owner names no row.
func insertInboxParams(
	host string,
	kind fleetv1.WorkKind,
	owner WorkOwner,
	work []byte,
	now time.Time,
) sqlcgen.InsertInboxItemParams {
	params := sqlcgen.InsertInboxItemParams{Host: host, Kind: int64(kind), Work: work, Queued: now.Unix()}
	if owner.Epic != "" {
		params.OwnerEpic = owner.Epic
		params.OwnerSeq = owner.Seq
	}
	return params
}

// UnsettledWork returns the items of host's inbox that no Result has settled, in id order, taken or not.
func (s *Store) UnsettledWork(ctx context.Context, host string) ([]InboxItem, error) {
	rows, err := sqlcgen.New(s.read).ListUnsettledInbox(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("list unsettled work of %s: %w", host, err)
	}
	items := make([]InboxItem, 0, len(rows))
	for _, row := range rows {
		item, convErr := inboxItemOf(row)
		if convErr != nil {
			return nil, fmt.Errorf("read unsettled work of %s: %w", host, convErr)
		}
		items = append(items, item)
	}
	return items, nil
}

// UnsettledWorkAll returns the items of every host's inbox that no Result has settled, in id order, taken or not. It
// reads them in one query, so the items of each host come back in the order UnsettledWork gives them.
func (s *Store) UnsettledWorkAll(ctx context.Context) ([]InboxItem, error) {
	rows, err := sqlcgen.New(s.read).ListUnsettledInboxAllByID(ctx)
	if err != nil {
		return nil, fmt.Errorf("list unsettled work of every host: %w", err)
	}
	items := make([]InboxItem, 0, len(rows))
	for _, row := range rows {
		item, convErr := inboxItemOf(row)
		if convErr != nil {
			return nil, fmt.Errorf("read unsettled work of every host: %w", convErr)
		}
		items = append(items, item)
	}
	return items, nil
}

// MarkTaken records that the host took item id from its inbox at now. It takes no action on an item that host does
// not hold.
func (s *Store) MarkTaken(ctx context.Context, host string, id int64, now time.Time) error {
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		return queries.MarkInboxTaken(ctx, sqlcgen.MarkInboxTakenParams{Taken: now.Unix(), Host: host, ID: id})
	})
	if err != nil {
		return fmt.Errorf("mark work %d of %s taken: %w", id, host, err)
	}
	return nil
}

// ClaimWork marks taken at now each of ids that host holds untaken and unsettled, in one write, and returns each of ids
// that host still holds unsettled, in id order. Each item is read inside that write, as it stands there, so a cursor
// whose work was replaced before the claim comes back with its newest body. An id that host has settled, or does not
// hold, is left out. It writes nothing when ids is empty.
func (s *Store) ClaimWork(ctx context.Context, host string, ids []int64, now time.Time) ([]InboxItem, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	sorted := slices.Compact(slices.Sorted(slices.Values(ids)))
	var items []InboxItem
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		for _, id := range sorted {
			if claimErr := queries.ClaimInboxItem(ctx, sqlcgen.ClaimInboxItemParams{
				Taken: now.Unix(), Host: host, ID: id,
			}); claimErr != nil {
				return fmt.Errorf("claim inbox item %d: %w", id, claimErr)
			}
			row, readErr := queries.GetInboxItem(ctx, sqlcgen.GetInboxItemParams{Host: host, ID: id})
			if errors.Is(readErr, sql.ErrNoRows) {
				continue
			}
			if readErr != nil {
				return fmt.Errorf("read inbox item %d: %w", id, readErr)
			}
			item, convErr := inboxItemOf(row)
			if convErr != nil {
				return fmt.Errorf("read inbox item %d: %w", id, convErr)
			}
			if item.Settled.IsZero() {
				items = append(items, item)
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("claim %d work items of %s: %w", len(ids), host, err)
	}
	return items, nil
}

// SettleWork records result as the Result of item id in host's inbox, settled at now. A git or file item is deleted in
// the same write rather than kept (see settleInboxItem). The bool reports whether this call settled the item: it is false
// when the item was already settled or host does not hold it.
func (s *Store) SettleWork(ctx context.Context, host string, id int64, result []byte, now time.Time) (bool, error) {
	var settled bool
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		var settleErr error
		settled, settleErr = settleInboxItem(ctx, queries, host, id, result, now)
		return settleErr
	})
	if err != nil {
		return false, fmt.Errorf("settle work %d of %s: %w", id, host, err)
	}
	return settled, nil
}

// settleInboxItem settles item id of host with result, at settled, in the write queries runs in, and reports whether this
// call settled it. A git or file item is deleted instead of settled: its Result is handed on from memory, and nothing reads
// the row after it settles, so keeping it would only leave it for the retention prune. The delete is in the same write, and
// it leaves a settled item alone, as the settle does. Every other item is settled and kept for the prune.
func settleInboxItem(
	ctx context.Context,
	queries *sqlcgen.Queries,
	host string,
	id int64,
	result []byte,
	settled time.Time,
) (bool, error) {
	cleared, err := queries.DeleteClearedInboxItem(ctx, sqlcgen.DeleteClearedInboxItemParams{
		Host: host, ID: id,
		GitKind:  int64(fleetv1.WorkKind_WORK_KIND_GIT),
		FileKind: int64(fleetv1.WorkKind_WORK_KIND_FILE),
	})
	if err != nil {
		return false, fmt.Errorf("clear inbox item: %w", err)
	}
	if cleared > 0 {
		return true, nil
	}
	rows, err := queries.SettleInboxItem(ctx, sqlcgen.SettleInboxItemParams{
		Settled: settled.Unix(), Result: result, Host: host, ID: id,
	})
	if err != nil {
		return false, fmt.Errorf("settle inbox item: %w", err)
	}
	return rows > 0, nil
}

// Settle is one Result to record: Result is the marshaled orrery.fleet.v1.Result of item ID in host's inbox, and At
// when it settles.
type Settle struct {
	Host   string
	ID     int64
	Result []byte
	At     time.Time
}

// Settled is what SettleWorks did for one Settle. Item is the item as it was read before the settle, and the zero
// Item when host holds no such item. Settled reports whether this settle settled it.
type Settled struct {
	Item    InboxItem
	Settled bool
}

// SettleWorks records each of settles in one write, as SettleWork records one: each item host holds unsettled is
// settled at its settle's time, and an item host has already settled, or does not hold, is left as it is. It returns
// one Settled for each settle, in the order of settles.
func (s *Store) SettleWorks(ctx context.Context, settles []Settle) ([]Settled, error) {
	if len(settles) == 0 {
		return nil, nil
	}
	var results []Settled
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		results = make([]Settled, 0, len(settles))
		for _, settle := range settles {
			row, readErr := queries.GetInboxItem(ctx, sqlcgen.GetInboxItemParams{Host: settle.Host, ID: settle.ID})
			if errors.Is(readErr, sql.ErrNoRows) {
				results = append(results, Settled{})
				continue
			}
			if readErr != nil {
				return fmt.Errorf("read inbox item %d of %s: %w", settle.ID, settle.Host, readErr)
			}
			item, convErr := inboxItemOf(row)
			if convErr != nil {
				return fmt.Errorf("read inbox item %d of %s: %w", settle.ID, settle.Host, convErr)
			}
			settled, settleErr := settleInboxItem(ctx, queries, settle.Host, settle.ID, settle.Result, settle.At)
			if settleErr != nil {
				return fmt.Errorf("settle inbox item %d of %s: %w", settle.ID, settle.Host, settleErr)
			}
			results = append(results, Settled{Item: item, Settled: settled})
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("settle %d work items: %w", len(settles), err)
	}
	return results, nil
}

// PutCursor stores work, a cursor Work, in host's inbox for the follow named follow, queued at now. It replaces in place the
// cursor of that follow that no Take has sent, so the newest cursor is the one a Take sends. When each cursor of the follow
// has been taken or settled, it queues work as a new item. Each cursor is one item, which only a Result settles. In the same
// write, the follow's own item has its replay_from raised to replayFrom, the cursor's (see raiseFollowReplayFrom), so a node
// that takes the follow again after a restart attaches its holder where the cursor stands.
func (s *Store) PutCursor(
	ctx context.Context,
	host, follow string,
	work []byte,
	replayFrom int64,
	now time.Time,
) error {
	kind := int64(fleetv1.WorkKind_WORK_KIND_CURSOR)
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		if raiseErr := raiseFollowReplayFrom(ctx, queries, host, follow, replayFrom); raiseErr != nil {
			return raiseErr
		}
		_, replaceErr := queries.ReplaceUntakenCursor(ctx, sqlcgen.ReplaceUntakenCursorParams{
			Work: work, Host: host, Kind: kind, Follow: follow,
		})
		if replaceErr == nil {
			return nil
		}
		if !errors.Is(replaceErr, sql.ErrNoRows) {
			return fmt.Errorf("replace untaken cursor: %w", replaceErr)
		}
		if _, insertErr := queries.InsertFollowInboxItem(ctx, sqlcgen.InsertFollowInboxItemParams{
			Host: host, Kind: kind, Work: work, Queued: now.Unix(), Follow: follow,
		}); insertErr != nil {
			return fmt.Errorf("insert cursor item: %w", insertErr)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("store cursor of %s on %s: %w", follow, host, err)
	}
	return nil
}

// RaiseFollowReplayFrom raises the replay_from of the follow item that follow names in host's inbox to replayFrom, in one write
// (see raiseFollowReplayFrom).
func (s *Store) RaiseFollowReplayFrom(ctx context.Context, host, follow string, replayFrom int64) error {
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		return raiseFollowReplayFrom(ctx, queries, host, follow, replayFrom)
	})
	if err != nil {
		return fmt.Errorf("raise replay_from of follow %s on %s: %w", follow, host, err)
	}
	return nil
}

// raiseFollowReplayFrom raises the replay_from of the follow item that follow, an item id in decimal, names in host's inbox to
// replayFrom, when the item is an unsettled follow whose replay_from is lower. Each Take sends an unsettled follow again, so the
// node that takes it after a restart attaches the holder at the offset the controller stands at, which the holder still holds,
// and not at an offset from before the holder trimmed its spool. It never lowers the offset. An id that names no unsettled
// follow is left alone.
func raiseFollowReplayFrom(ctx context.Context, queries *sqlcgen.Queries, host, follow string, replayFrom int64) error {
	id, err := strconv.ParseInt(follow, 10, 64)
	if err != nil {
		return fmt.Errorf("follow %q is not an item id: %w", follow, err)
	}
	row, err := queries.GetInboxItem(ctx, sqlcgen.GetInboxItemParams{Host: host, ID: id})
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read follow item %d: %w", id, err)
	}
	item, err := inboxItemOf(row)
	if err != nil {
		return fmt.Errorf("read follow item %d: %w", id, err)
	}
	if item.Kind != fleetv1.WorkKind_WORK_KIND_FOLLOW || !item.Settled.IsZero() {
		return nil
	}
	work := &fleetv1.Work{}
	if err = proto.Unmarshal(item.Work, work); err != nil {
		return fmt.Errorf("decode follow item %d: %w", id, err)
	}
	spec := work.GetFollow()
	if spec == nil || spec.GetReplayFrom() >= replayFrom {
		return nil
	}
	spec.ReplayFrom = replayFrom
	body, err := proto.Marshal(work)
	if err != nil {
		return fmt.Errorf("encode follow item %d: %w", id, err)
	}
	if _, err = queries.ReplaceUnsettledInboxWork(ctx, sqlcgen.ReplaceUnsettledInboxWorkParams{
		Work: body, Host: host, ID: id,
	}); err != nil {
		return fmt.Errorf("replace follow item %d: %w", id, err)
	}
	return nil
}

// QueueFollowWork adds work of kind, which belongs to the follow named follow, to the inbox of host, queued at now, and returns
// the id the new item takes. The item carries no owner, and it starts untaken and unsettled, as QueueWork's item does.
func (s *Store) QueueFollowWork(
	ctx context.Context,
	host string,
	kind fleetv1.WorkKind,
	follow string,
	work []byte,
	now time.Time,
) (int64, error) {
	var id int64
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		var insertErr error
		id, insertErr = queries.InsertFollowInboxItem(ctx, sqlcgen.InsertFollowInboxItemParams{
			Host: host, Kind: int64(kind), Work: work, Queued: now.Unix(), Follow: follow,
		})
		if insertErr != nil {
			return fmt.Errorf("insert follow inbox item: %w", insertErr)
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("queue work of follow %s for %s: %w", follow, host, err)
	}
	return id, nil
}

// InboxItemsOfKind returns every item of kind in host's inbox, settled or not, in id order.
func (s *Store) InboxItemsOfKind(ctx context.Context, host string, kind fleetv1.WorkKind) ([]InboxItem, error) {
	rows, err := sqlcgen.New(s.read).ListInboxOfKind(ctx, sqlcgen.ListInboxOfKindParams{Host: host, Kind: int64(kind)})
	if err != nil {
		return nil, fmt.Errorf("list work of kind %s of %s: %w", kind, host, err)
	}
	items, convErr := inboxItemsOf(rows)
	if convErr != nil {
		return nil, fmt.Errorf("read work of kind %s of %s: %w", kind, host, convErr)
	}
	return items, nil
}

// inboxItemsOf converts host_inbox rows to InboxItems, in the order of rows.
func inboxItemsOf(rows []sqlcgen.HostInbox) ([]InboxItem, error) {
	items := make([]InboxItem, 0, len(rows))
	for _, row := range rows {
		item, err := inboxItemOf(row)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, nil
}

// SettledInboxOfKindBefore returns up to page settled items of kind in host's inbox whose ids are below before, newest first.
// It reads through the index on host, kind and id, so it touches no item of another kind. To read further back, pass the id of
// the last item of a page as before; an empty result means no settled item of kind is older. page must be positive.
func (s *Store) SettledInboxOfKindBefore(
	ctx context.Context, host string, kind fleetv1.WorkKind, before int64, page int,
) ([]InboxItem, error) {
	if page <= 0 {
		return nil, fmt.Errorf("list settled work of kind %s of %s: page %d is not positive", kind, host, page)
	}
	rows, err := sqlcgen.New(s.read).ListSettledInboxOfKindBefore(ctx, sqlcgen.ListSettledInboxOfKindBeforeParams{
		Host: host, Kind: int64(kind), Before: before, Page: int64(page),
	})
	if err != nil {
		return nil, fmt.Errorf("list settled work of kind %s of %s before %d: %w", kind, host, before, err)
	}
	items, convErr := inboxItemsOf(rows)
	if convErr != nil {
		return nil, fmt.Errorf("read settled work of kind %s of %s: %w", kind, host, convErr)
	}
	return items, nil
}

// InboxItemsOfKindBetween returns the items of kind in host's inbox whose ids lie from from to to, both included, settled
// or not, in id order. It reads through the index on host, kind and id, so the read is confined to the range.
func (s *Store) InboxItemsOfKindBetween(
	ctx context.Context, host string, kind fleetv1.WorkKind, from, to int64,
) ([]InboxItem, error) {
	rows, err := sqlcgen.New(s.read).ListInboxOfKindBetween(ctx, sqlcgen.ListInboxOfKindBetweenParams{
		Host: host, Kind: int64(kind), FromID: from, ToID: to,
	})
	if err != nil {
		return nil, fmt.Errorf("list work of kind %s of %s from %d to %d: %w", kind, host, from, to, err)
	}
	items, convErr := inboxItemsOf(rows)
	if convErr != nil {
		return nil, fmt.Errorf("read work of kind %s of %s: %w", kind, host, convErr)
	}
	return items, nil
}

// InboxItemsOfFollows returns the items of host's inbox whose follow column names one of follows, each an item id in decimal,
// of every kind, settled or not, in id order. Items with no follow column, such as the follows themselves, are left out. It
// reads through the index on host and follow, so no item of another follow is read. An empty set reads nothing.
func (s *Store) InboxItemsOfFollows(ctx context.Context, host string, follows []string) ([]InboxItem, error) {
	if len(follows) == 0 {
		return nil, nil
	}
	names, err := json.Marshal(follows)
	if err != nil {
		return nil, fmt.Errorf("encode follows of %s: %w", host, err)
	}
	rows, err := sqlcgen.New(s.read).ListInboxItemsOfFollows(ctx, sqlcgen.ListInboxItemsOfFollowsParams{
		Host: host, Follows: string(names),
	})
	if err != nil {
		return nil, fmt.Errorf("list work of follows of %s: %w", host, err)
	}
	items, convErr := inboxItemsOf(rows)
	if convErr != nil {
		return nil, fmt.Errorf("read work of follows of %s: %w", host, convErr)
	}
	return items, nil
}

// WorkItem returns the item of id in host's inbox, taken, settled or not, and whether host holds it.
func (s *Store) WorkItem(ctx context.Context, host string, id int64) (InboxItem, bool, error) {
	row, err := sqlcgen.New(s.read).GetInboxItem(ctx, sqlcgen.GetInboxItemParams{Host: host, ID: id})
	if errors.Is(err, sql.ErrNoRows) {
		return InboxItem{}, false, nil
	}
	if err != nil {
		return InboxItem{}, false, fmt.Errorf("read work %d of %s: %w", id, host, err)
	}
	item, convErr := inboxItemOf(row)
	if convErr != nil {
		return InboxItem{}, false, fmt.Errorf("read work %d of %s: %w", id, host, convErr)
	}
	return item, true, nil
}

// InboxStats returns, for each host with untaken inbox items, how many there are and when the oldest was queued. A
// host with none is absent from the map. It reads on the store's read connection and returns an error that matches
// ErrUnavailable when the store file is missing or the database is busy.
func (r *Reader) InboxStats(ctx context.Context) (map[string]InboxStat, error) {
	db, closeDB, err := r.database(ctx)
	if err != nil {
		return nil, err
	}
	stats, err := readInboxStats(ctx, db)
	if closeErr := closeDB(); closeErr != nil {
		err = errors.Join(err, fmt.Errorf("close store reader: %w", closeErr))
	}
	if err != nil {
		if unavailable(err) {
			return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		return nil, err
	}
	return stats, nil
}

// readInboxStats runs the untaken-items summary in one read transaction.
func readInboxStats(ctx context.Context, db *sql.DB) (map[string]InboxStat, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin store read: %w", err)
	}
	rows, err := sqlcgen.New(tx).InboxStats(ctx)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("read inbox stats: %w", err), tx.Rollback())
	}
	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("end store read: %w", err)
	}
	stats := make(map[string]InboxStat, len(rows))
	for _, row := range rows {
		stats[row.Host] = InboxStat{Untaken: int(row.Untaken), FirstQueued: time.Unix(row.Oldest, 0)}
	}
	return stats, nil
}

// HostState is what the store holds of one host: its last stored report, which is nil when the host has never reported,
// and its unsettled inbox items, in id order.
type HostState struct {
	Host      string
	Report    *HostReport
	Unsettled []InboxItem
}

// HostStates returns each host with a stored report or an unsettled inbox item, in host order. It reads the reports and
// the items in one read transaction, so both are from the same moment.
func (s *Store) HostStates(ctx context.Context) ([]HostState, error) {
	tx, err := s.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin host read: %w", err)
	}
	queries := sqlcgen.New(tx)
	reports, err := queries.ListHostReports(ctx)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("list host reports: %w", err), tx.Rollback())
	}
	rows, err := queries.ListUnsettledInboxAll(ctx)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("list unsettled work: %w", err), tx.Rollback())
	}
	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("end host read: %w", err)
	}

	hosts := make(map[string]*HostState, len(reports))
	for _, row := range reports {
		report := HostReport{Host: row.Host, Heard: time.Unix(row.Heard, 0), Heartbeat: row.Heartbeat}
		hosts[row.Host] = &HostState{Host: row.Host, Report: &report}
	}
	for _, row := range rows {
		item, convErr := inboxItemOf(row)
		if convErr != nil {
			return nil, fmt.Errorf("read unsettled work: %w", convErr)
		}
		state := hosts[row.Host]
		if state == nil {
			state = &HostState{Host: row.Host}
			hosts[row.Host] = state
		}
		state.Unsettled = append(state.Unsettled, item)
	}
	states := make([]HostState, 0, len(hosts))
	for _, state := range hosts {
		states = append(states, *state)
	}
	slices.SortFunc(states, func(a, b HostState) int { return strings.Compare(a.Host, b.Host) })
	return states, nil
}

// inboxItemOf converts a host_inbox row to an InboxItem.
func inboxItemOf(row sqlcgen.HostInbox) (InboxItem, error) {
	taken, err := nullableUnix(row.Taken)
	if err != nil {
		return InboxItem{}, fmt.Errorf("item %d taken: %w", row.ID, err)
	}
	settled, err := nullableUnix(row.Settled)
	if err != nil {
		return InboxItem{}, fmt.Errorf("item %d settled: %w", row.ID, err)
	}
	result, err := nullableBytes(row.Result)
	if err != nil {
		return InboxItem{}, fmt.Errorf("item %d result: %w", row.ID, err)
	}
	owner, err := ownerOf(row)
	if err != nil {
		return InboxItem{}, fmt.Errorf("item %d owner: %w", row.ID, err)
	}
	kind, err := workKindOfRow(row.Kind)
	if err != nil {
		return InboxItem{}, fmt.Errorf("item %d kind: %w", row.ID, err)
	}
	follow, err := nullableString(row.Follow)
	if err != nil {
		return InboxItem{}, fmt.Errorf("item %d follow: %w", row.ID, err)
	}
	return InboxItem{
		ID: row.ID, Host: row.Host, Kind: kind, Owner: owner, Work: row.Work, Follow: follow,
		Queued: time.Unix(row.Queued, 0), Taken: taken, Settled: settled, Result: result,
	}, nil
}

// workKindOfRow returns the WorkKind that a host_inbox row's kind column holds, which is the number of the kind. It
// fails when the number does not fit a WorkKind.
func workKindOfRow(kind int64) (fleetv1.WorkKind, error) {
	if kind < math.MinInt32 || kind > math.MaxInt32 {
		return fleetv1.WorkKind_WORK_KIND_UNSPECIFIED, fmt.Errorf("kind %d does not fit a WorkKind", kind)
	}
	return fleetv1.WorkKind(kind), nil
}

// ownerOf returns the call which can receive an item's Result. Older controllers
// recorded the launcher's call on follows, whose Results belong to the feed.
// Keep that history on disk without routing a late Result to the launcher.
func ownerOf(row sqlcgen.HostInbox) (WorkOwner, error) {
	if row.OwnerEpic == nil || row.Kind == int64(fleetv1.WorkKind_WORK_KIND_FOLLOW) {
		return WorkOwner{}, nil
	}
	epic, ok := row.OwnerEpic.(string)
	if !ok {
		return WorkOwner{}, fmt.Errorf("epic holds %T, want string", row.OwnerEpic)
	}
	seq, ok := row.OwnerSeq.(int64)
	if !ok {
		return WorkOwner{}, fmt.Errorf("seq holds %T, want int64", row.OwnerSeq)
	}
	return WorkOwner{Epic: epic, Seq: seq}, nil
}

// nullableUnix converts a nullable unix-seconds column to a time, and a NULL to the zero time.
func nullableUnix(value any) (time.Time, error) {
	if value == nil {
		return time.Time{}, nil
	}
	seconds, ok := value.(int64)
	if !ok {
		return time.Time{}, fmt.Errorf("column holds %T, want int64", value)
	}
	return time.Unix(seconds, 0), nil
}

// nullableBytes converts a nullable blob column to its bytes, and a NULL to nil.
func nullableBytes(value any) ([]byte, error) {
	if value == nil {
		return nil, nil
	}
	blob, ok := value.([]byte)
	if !ok {
		return nil, fmt.Errorf("column holds %T, want []byte", value)
	}
	return blob, nil
}

// nullableString converts a nullable text column to its string, and a NULL to "".
func nullableString(value any) (string, error) {
	if value == nil {
		return "", nil
	}
	text, ok := value.(string)
	if !ok {
		return "", fmt.Errorf("column holds %T, want string", value)
	}
	return text, nil
}
