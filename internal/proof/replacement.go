package proof

import (
	"slices"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// Replacement selects physical consumers from the source, in source order.
// A receiver that joined later can receive evidence but does not own the
// launch. Keep every unresolved witness, including multiple witnesses of
// one receiver. The previous request remains immutable.
func (w *RunWork) Replacement(id string) (MemberSet, error) {
	if len(w.Remaining) == 0 {
		return MemberSet{}, ErrConflict
	}
	next := w.Source
	next.RequestID = id
	next.Execution = proto.CloneOf(next.Execution)
	next.Execution.Generation++
	next.Execution.Members = slices.Clone(w.Remaining)
	return w.registeredSource(next)
}

func (w *RunWork) registeredSource(set MemberSet) (MemberSet, error) {
	ex := set.Execution
	if len(ex.Consumers) == 1 {
		return set, nil
	}
	members := make(map[string]bool, len(ex.Members))
	for _, member := range ex.Members {
		members[member] = false
	}
	owned := make(map[string][]string, len(w.Owners))
	for _, owner := range w.Owners {
		key, err := RunConsumerKey(owner.Receiver)
		if err != nil {
			return MemberSet{}, err
		}
		owned[key] = owner.Members
	}
	var keep []*v1.ProofRecord_Consumer
	for _, c := range ex.Consumers {
		key, err := RunConsumerKey(c)
		if err != nil {
			return MemberSet{}, err
		}
		if markOwned(members, owned[key]) {
			keep = append(keep, c)
		}
	}
	for _, covered := range members {
		if !covered {
			return MemberSet{}, ErrConflict
		}
	}
	if len(keep) == 0 {
		return MemberSet{}, ErrConflict
	}
	if len(keep) < len(ex.Consumers) {
		set.Execution = proto.CloneOf(ex)
		set.Execution.Consumers = keep
		if !slices.ContainsFunc(
			keep,
			func(c *v1.ProofRecord_Consumer) bool { return proto.Equal(c, set.Inputs.Receiver) },
		) {
			set.Inputs.Receiver = keep[0]
		}
	}
	return set, nil
}

func markOwned(members map[string]bool, owned []string) bool {
	needed := false
	for _, member := range owned {
		if _, ok := members[member]; ok {
			members[member], needed = true, true
		}
	}
	return needed
}

// RestoreReplacement reconstructs the launch view for older grouped requests
// that narrowed the members but kept every consumer. Never rewrite a filed
// request or promote a consumer that joined later into the launch.
func (w *RunWork) RestoreReplacement() error {
	if w.Generation <= 1 || len(w.Source.Execution.GetConsumers()) <= 1 || len(w.Owners) == 0 {
		return nil
	}
	set, err := w.registeredSource(w.Source)
	if err != nil {
		return err
	}
	if len(set.Execution.Consumers) < len(w.Source.Execution.Consumers) {
		w.OriginalConsumers = w.Source.Execution.Consumers
		w.Source = set
	}
	return nil
}
