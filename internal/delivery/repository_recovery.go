package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/joshsymonds/vada/internal/store"
)

// Preserve just the preconditions for an owner edit across interruption of
// either model call. The host isn't known yet. OwnerPolicy.Revision is the
// fleet epoch of that host's last edit or enrollment, so unrelated fleet
// activity needn't invalidate a pending turn.
type repositoryBasis struct {
	Identity string `json:"identity"`
	Defaults int64  `json:"defaults"`
	Epoch    int64  `json:"epoch"`
	Limit    string `json:"limit,omitempty"`
	Private  string `json:"private,omitempty"`
}

func (v *repositoryContext) basis(words string) repositoryBasis {
	b := repositoryBasis{
		Identity: digestID(v.Repository, v.Project, words),
		Defaults: v.Version,
		Epoch:    -1,
	}
	if s := v.Scheduling; s != nil {
		b.Epoch = s.Epoch
		b.Limit = s.ProjectLimits[v.Project].Message
		b.Private = s.PrivateHosts[v.Project].Message
	}
	return b
}

// First writer wins, even if the controller loses the result of the write.
// A completed shipchat decision already contains all its own preconditions.
func (c *Controller) rememberBasis(ctx context.Context, message string, b repositoryBasis) (repositoryBasis, error) {
	key := "scheduler.basis." + digestOf(message)
	data, err := json.Marshal(b)
	if err != nil {
		return b, fmt.Errorf("encode project preconditions: %w", err)
	}
	err = c.db.SaveSchedulingRecord(ctx, key, 1, data)
	if errors.Is(err, store.ErrSchedulingConflict) {
		_, data, err = c.db.SchedulingRecord(ctx, key)
		if err == nil {
			// Omitted fields represent absent policies in the original snapshot.
			b = repositoryBasis{}
			err = json.Unmarshal(data, &b)
		}
	}
	if err != nil {
		return b, fmt.Errorf("record project preconditions: %w", err)
	}
	return b, nil
}

func (b repositoryBasis) checkSchedule(d *schedulerDecision) {
	change := d.Change
	if change == nil {
		return
	}
	switch {
	case b.Epoch < 0:
		d.Reply = "No scheduling change. The original preferences were unavailable."
	case change.Limit != nil && change.Prior != b.Limit:
		d.Reply = "No scheduling change. A newer project spending decision takes precedence."
	case change.PrivateOnly && change.PriorPrivate != b.Private:
		d.Reply = "No scheduling change. The private input restriction changed."
	case change.Host != "" && change.Revision > b.Epoch:
		d.Reply = "No scheduling change. The host or its policy changed."
	default:
		return
	}
	d.Change = nil
}
