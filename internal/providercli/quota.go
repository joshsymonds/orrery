package providercli

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	fleet "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/roles"
)

// Refresh is the interval between node subscription samples.
const Refresh = 5 * time.Minute

// Quota reads the signed-in subscription without submitting a model turn.
func (p Provider) Quota(ctx context.Context) (*fleet.ProviderQuota, error) {
	q := &fleet.ProviderQuota{Provider: p.Harness, SampledAt: time.Now().Unix()}
	args := []string{"-p", "/usage", "--output-format", "json"}
	if p.Harness == roles.HarnessMuse {
		args = []string{"usage", "--json"}
	}
	raw, err := p.inspect(ctx, args...)
	if err == nil {
		if p.Harness == roles.HarnessMuse {
			err = museQuota(q, raw)
		} else {
			err = googleQuota(q, raw)
		}
	}
	if err != nil {
		q.Unavailable = true
		q.Windows = nil
	}
	return q, err
}

var errReading = errors.New("invalid subscription reading")

func googleQuota(q *fleet.ProviderQuota, raw []byte) error {
	var resp struct {
		Command struct {
			Name string `json:"name"`
			Data struct {
				Groups []struct {
					Name    string `json:"name"`
					Buckets []struct {
						Window    string    `json:"window"`
						Remaining *float64  `json:"remaining_fraction"` //nolint:tagliatelle // Fixed wire key.
						Reset     time.Time `json:"reset_time"`         //nolint:tagliatelle // Fixed wire key.
					} `json:"buckets"`
				} `json:"groups"`
			} `json:"data"`
		} `json:"command"`
	}
	if json.Unmarshal(raw, &resp) != nil || resp.Command.Name != "usage" {
		return errReading
	}
	for _, g := range resp.Command.Data.Groups {
		for _, b := range g.Buckets {
			if g.Name == "" || b.Window == "" || b.Remaining == nil || *b.Remaining < 0 || *b.Remaining > 1 {
				return errReading
			}
			w := &fleet.ProviderQuota_Window{Group: g.Name, Claim: b.Window, Used: new(1 - *b.Remaining)}
			if b.Reset.Unix() > 0 {
				w.ResetAt = new(b.Reset.Unix())
			}
			q.Windows = append(q.Windows, w)
		}
	}
	if len(q.Windows) == 0 {
		return errReading
	}
	return nil
}

type allowance struct {
	UsedPercent *float64 `json:"usedPercent"`
	ResetsAtMs  int64    `json:"resetsAtMs"`
}

func museQuota(q *fleet.ProviderQuota, raw []byte) error {
	var resp struct {
		Reason    string `json:"reason"`
		Allowance *struct {
			Window *allowance `json:"window"`
			Weekly *allowance `json:"weekly"`
		} `json:"allowance"`
	}
	if json.Unmarshal(raw, &resp) != nil || resp.Allowance == nil && resp.Reason != "server_sent_no_usage" {
		return errReading
	}
	var current, week *allowance
	if resp.Allowance != nil {
		current, week = resp.Allowance.Window, resp.Allowance.Weekly
		if current == nil && week == nil {
			return errReading
		}
	}
	for i, v := range []*allowance{current, week} {
		w := &fleet.ProviderQuota_Window{Claim: []string{"current", "weekly"}[i]}
		if v != nil {
			if v.UsedPercent == nil || *v.UsedPercent < 0 || *v.UsedPercent > 100 {
				return errReading
			}
			w.Used = new(*v.UsedPercent / 100)
			if v.ResetsAtMs > 0 {
				w.ResetAt = new(v.ResetsAtMs / 1000)
			}
		}
		q.Windows = append(q.Windows, w)
	}
	return nil
}
