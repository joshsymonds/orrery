package delivery

import (
	"context"
	"fmt"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// Only a newly recorded body needs to be written. Keep short results on
// the Observation. The controller never needs large transcripts to decide
// authority or schedule work. The caller still receives its complete output.
func (s *state) separateOutputs() (*v1.DeliveryRecord, map[string][]byte) {
	const inline = 160
	record := s.record
	var outputs map[string][]byte
	for n, o := range s.Observations {
		text := o.Evidence.GetText()
		if utf8.RuneCountInString(text) <= inline {
			continue
		}
		if outputs == nil {
			outputs = make(map[string][]byte)
			record = proto.CloneOf(s.record)
			if record.Outputs == nil {
				record.Outputs = make(map[string]bool)
			}
		}
		if !record.Outputs[o.Id] {
			outputs[o.Id] = []byte(text)
			record.Outputs[o.Id] = true
		}
		record.Design.Observations[n].Evidence.Text = string([]rune(text)[:inline-1]) + "…"
	}
	if len(s.bodies) > 0 {
		if outputs == nil {
			outputs = make(map[string][]byte)
		}
		if record.Outputs == nil {
			record.Outputs = make(map[string]bool)
		}
		for key, body := range s.bodies {
			outputs[key], record.Outputs[key] = body, true
		}
	}
	return record, outputs
}

// Called only after scoping an Inspect response or matching a receipt.
func (c *Controller) restoreOutput(ctx context.Context, s *state, o *v1.Observation) error {
	if !s.record.Outputs[o.Id] {
		return nil
	}
	body, err := c.db.DeliveryOutput(ctx, s.id, o.Id)
	if err != nil {
		return fmt.Errorf("retrieve observation: %w", err)
	}
	o.Evidence.Text = string(body)
	return nil
}

func (c *Controller) restoreView(ctx context.Context, s *state, d *v1.Design, part, actor string) error {
	if part == "observations" || part == "" && actor == "" {
		for _, o := range d.GetObservations() {
			if err := c.restoreOutput(ctx, s, o); err != nil {
				return err
			}
		}
	}
	return nil
}
