package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

func reserveCommand(
	ctx context.Context,
	q *sqlcgen.Queries,
	p sqlcgen.AddCommandRunParams,
	action string,
) (CommandReservation, error) {
	if action == "" {
		id, err := q.AddCommandRun(ctx, p)
		if err != nil {
			return CommandReservation{}, fmt.Errorf("insert command: %w", err)
		}
		return CommandReservation{ID: id, Physical: id, Launch: true}, nil
	}
	physical, err := q.LiveCommandProducer(ctx, action)
	launch := errors.Is(err, sql.ErrNoRows)
	if launch {
		physical, err = q.AddCommandRun(ctx, p)
		if err == nil {
			err = q.BindCommandAction(ctx, sqlcgen.BindCommandActionParams{ID: physical, Action: action})
		}
	}
	if err != nil {
		return CommandReservation{}, fmt.Errorf("reserve physical command: %w", err)
	}
	id, err := q.AddCommandRun(ctx, p)
	if err == nil {
		err = q.SubscribeCommand(
			ctx,
			sqlcgen.SubscribeCommandParams{ID: id, Physical: sql.NullInt64{Int64: physical, Valid: true}},
		)
	}
	if err != nil {
		return CommandReservation{}, fmt.Errorf("subscribe command: %w", err)
	}
	return CommandReservation{ID: id, Physical: physical, Launch: launch}, nil
}

func endSubscribers(ctx context.Context, q *sqlcgen.Queries, id int64, end CommandEnd) error {
	ids, err := q.EndCommandSubscribers(ctx, sqlcgen.EndCommandSubscribersParams{
		Physical: sql.NullInt64{
			Int64: id,
			Valid: true,
		},
		EndState: end.State,
		Exit:     int64(end.Exit),
		Reason:   end.Reason,
		Ended:    unixMilli(end.Ended),
	})
	if err != nil {
		return fmt.Errorf("end command subscriptions: %w", err)
	}
	for _, row := range append(ids, id) {
		if endErr := EndWork(ctx, q, CommandWork, "c"+strconv.FormatInt(row, 10), end.Ended); endErr != nil {
			return endErr
		}
	}
	return nil
}

// CommandWithdrawal identifies a producer to cancel or bring to Warden's attention.
type CommandWithdrawal struct{ Stop, Review int64 }

// DetachCommand withdraws only this subscriber. A final departure before
// admission closes the reservation atomically and returns the run to cancel.
func (s *Store) DetachCommand(ctx context.Context, id int64, reason string, at time.Time) (CommandWithdrawal, error) {
	var result CommandWithdrawal
	err := s.write(ctx, func(q *sqlcgen.Queries) error {
		row, err := q.CommandRunByID(ctx, id)
		if err != nil {
			return fmt.Errorf("read subscription: %w", err)
		}
		if !row.Producer.Valid {
			return ErrCommandRunNotFound
		}
		changed, err := q.StopCommandSubscriber(
			ctx,
			sqlcgen.StopCommandSubscriberParams{ID: id, Ended: unixMilli(at), Reason: reason},
		)
		if err != nil {
			return fmt.Errorf("detach command: %w", err)
		}
		if changed == 0 {
			return nil
		}
		if endErr := EndWork(ctx, q, CommandWork, "c"+strconv.FormatInt(id, 10), at); endErr != nil {
			return endErr
		}
		fenced, err := q.FenceIdleCommand(ctx, row.Producer.Int64)
		if err != nil {
			return fmt.Errorf("close idle command: %w", err)
		}
		if fenced > 0 {
			result.Stop = row.Producer.Int64
		} else if _, readErr := q.CommandDemand(ctx, row.Producer); errors.Is(readErr, sql.ErrNoRows) {
			result.Review = row.Producer.Int64
		} else if readErr != nil {
			return fmt.Errorf("read remaining subscribers: %w", readErr)
		}
		return nil
	})
	return result, err
}

// AdmitCommand orders a grant against the last withdrawal before launch.
func (s *Store) AdmitCommand(ctx context.Context, id int64) error {
	return s.write(ctx, func(q *sqlcgen.Queries) error {
		changed, err := q.AdmitCommand(ctx, id)
		if err != nil {
			return fmt.Errorf("admit command: %w", err)
		}
		if changed == 0 {
			return errors.New("command no longer open for admission")
		}
		return nil
	})
}

// FenceCommand prevents a subscriber joining work Warden is stopping.
func (s *Store) FenceCommand(ctx context.Context, id int64) error {
	return s.write(ctx, func(q *sqlcgen.Queries) error {
		if err := q.FenceCommand(ctx, id); err != nil {
			return fmt.Errorf("fence command: %w", err)
		}
		return nil
	})
}

// CommandDemand describes the live subscribers still attached to a producer.
type CommandDemand struct {
	Subscribers int64
	Since       time.Time
}

// CommandDemands reads a single snapshot for the offered producers. Producers
// without live subscribers are absent.
func (s *Store) CommandDemands(ctx context.Context, ids []int64) (map[int64]CommandDemand, error) {
	if len(ids) == 0 {
		return map[int64]CommandDemand{}, nil
	}
	rows, err := sqlcgen.New(s.read).CommandDemands(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("command demand: %w", err)
	}
	out := make(map[int64]CommandDemand, len(rows))
	for _, d := range rows {
		out[d.Producer.Int64] = CommandDemand{Subscribers: d.Subscribers, Since: timeOfMilli(d.Created)}
	}
	return out, nil
}
