// Package questions runs blind, single-proposition Decisions batches.
package questions

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/joshsymonds/vada/internal/eval/decisions"
)

// Keep the calibration record independent of the provider request. In particular,
// neither the evidence nor response metadata belongs in the calibration file.
type observation struct {
	ID, Cluster, Split, Model, Criterion, Version string
	Label                                         *bool
	Probability, USD                              *float64
}

type packet struct {
	record  observation
	request decisions.Request
	name    string
}

// Run validates the entire batch before looking up credentials. A zero limit
// is allowed only for an offline preview. Live output is ordered JSON Lines.
func Run(
	ctx context.Context,
	in io.Reader,
	out io.Writer,
	model string,
	maxQuestions int,
	live bool,
	getenv func(string) string,
) error {
	if in == nil || out == nil {
		return errors.New("questions requires input and output")
	}
	if err := decisions.ValidateModel(model); err != nil {
		return fmt.Errorf("questions: %w", err)
	}
	if maxQuestions < 0 || live && maxQuestions == 0 {
		return errors.New("use a positive --max-questions for live decisions")
	}
	batch, err := readBatch(ctx, in, model, maxQuestions)
	if err != nil {
		return err
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("questions: %w", ctxErr)
	}
	if !live {
		preview := fmt.Sprintf("offline preview: %d questions for %s\n", len(batch), model)
		if n, writeErr := io.WriteString(out, preview); writeErr != nil || n != len(preview) {
			return errors.New("cannot write question preview")
		}
		return nil
	}
	if getenv == nil {
		return errors.New("missing OpenRouter key lookup")
	}
	client, err := decisions.NewClient(getenv("OPENROUTER_API_KEY"), time.Minute)
	if err != nil {
		return fmt.Errorf("questions: %w", err)
	}
	return submit(ctx, client.Decide, batch, out)
}

type decideFunc func(context.Context, decisions.Request) (decisions.Result, error)

func submit(ctx context.Context, decide decideFunc, batch []packet, out io.Writer) error {
	var failure error
	for i, p := range batch {
		// Preserve the denominator after a failure without spending on further calls.
		if failure == nil {
			if err := p.ask(ctx, decide); err != nil {
				failure = fmt.Errorf("question %d: %w", i+1, err)
			}
		}
		line, err := json.Marshal(p.record)
		if err != nil {
			return errors.Join(failure, fmt.Errorf("cannot encode observation %d", i+1))
		}
		if n, writeErr := out.Write(append(line, '\n')); writeErr != nil || n != len(line)+1 {
			charge := "unknown"
			if p.record.USD != nil {
				charge = fmt.Sprint(*p.record.USD)
			}
			return errors.Join(failure, fmt.Errorf("cannot write observation %d (USD %s)", i+1, charge))
		}
	}
	return failure
}

func (p *packet) ask(ctx context.Context, decide decideFunc) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("interrupted: %w", err)
	}
	result, err := decide(ctx, p.request)
	// Decide retains validated billing even if it rejects the answer.
	p.record.USD = result.Usage.Cost
	if err != nil {
		return fmt.Errorf("decision failed: %w", err)
	}
	p.record.Probability = result.Answers[p.name].Noul
	return nil
}
