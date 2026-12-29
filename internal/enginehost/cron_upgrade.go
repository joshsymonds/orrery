package enginehost

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// A held fire remains inspectable even after a one-shot leaves the queue.
type heldCron struct {
	JobID    string    `json:"jobId"`
	PromptID string    `json:"promptId"`
	Due      time.Time `json:"due"`
	Prompt   string    `json:"prompt"`
}

// PrepareWakes runs before the first scheduler pass. The previous dispatcher
// held cron for every open Goal, including active ones. Only fires already due
// at upgrade need protection. Later matches, even across restarts, run normally.
func (s *CronScheduler) PrepareWakes(ctx context.Context) error {
	const marker = "cron-wake-upgrade"
	now := s.now()
	if err := s.Goals.PrepareWakes(ctx); err != nil {
		return err
	}
	db := s.Goals.DB
	version, _, err := db.SchedulingRecord(ctx, marker)
	if err != nil {
		return fmt.Errorf("check cron upgrade: %w", err)
	}
	if version != 0 {
		return nil
	}
	jobs, err := s.store.AllCronJobs(ctx)
	if err != nil {
		return fmt.Errorf("list cron jobs for upgrade: %w", err)
	}
	ops, err := s.Goals.preserveCron(ctx, jobs, now)
	if err != nil {
		return err
	}
	ops = append(ops, store.WakeWrite{Key: marker, Version: 1, Data: []byte("1")})
	if err = db.ApplyEngine(ctx, ops, now); err != nil {
		return fmt.Errorf("commit cron upgrade: %w", err)
	}
	return nil
}

func (c *Goals) preserveCron(ctx context.Context, jobs []store.CronJob, now time.Time) ([]store.EngineOp, error) {
	var ops []store.EngineOp
	held := make(map[string][]heldCron)
	for _, job := range jobs {
		due, final := cronNextFire(job, now.Location())
		if due.IsZero() || due.After(now) {
			continue
		}
		g, err := c.load(ctx, job.Session)
		if err != nil {
			return nil, err
		}
		if !g.Open() {
			continue
		}
		// As with a successful delivery, collapse missed matches into the
		// first outstanding fire and keep only future matches scheduled.
		ops = append(ops, store.AdvanceCron{
			Session: job.Session, ID: job.ID, Final: final || !now.Before(cronEnd(job, now.Location())),
		})
		id := cronPromptID(job.ID, due)
		_, sent, err := c.DB.PromptWriteBy(ctx, job.Session, id, store.PromptSenderCron)
		if err != nil {
			return nil, fmt.Errorf("check prior cron fire: %w", err)
		}
		if !sent {
			held[job.Session] = append(held[job.Session], heldCron{
				JobID: job.ID, PromptID: id, Due: due, Prompt: job.Prompt,
			})
		}
	}
	for session, fires := range held {
		data, err := json.Marshal(fires)
		if err != nil {
			return nil, fmt.Errorf("encode held cron: %w", err)
		}
		ops = append(ops, store.WakeWrite{
			Key: wakeKey(session, "cron", wakeRecovery), Version: 1, Data: data, Finished: true,
		})
	}
	return ops, nil
}

func (c *Goals) cronRecovery(ctx context.Context, actor string) ([]heldCron, error) {
	key := "settled/" + wakeKey(actor, "cron", wakeRecovery)
	version, data, err := c.DB.SchedulingRecord(ctx, key)
	if err != nil {
		return nil, fmt.Errorf("read held cron: %w", err)
	}
	var fires []heldCron
	if version != 0 {
		if err = json.Unmarshal(data, &fires); err != nil {
			return nil, fmt.Errorf("decode held cron: %w", err)
		}
	}
	return fires, nil
}
