package interpret

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// verifyTarget identifies the batch (zero) or the task and round of a merged commit.
type verifyTarget struct {
	seq, round int64
}

// verifyTargetOf reads a merged round's task and round. A batch has no items.
func verifyTargetOf(act Action) (verifyTarget, error) {
	if len(act.Items) == 0 {
		return verifyTarget{}, nil
	}
	const roundFields = 2
	if len(act.Items) != roundFields {
		return verifyTarget{}, fmt.Errorf("invalid verification target for node %s: %q", act.Path, act.Items)
	}
	seq, err := strconv.ParseInt(act.Items[0], 10, 64)
	if err != nil {
		return verifyTarget{}, fmt.Errorf("read the task of the verification of node %s: %w", act.Path, err)
	}
	round, err := strconv.ParseInt(act.Items[1], 10, 64)
	if err != nil {
		return verifyTarget{}, fmt.Errorf("read the round of the verification of node %s: %w", act.Path, err)
	}
	return verifyTarget{seq: seq, round: round}, nil
}

// storeVerification records chosen on the result of act's run, as the batch's verification or as the verification of
// act's round, in one write that swaps the result the run held when act was decided (store.SwapIntegrateRunResult). A
// result that has moved since writes nothing, and the next pass decides again on what the result holds then.
func (r *Runner) storeVerification(
	ctx context.Context, epic store.ChangeRow, act Action, target verifyTarget, chosen kinds.Verification, at time.Time,
) error {
	updated, err := withVerification(act.Run.Result, target, chosen)
	if err != nil {
		return fmt.Errorf("record the verification of node %s: %w", act.Path, err)
	}
	if _, err = r.store.SwapIntegrateRunResult(
		ctx, epic.ID, act.Path, act.Run.Attempt, act.Run.Result, updated, at,
	); err != nil {
		return fmt.Errorf("record the verification of node %s: %w", act.Path, err)
	}
	return nil
}

// withVerification returns result, an integrate run's batch result, with chosen recorded for target: as its
// verification for the batch, or added to its round verifications for a round.
func withVerification(result string, target verifyTarget, chosen kinds.Verification) (string, error) {
	var batch batchResult
	if err := json.Unmarshal([]byte(result), &batch); err != nil {
		return "", fmt.Errorf("integrate result does not decode: %w", err)
	}
	if target.seq == 0 {
		batch.Verification = &chosen
	} else {
		batch.RoundVerifications = append(batch.RoundVerifications, kinds.RoundVerification{
			Task: target.seq, Round: target.round, Verification: chosen,
		})
	}
	data, err := json.Marshal(batch)
	if err != nil {
		return "", fmt.Errorf("encode batch result: %w", err)
	}
	return string(data), nil
}

// resolvedGate is one Done gate of an epic as its check resolves it: its name and the gate, or why it does not resolve
// to a command gate, "" when it does.
type resolvedGate struct {
	name       string
	gate       gates.Gate
	unresolved string
}

// resolveDoneGates returns each Done gate of epic, in order, resolved as its check resolves it (resolveGatesOn), on the
// epic's host.
func (r *Runner) resolveDoneGates(ctx context.Context, epic store.ChangeRow) []resolvedGate {
	host, hostErr := r.hostOf(epic)
	return resolveGatesOn(ctx, host, hostErr, epic)
}

// resolveGatesOn returns each Done gate of epic, in order, resolved as its check resolves it (build.ResolveGate): from
// the epic's gates, else the project file its base commit holds, read on host, which hostErr says did not resolve when
// it is set. A gate that does not resolve, every one when the host does not, and an agent gate, which a check does not
// run, carry why.
func resolveGatesOn(ctx context.Context, host hostexec.Host, hostErr error, epic store.ChangeRow) []resolvedGate {
	out := make([]resolvedGate, 0, len(epic.DoneGates))
	for _, name := range epic.DoneGates {
		if hostErr != nil {
			out = append(out, resolvedGate{name: name, unresolved: hostErr.Error()})
			continue
		}
		gate, err := build.ResolveGate(ctx, host, epic, name)
		switch {
		case err != nil:
			out = append(out, resolvedGate{name: name, unresolved: err.Error()})
		case gate.Agent != "":
			out = append(out, resolvedGate{
				name: name, gate: gate, unresolved: "it is an agent gate, and a check runs argv gates only",
			})
		default:
			out = append(out, resolvedGate{name: name, gate: gate})
		}
	}
	return out
}

// doneGatesOf returns resolved as the floors read them: each gate's name, whether it is declared always, and why it does
// not resolve.
func doneGatesOf(resolved []resolvedGate) []kinds.DoneGate {
	out := make([]kinds.DoneGate, 0, len(resolved))
	for _, gate := range resolved {
		out = append(out, kinds.DoneGate{Name: gate.name, Always: gate.gate.Always, Unresolved: gate.unresolved})
	}
	return out
}

// joinedOrNone returns names joined by commas, or None. when there are none.
func joinedOrNone(names []string) string {
	if len(names) == 0 {
		return integratorNone
	}
	return strings.Join(names, ", ")
}
