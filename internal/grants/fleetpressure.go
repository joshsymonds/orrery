package grants

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/store"
)

// destinationReading keeps the last known counter across a missing sample,
// without displaying the old count as a current measurement.
type destinationReading struct {
	signal fleet.Signal
	oom    *uint64
}

// A failed write must not advance the comparison point and swallow the edge.
func (b *Broker) observeLocked(ctx context.Context, signal fleet.Signal) ([]fleet.Lane, error) {
	if b.looks.closed {
		return nil, ErrClosed
	}
	if b.looks.signals == nil {
		if _, err := b.readLooks(ctx); err != nil {
			return nil, err
		}
	}
	if signal.Destination.GetMachineId() == "" || signal.Destination.GetIncarnation() == "" ||
		signal.Observed.IsZero() {
		return nil, fmt.Errorf(
			"fleet observation needs a destination, incarnation and time: %w",
			fleet.ErrRulingsUnavailable,
		)
	}
	prev := b.looks.signals[signal.Destination.GetMachineId()]
	if signal.Observed.Before(prev.signal.Observed) {
		return nil, nil
	}
	signal = cloneSignal(signal)
	cause, explanation := pressureEdges(prev, &signal)
	var lanes []fleet.Lane
	if cause != "" {
		var err error
		lanes, err = b.raiseLocked(ctx, fleet.Reason{
			Lane: fleet.Distress, Cause: cause, Explanation: explanation, Signal: &signal,
		})
		if err != nil {
			return nil, err
		}
	}
	b.looks.remember(signal)
	return lanes, nil
}

// Reuse the last judged board as the comparison point even after its reasons
// were acknowledged. Unjudged signals can be newer. Neither is a fresh probe.
func (b *Broker) restoreSignals(ctx context.Context, state store.FleetRestore) error {
	var latest store.FleetDecision
	for i := range state.Decisions {
		decision := &state.Decisions[i]
		if decision.Batch.Snapshot.ID != "" && !decision.Decided.Before(latest.Decided) {
			latest = *decision
		}
	}
	var board fleet.BoardPage
	if id := latest.Batch.Snapshot.ID; id != "" {
		var err error
		board, err = b.rulings.Journal.ReadFleetSnapshot(ctx, id)
		if err != nil {
			return fmt.Errorf("read judged fleet signals: %w", err)
		}
	}
	b.looks.signals = make(map[string]destinationReading)
	for _, row := range board.Reasons {
		if row.Signal != nil {
			b.looks.remember(*row.Signal)
		}
	}
	for _, signal := range board.Signals {
		b.looks.remember(signal)
	}
	for _, row := range state.Pending {
		if row.Signal != nil {
			b.looks.remember(*row.Signal)
		}
	}
	return nil
}

func (l *fleetLooks) remember(signal fleet.Signal) {
	id := signal.Destination.GetMachineId()
	prev := l.signals[id]
	if id == "" || signal.Observed.Before(prev.signal.Observed) {
		return
	}
	reading := destinationReading{signal: cloneSignal(signal)}
	reading.oom = reading.signal.OOMCount
	if reading.oom == nil && sameBoot(prev.signal, signal) && !namesField(signal.Reset, "OOM") {
		reading.oom = prev.oom
	}
	l.signals[id] = reading
}

// FleetSignals returns the latest samples, including quiet samples and gaps,
// for the redacted board. Reason.Signal remains pinned to the triggering edge.
func (b *Broker) FleetSignals() []fleet.Signal {
	b.looks.mu.Lock()
	defer b.looks.mu.Unlock()
	out := make([]fleet.Signal, 0, len(b.looks.signals))
	for _, id := range slices.Sorted(maps.Keys(b.looks.signals)) {
		out = append(out, cloneSignal(b.looks.signals[id].signal))
	}
	return out
}

func sameBoot(a, b fleet.Signal) bool {
	return b.BootID != "" && a.BootID == b.BootID && a.Destination.GetIncarnation() == b.Destination.GetIncarnation()
}

func namesField(fields []string, name string) bool {
	return slices.ContainsFunc(fields, func(field string) bool { return strings.EqualFold(field, name) })
}

// Compare each dimension to its own most recent measured passing window,
// not to the largest value ever seen on the destination. Keep all the supplied
// windows for judgment. Without a reference, report direction, not a verdict.
type pressureReport struct {
	changes, evidence []string
}

func pressureEdges(prev destinationReading, signal *fleet.Signal) (string, string) {
	var report pressureReport
	if prev.signal.Destination.GetIncarnation() != signal.Destination.GetIncarnation() ||
		prev.signal.BootID != signal.BootID {
		if prev.signal.Destination != nil {
			signal.Reset = append(signal.Reset, "boot/incarnation")
		}
		prev = destinationReading{}
	}
	compareReading(&report, prev.signal, signal, "CPU", func(p fleet.Pressure) *float64 { return p.CPUFraction })
	compareReading(&report, prev.signal, signal, "memory", func(p fleet.Pressure) *int64 { return p.MemoryBytes })
	compareReading(&report, prev.signal, signal, "IO", func(p fleet.Pressure) *float64 { return p.IOFraction })
	compareReading(&report, prev.signal, signal, "GPU", func(p fleet.Pressure) *float64 { return p.GPUFraction })
	compareReading(&report, prev.signal, signal, "VRAM", func(p fleet.Pressure) *int64 { return p.VRAMBytes })
	if sameBoot(prev.signal, *signal) && prev.oom != nil && signal.OOMCount != nil && !namesField(signal.Reset, "OOM") {
		switch {
		case *signal.OOMCount < *prev.oom:
			signal.Reset = append(signal.Reset, "OOM")
		case *signal.OOMCount > *prev.oom:
			report.changes = append(report.changes, fmt.Sprintf("OOM +%d", *signal.OOMCount-*prev.oom))
		}
	}
	return strings.Join(report.changes, ", "), strings.Join(report.evidence, "; ")
}

