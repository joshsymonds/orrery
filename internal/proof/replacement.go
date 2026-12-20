package proof

import (
	"slices"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// Outstanding returns the unreported members still needed by a live receiver.
// Keep Remaining intact for late reports from the original physical launch.
func (w *RunWork) Outstanding() []string {
	var due []string
	for _, member := range w.Remaining {
		if slices.ContainsFunc(w.Owners, func(o Ownership) bool { return slices.Contains(o.Members, member) }) {
			due = append(due, member)
		}
	}
	return due
}

// Replacement selects the receivers still responsible for outstanding members.
// Preserve the original launch order and never change a filed request.
func (w *RunWork) Replacement(id string) (MemberSet, error) {
	next := w.Source
	due := w.Outstanding()
	if len(due) == 0 {
		return MemberSet{}, ErrConflict
	}
	next.RequestID = id
	next.Execution = proto.CloneOf(next.Execution)
	next.Execution.Generation++
	next.Execution.Members = due
	if len(next.Execution.Consumers) == 1 {
		return next, nil
	}
	var keep []*v1.ProofRecord_Consumer
	for _, c := range next.Execution.Consumers {
		for _, owner := range w.Owners {
			if proto.Equal(owner.Receiver, c) &&
				slices.ContainsFunc(owner.Members, func(m string) bool { return slices.Contains(due, m) }) {
				keep = append(keep, c)
				break
			}
		}
	}
	if len(keep) == 0 {
		return MemberSet{}, ErrConflict
	}
	next.restrictLaunch(keep)
	return next, nil
}

func (set *MemberSet) restrictLaunch(keep []*v1.ProofRecord_Consumer) {
	set.Execution.Consumers = keep
	if !slices.ContainsFunc(
		keep,
		func(c *v1.ProofRecord_Consumer) bool { return proto.Equal(c, set.Inputs.Receiver) },
	) {
		set.Inputs.Receiver = keep[0]
	}
}

// RestoreReplacement reconstructs older requests whose members were narrowed
// but consumers were not. Use original registrations (including later
// detachments) so cancellation cannot change the identity of a saved launch.
func (w *RunWork) RestoreReplacement(registered map[string]bool) error {
	original := w.Source.Execution.GetConsumers()
	var keep []*v1.ProofRecord_Consumer
	for _, c := range original {
		key, err := RunConsumerKey(c)
		if err != nil {
			return err
		}
		if registered[key] {
			keep = append(keep, c)
		}
	}
	if len(keep) > 0 && len(keep) < len(original) {
		w.OriginalConsumers = original
		w.Source.Execution = proto.CloneOf(w.Source.Execution)
		w.Source.restrictLaunch(keep)
	}
	return nil
}
