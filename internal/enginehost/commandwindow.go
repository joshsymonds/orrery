package enginehost

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

const fleetWindowScope = "fleet"

func commandWindowRequested(q *v1.RunEstimatesRequest) bool {
	return q.FromMs != nil || q.ToMs != nil || q.Machine != "" || q.Scope == fleetWindowScope
}

func commandWindow(
	ctx context.Context,
	st *store.Store,
	scope SignalScope,
	q *v1.RunEstimatesRequest,
) (*v1.RunEstimatesResponse, error) {
	from, to := q.GetFromMs(), q.GetToMs()
	if q.FromMs == nil || from < 0 || to <= from || to > math.MaxInt64/1000 || hasHistoryFilter(q) {
		return nil, signalInvalid()
	}
	sel := store.CommandSelection{Caller: scope.Session, From: from * 1000, To: to * 1000}
	switch q.Scope {
	case "", selfEstimateScope:
		if scope.Session == "" {
			return nil, signalDenied()
		}
	case fleetWindowScope:
		if !scope.Fleet {
			return nil, signalDenied()
		}
		sel.Fleet = true
	default:
		return nil, signalInvalid()
	}
	w := &v1.CommandWindow{FromMs: from, ToMs: to, Machine: q.Machine}
	err := st.CommandCharges(ctx, sel, func(a store.CommandCharge) error { return addCommandCharge(w, a) })
	if err != nil {
		return nil, fmt.Errorf("command accounting window: %w", err)
	}
	return &v1.RunEstimatesResponse{Window: w}, nil
}

// Use ledger time for containment. Holder wall is a duration on a different clock.
// No interpolation across the boundaries and no summing peaks.
func addCommandCharge(w *v1.CommandWindow, a store.CommandCharge) error {
	switch {
	case w.Machine != "" && a.Machine == "":
		w.UnknownMachine++
	case w.Machine != "" && a.Machine != w.Machine:
	case a.Completed == nil:
		w.Open++
	case a.Started < w.FromMs*1000 || *a.Completed > w.ToMs*1000 || *a.Completed < a.Started:
		w.Crossing++
	default:
		w.Included++
		r := a.Feedback.GetReadings()
		if r == nil {
			return nil
		}
		if r.WallUsec != nil {
			if err := sumMicros(&w.WallUsec, *r.WallUsec); err != nil {
				return err
			}
			w.WallMeasured++
		}
		if r.CpuUsec != nil {
			if err := sumMicros(&w.CpuUsec, *r.CpuUsec); err != nil {
				return err
			}
			w.CpuMeasured++
			rankConsumer(w, a)
		}
	}
	return nil
}

func sumMicros(total **int64, n int64) error {
	if *total == nil {
		*total = proto.Int64(0)
	}
	if n < 0 || n > math.MaxInt64-**total {
		return errors.New("invalid command duration total")
	}
	**total += n
	return nil
}

func rankConsumer(w *v1.CommandWindow, a store.CommandCharge) {
	const preview = 10
	row := &v1.CommandConsumer{
		AttemptId:     a.ID,
		Machine:       a.Machine,
		CpuUsec:       a.Feedback.Readings.GetCpuUsec(),
		Outcome:       a.Feedback.Outcome,
		Subscriptions: a.Subscriptions,
	}
	if actual := a.Feedback.Actual; actual != nil {
		row.RamBytes = actual.RamBytes
	}
	w.TopCpu = append(w.TopCpu, row)
	slices.SortFunc(w.TopCpu, func(a, b *v1.CommandConsumer) int {
		return cmp.Or(cmp.Compare(b.CpuUsec, a.CpuUsec), cmp.Compare(a.AttemptId, b.AttemptId))
	})
	if len(w.TopCpu) > preview {
		w.TopCpu = w.TopCpu[:preview]
	}
}

func hasHistoryFilter(q *v1.RunEstimatesRequest) bool {
	return proto.Size(q.Page) > 0 ||
		q.Request != "" || q.Grant != "" || q.Project != "" || q.Environment != "" || q.Workload != ""
}