func passingWindow[T float64 | int64](
	signal fleet.Signal,
	name string,
	get func(fleet.Pressure) *T,
) *fleet.PassingWindow {
	var latest *fleet.PassingWindow
	for i := range signal.Successful {
		window := &signal.Successful[i]
		if window.Runs <= 0 || window.End.IsZero() || window.End.After(signal.Observed) ||
			window.Start.After(window.End) ||
			namesField(window.Missing, name) {
			continue
		}
		low, high := get(window.Low), get(window.High)
		if high == nil || (low != nil && *high < *low) {
			continue
		}
		if latest == nil || latest.End.Before(window.End) {
			latest = window
		}
	}
	return latest
}

func compareReading[T float64 | int64](
	report *pressureReport, prev fleet.Signal, signal *fleet.Signal, name string, get func(fleet.Pressure) *T,
) {
	cur, last := get(signal.Pressure), get(prev.Pressure)
	window := passingWindow(*signal, name, get)
	if window == nil {
		signal.Missing = append(signal.Missing, name+" history")
		report.evidence = append(report.evidence, name+" missing history")
	} else {
		low := "unknown"
		if v := get(window.Low); v != nil {
			low = fmt.Sprint(*v)
		}
		report.evidence = append(
			report.evidence,
			fmt.Sprintf(
				"%s passing %s..%v source=%s runs=%d age=%s confidence=%s",
				name,
				low,
				*get(window.High),
				window.Source,
				window.Runs,
				signal.Observed.Sub(window.End),
				window.Confidence,
			),
		)
	}
	if cur == nil && !namesField(signal.Missing, name) {
		signal.Missing = append(signal.Missing, name)
	}
	if namesField(signal.Reset, name) {
		return
	}
	change := readingEdge(last, cur, passingWindow(prev, name, get), window, get, !prev.Observed.IsZero())
	if change != "" {
		report.changes = append(report.changes, name+" "+change)
	}
}

func readingEdge[T float64 | int64](
	last, cur *T, prior, window *fleet.PassingWindow, get func(fleet.Pressure) *T, observed bool,
) string {
	if cur == nil {
		if last != nil {
			return "reading missing"
		}
		return ""
	}
	above := window != nil && *cur > *get(window.High)
	wasAbove := last != nil && prior != nil && *last > *get(prior.High)
	if above && !wasAbove {
		return "above passing"
	}
	if last == nil {
		if observed {
			return "reading available"
		}
		return ""
	}
	return pressureTrend(*last, *cur, above, wasAbove, window != nil, prior != nil)
}

func pressureTrend[T float64 | int64](last, cur T, above, wasAbove, history, hadHistory bool) string {
	switch {
	case history && !above && wasAbove:
		return "relief"
	case (above || !history) && cur > last:
		return "rising"
	case (above || !history) && cur < last:
		return "relief"
	case history != hadHistory:
		return "history changed"
	default:
		return ""
	}
}

func cloneSignal(signal fleet.Signal) fleet.Signal {
	signal.Destination = proto.CloneOf(signal.Destination)
	signal.OOMCount, signal.NetworkBytes = cloneReading(signal.OOMCount), cloneReading(signal.NetworkBytes)
	signal.Missing, signal.Reset = slices.Clone(signal.Missing), slices.Clone(signal.Reset)
	signal.Pressure = clonePressure(signal.Pressure)
	signal.Successful = slices.Clone(signal.Successful)
	for i := range signal.Successful {
		window := &signal.Successful[i]
		window.Low, window.High, window.Missing = clonePressure(
			window.Low,
		), clonePressure(
			window.High,
		), slices.Clone(
			window.Missing,
		)
	}
	signal.Processes = slices.Clone(signal.Processes)
	for i := range signal.Processes {
		p := &signal.Processes[i]
		p.Attempt.Machine = proto.CloneOf(p.Attempt.Machine)
		p.Evidence = slices.Clone(p.Evidence)
		for j, ref := range p.Evidence {
			p.Evidence[j] = proto.CloneOf(ref)
		}
	}
	return signal
}

func clonePressure(p fleet.Pressure) fleet.Pressure {
	return fleet.Pressure{
		CPUFraction: cloneReading(p.CPUFraction), IOFraction: cloneReading(p.IOFraction),
		GPUFraction: cloneReading(p.GPUFraction), MemoryBytes: cloneReading(p.MemoryBytes),
		VRAMBytes: cloneReading(p.VRAMBytes),
	}
}

func cloneReading[T float64 | int64 | uint64](v *T) *T {
	if v == nil {
		return nil
	}
	return new(*v)
}
