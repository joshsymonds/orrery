package enginehost

import (
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
)

const sshSampleSource = "ssh"

// machineHistoryMinutes is the window a request that gives neither minutes nor from and to reads: the last hour.
const machineHistoryMinutes = 60

// historyDay is a day, the unit the store's kept days are counted in.
const historyDay = 24 * time.Hour

// machineHistoryBuckets is how many equal buckets a window folds its readings into. A window has at most this many
// rows.
const machineHistoryBuckets = 60

// MachineHistory answers how a machine has done over a window. A heard host answers its readings folded into buckets of
// the window. SSH destinations include observations for the bound incarnation alongside run loads.
func (m *MachineReads) MachineHistory(
	ctx context.Context,
	req *v1.MachineHistoryRequest,
) (*v1.MachineHistoryResponse, error) {
	from, to, err := m.historyWindow(req)
	if err != nil {
		return nil, err
	}
	machine, err := m.boardMachine(req.GetMachine())
	if err != nil {
		return nil, err
	}
	if machine.Class != "" || machine.Sample.GetSource() == sshSampleSource {
		out, readErr := m.instanceHistory(ctx, machine, from, to)
		if readErr != nil {
			return nil, readErr
		}
		if sampleErr := m.addSamples(ctx, nil, req, out, true); sampleErr != nil {
			return nil, sampleErr
		}
		return out, nil
	}
	return m.hostHistory(ctx, machine.Name, from, to)
}

// instanceHistory keeps the run-only fallback for instances with no observation channel.
func (m *MachineReads) instanceHistory(
	ctx context.Context, machine grants.FleetBoardMachine, from, to time.Time,
) (*v1.MachineHistoryResponse, error) {
	runs, err := m.Store.InstanceRuns(ctx, machine.Name, from, to)
	if err != nil {
		return nil, fmt.Errorf("read the runs of instance %s: %w", machine.Name, err)
	}
	res := &v1.MachineHistoryResponse{
		Machine: machine.Name, FromMs: from.UnixMilli(), ToMs: to.UnixMilli(), BucketSeconds: bucketSeconds(from, to),
		RunLoads: runLoadsOf(runs),
		Note: fmt.Sprintf("%s is an instance of class %s, and no node runs on it, so it has no readings: "+
			"its run loads are all there is", machine.Name, machine.Class),
	}
	if reader, ok := m.Store.(interface {
		SampleWindow(context.Context, *fleetv1.FleetMachine, time.Time, time.Time) ([]*fleetv1.FleetSample, error)
	}); ok && m.Observations == nil && machine.Sample.GetSource() == sshSampleSource {
		samples, readErr := reader.SampleWindow(ctx, machine.Sample.Machine, from, to)
		if readErr != nil {
			return nil, fmt.Errorf("read remote machine history: %w", readErr)
		}
		res.Note = "remote observations for this incarnation; no node runs on the instance"
		res.Rows = remoteHistory(samples, from, to.Sub(from))
	}
	return res, nil
}

func remoteHistory(samples []*fleetv1.FleetSample, from time.Time, span time.Duration) []*v1.HistoryRow {
	buckets := make([]*v1.HistoryRow, machineHistoryBuckets)
	var rows []*v1.HistoryRow
	// SampleWindow returns observations sorted by receipt.
	for _, sample := range samples {
		if sample.Source != sshSampleSource {
			continue
		}
		i := bucketIndex(sample.Received.AsTime(), from, span)
		if buckets[i] == nil {
			buckets[i] = &v1.HistoryRow{
				FromMs: bucketEdge(from, span, i).UnixMilli(),
				ToMs:   bucketEdge(from, span, i+1).UnixMilli(),
			}
			rows = append(rows, buckets[i])
		}
		buckets[i].Samples++
		buckets[i].SamplesDetail = append(buckets[i].SamplesDetail, sample)
	}
	return rows
}

// hostHistory answers the history of the heard host named machine over [from, to]: its readings folded into buckets.
func (m *MachineReads) hostHistory(
	ctx context.Context,
	machine string,
	from, to time.Time,
) (*v1.MachineHistoryResponse, error) {
	healths, err := m.Store.HostHealthBetween(ctx, machine, from, to)
	if err != nil {
		return nil, fmt.Errorf("read the health of %s: %w", machine, err)
	}
	rows, gateUnknown, err := foldHealth(healths, from, to)
	if err != nil {
		return nil, fmt.Errorf("fold the health of %s: %w", machine, err)
	}
	return &v1.MachineHistoryResponse{
		Machine: machine, FromMs: from.UnixMilli(), ToMs: to.UnixMilli(), BucketSeconds: bucketSeconds(from, to),
		Rows: rows, Note: historyNote(machine, rows, gateUnknown),
	}, nil
}

// bucketSeconds returns the length of each bucket of the window [from, to], in seconds, rounded to the nearest.
func bucketSeconds(from, to time.Time) int64 {
	return int64(math.Round(to.Sub(from).Seconds() / machineHistoryBuckets))
}

// historyWindow returns the window req asks for, which ends at from and to, or at m.Now when to is not given. A request
// that gives minutes counts back that many minutes from its end, and one that gives neither from nor to counts back the
// last hour. It refuses a request that gives minutes with from or to, minutes below zero, a window that does not end
// after it starts, and a window that starts before the days the store keeps.
func (m *MachineReads) historyWindow(req *v1.MachineHistoryRequest) (time.Time, time.Time, error) {
	now := m.Now()
	minutes, fromMs, toMs := req.GetMinutes(), req.GetFromMs(), req.GetToMs()
	if minutes != 0 && (fromMs != 0 || toMs != 0) {
		return time.Time{}, time.Time{}, refuseEpic(connect.CodeInvalidArgument,
			"give minutes, or from and to, not both: minutes counts back from now")
	}
	if minutes < 0 {
		return time.Time{}, time.Time{}, refuseEpic(connect.CodeInvalidArgument, "minutes must not be negative")
	}
	keptMinutes := int64(store.EventRetention / time.Minute)
	if minutes > keptMinutes {
		return time.Time{}, time.Time{}, historyBeforeKept(now.Add(-time.Duration(minutes) * time.Minute))
	}
	to := now
	if toMs != 0 {
		to = time.UnixMilli(toMs)
	}
	back := machineHistoryMinutes
	if minutes != 0 {
		back = int(minutes)
	}
	from := to.Add(-time.Duration(back) * time.Minute)
	if fromMs != 0 {
		from = time.UnixMilli(fromMs)
	}
	if !to.After(from) {
		return time.Time{}, time.Time{}, refuseEpic(connect.CodeInvalidArgument,
			fmt.Sprintf("the window ends at %s, which is not after it starts at %s", to.Format(time.RFC3339),
				from.Format(time.RFC3339)))
	}
	if from.Before(now.Add(-store.EventRetention)) {
		return time.Time{}, time.Time{}, historyBeforeKept(from)
	}
	return from, to, nil
}

// historyBeforeKept is the refusal of a window that starts at from, before the days the store keeps. It names those days.
func historyBeforeKept(from time.Time) error {
	days := int(store.EventRetention / historyDay)
	return refuseEpic(connect.CodeInvalidArgument, fmt.Sprintf(
		"the window starts at %s, before the kept days: the store keeps %d days of host health",
		from.Format(time.RFC3339),
		days,
	))
}

// boardMachine returns the machine of the fleet's board named name. A name the board does not hold is refused, naming
// the machines the board holds.
func (m *MachineReads) boardMachine(name string) (grants.FleetBoardMachine, error) {
	machines := m.Broker.FleetBoard().Machines
	names := make([]string, 0, len(machines))
	for _, machine := range machines {
		if machine.Name == name {
			return machine, nil
		}
		names = append(names, machine.Name)
	}
	machineList := epicReasonNone
	if len(names) > 0 {
		machineList = strings.Join(names, ", ")
	}
	return grants.FleetBoardMachine{}, refuseEpic(connect.CodeInvalidArgument,
		fmt.Sprintf("unknown machine %q: the machines are %s", name, machineList))
}

// runLoadsOf returns the runs as the run loads a history answers with: each one's grant, argv, start and end, and the
// machine's load at its start and its end.
func runLoadsOf(runs []store.ProcessRun) []*v1.RunLoad {
	loads := make([]*v1.RunLoad, 0, len(runs))
	for _, run := range runs {
		load := &v1.RunLoad{
			Grant: run.Grant, Argv: safeArgv(run.Argv), StartedMs: run.Started.UnixMilli(),
			LoadStart: run.MachineLoadStart, LoadEnd: run.MachineLoadEnd,
		}
		if !run.Ended.IsZero() {
			load.EndedMs = run.Ended.UnixMilli()
		}
		loads = append(loads, load)
	}
	return loads
}

// historyBucket is the readings one bucket of a window holds: how many, and the spread of each value over them. The
// gate spread holds only the readings that had an earlier reading in the window to measure the gate slice's CPU from.
type historyBucket struct {
	details             []*fleetv1.FleetSample
	samples             int
	busy, mem, gateSpan spread
}

// spread accumulates the low, mean and high of the values it is given.
type spread struct {
	n              int
	low, high, sum float64
}

// add gives s the value v.
func (s *spread) add(value float64) {
	if s.n == 0 || value < s.low {
		s.low = value
	}
	if s.n == 0 || value > s.high {
		s.high = value
	}
	s.sum += value
	s.n++
}

// message returns s as a Spread, which is all zeros when s holds no value.
func (s *spread) message() *v1.Spread {
	if s.n == 0 {
		return &v1.Spread{}
	}
	return &v1.Spread{Low: s.low, Mean: s.sum / float64(s.n), High: s.high}
}

// An interval with only baseline or partial samples has no measured spread.
func (s *spread) measured() *v1.Spread {
	if s.n == 0 {
		return nil
	}
	return s.message()
}

func (b *historyBucket) addHealth(health *fleetv1.Health, received time.Time) {
	if sample := grants.HealthSample(health, received); sample != nil {
		b.details = append(b.details, sample)
	}
	if health.ReadingsUnread != "" {
		return
	}
	b.samples++
	readings := health.Readings
	if sample := readings.Sample; sample != nil {
		if sample.BusyCores != nil {
			b.busy.add(*sample.BusyCores)
		}
		if sample.UsedRamBytes != nil {
			b.mem.add(float64(*sample.UsedRamBytes))
		}
		return
	}
	b.busy.add(readings.GetBusyCpus())
	b.mem.add(float64(readings.GetMemTotal()) - float64(readings.GetMemAvailable()))
}

// foldHealth folds the health messages of a window, oldest first, into the machineHistoryBuckets equal buckets from to
// to and returns the buckets that hold a reading, oldest first. A message with no readings is left out, since its
// readings_unread says why it has none. gateUnknown reports whether a bucket that holds a reading has no gate slice
// CPU, since no earlier reading in the window gives one to change from. It returns an error when a message does not
// decode.
func foldHealth(healths []store.HostHealth, from, to time.Time) ([]*v1.HistoryRow, bool, error) {
	span := to.Sub(from)
	buckets := make([]historyBucket, machineHistoryBuckets)
	var prev *fleetv1.HostReadings
	var prevAt time.Time
	for _, row := range healths {
		health := &fleetv1.Health{}
		if err := proto.Unmarshal(row.Health, health); err != nil {
			return nil, false, fmt.Errorf("decode health received %s: %w", row.Received.Format(time.RFC3339), err)
		}
		readings := health.GetReadings()
		if readings == nil {
			continue
		}
		bucket := &buckets[bucketIndex(row.Received, from, span)]
		bucket.addHealth(health, row.Received)
		if health.ReadingsUnread != "" {
			continue
		}
		if prev != nil && sameGateBoot(prev.Sample, readings.Sample) {
			if cores, ok := gateCores(prev, prevAt, readings, row.HostTime); ok {
				bucket.gateSpan.add(cores)
			}
		}
		prev, prevAt = readings, row.HostTime
	}
	rows := make([]*v1.HistoryRow, 0, machineHistoryBuckets)
	gateUnknown := false
	for i, bucket := range buckets {
		if bucket.samples == 0 && len(bucket.details) == 0 {
			continue
		}
		if bucket.gateSpan.n == 0 {
			gateUnknown = true
		}
		rows = append(rows, &v1.HistoryRow{
			FromMs: bucketEdge(from, span, i).UnixMilli(), ToMs: bucketEdge(from, span, i+1).UnixMilli(),
			Samples: int64(bucket.samples), BusyCpus: bucket.busy.measured(), MemUsedBytes: bucket.mem.measured(),
			GateCpuCores: bucket.gateSpan.message(), SamplesDetail: bucket.details,
		})
	}
	return rows, gateUnknown, nil
}

// bucketIndex returns the bucket of a window from from over span that at falls in. A time outside the window falls in
// the first or the last bucket, since the store's seconds can put the window's edges a second off a reading.
func bucketIndex(at, from time.Time, span time.Duration) int {
	i := int(float64(at.Sub(from)) * machineHistoryBuckets / float64(span))
	return min(max(i, 0), machineHistoryBuckets-1)
}

// bucketEdge returns the edge of bucket i of a window from from over span: the start of bucket i, and the end of the
// last one when i is machineHistoryBuckets.
func bucketEdge(from time.Time, span time.Duration, i int) time.Time {
	return from.Add(time.Duration(float64(span) * float64(i) / machineHistoryBuckets))
}

func sameGateBoot(prev, cur *fleetv1.FleetSample) bool {
	if prev == nil && cur == nil {
		return true
	}
	return prev.GetBootId() != "" && prev.BootId == cur.GetBootId() && proto.Equal(prev.Machine, cur.Machine) &&
		prev.Source == cur.Source
}

// gateCores returns the gate slice's CPU in cores between two readings: the change in its cumulative CPU time over the
// host time between them. It reports false when the host's clock did not move on, or the cumulative time went back, as
// it does when the gate slice was made again, since the rate is then not known.
func gateCores(prev *fleetv1.HostReadings, prevAt time.Time, cur *fleetv1.HostReadings, at time.Time) (float64, bool) {
	seconds := at.Sub(prevAt).Seconds()
	if seconds <= 0 || cur.GetGateSliceCpuUsec() < prev.GetGateSliceCpuUsec() {
		return 0, false
	}
	usec := cur.GetGateSliceCpuUsec() - prev.GetGateSliceCpuUsec()
	return float64(usec) / 1e6 / seconds, true
}

// historyNote returns what the history of host could not show: that its window holds no readings, and that a bucket's
// gate slice CPU is 0 because no earlier reading in the window gives it. It is empty when the history shows all it was
// asked for.
func historyNote(host string, rows []*v1.HistoryRow, gateUnknown bool) string {
	var notes []string
	if len(rows) == 0 {
		notes = append(notes, fmt.Sprintf("%s sent no readings in the window", host))
	}
	if gateUnknown {
		notes = append(notes, "gate slice CPU is 0 in a bucket whose readings had no earlier reading in the window "+
			"to measure it from")
	}
	return strings.Join(notes, "; ")
}

func (m *MachineReads) signalHistory(
	ctx context.Context,
	scope SignalScope,
	query *v1.MachineHistoryRequest,
) (*v1.MachineHistoryResponse, error) {
	view, err := m.view(ctx, scope, query)
	if err != nil {
		return nil, err
	}
	if lookupErr := view.legacy(ctx, m.Store, query.GetGrant()); lookupErr != nil {
		return nil, lookupErr
	}
	rows, err := view.selectRows(query.GetRequest(), query.GetGrant(), query.GetMachine())
	if err != nil {
		return nil, err
	}
	if !scope.Fleet && len(rows) == 0 {
		return nil, signalDenied()
	}
	frozen := *m
	frozen.Now = func() time.Time { return view.page.at }
	from, to, err := frozen.historyWindow(query)
	if err != nil {
		return nil, err
	}
	name := query.GetMachine()
	index := slices.IndexFunc(view.cut.Machines, func(msg grants.FleetBoardMachine) bool { return msg.Name == name })
	if index < 0 {
		return nil, signalInvalid()
	}
	machine := view.cut.Machines[index]
	instance := machine.Class != "" || machine.Sample.GetSource() == sshSampleSource
	out := &v1.MachineHistoryResponse{Machine: name, FromMs: from.UnixMilli(), ToMs: to.UnixMilli()}
	if !instance && len(query.GetSignals()) == 0 {
		out, err = m.hostHistory(ctx, name, from, to)
		if err != nil {
			return nil, err
		}
	}
	if instance {
		if loadsErr := m.historyLoads(ctx, scope, query, rows, out, from, to); loadsErr != nil {
			return nil, loadsErr
		}
	}
	if samplesErr := m.addSamples(ctx, view, query, out, instance); samplesErr != nil {
		return nil, samplesErr
	}
	return view.historyPage(query.GetPart(), out)
}

func (view *signalView) historyPage(part string, out *v1.MachineHistoryResponse) (*v1.MachineHistoryResponse, error) {
	switch part {
	case "":
	case "samples":
		out.RunLoads = nil
	case runsPart:
		out.Rows = nil
		out.Details = nil
	case peaksPart:
		out.Rows = nil
		out.RunLoads = nil
	default:
		return nil, signalInvalid()
	}
	n := len(out.Rows)
	total := n + len(out.RunLoads)
	if part == peaksPart {
		total = len(out.Details)
	}
	bounds, err := view.page.bounds(total, commandMetricsCount, out)
	if err != nil {
		return nil, err
	}
	out.Page = bounds.result
	out.Rows = pageRows(out.Rows, bounds, 0)
	out.RunLoads = pageRows(out.RunLoads, bounds, n)
	if part == peaksPart {
		out.Details = pageRows(out.Details, bounds, 0)
	}
	return out, nil
}

func (m *MachineReads) addSamples(
	ctx context.Context,
	view *signalView,
	query *v1.MachineHistoryRequest,
	out *v1.MachineHistoryResponse,
	instance bool,
) error {
	paths, err := samplePaths(query.GetSignals())
	if err != nil {
		return err
	}
	obs, last, err := m.observation(ctx, view, out.GetMachine())
	if err != nil {
		return fmt.Errorf("read history observation: %w", err)
	}
	if !trustedSample(obs, out.GetMachine(), last, instance) {
		return nil
	}
	from, to := time.UnixMilli(out.GetFromMs()), time.UnixMilli(out.GetToMs()+1).Add(-time.Nanosecond)
	var samples []*fleetv1.FleetSample
	if st, ok := m.Store.(interface {
		SignalWindow(context.Context, *fleetv1.FleetMachine, time.Time, time.Time) ([]*fleetv1.FleetSample, error)
	}); ok {
		samples, err = st.SignalWindow(ctx, obs.Machine, from, to)
		if err != nil {
			return fmt.Errorf("sample history: %w", err)
		}
	}
	if !slices.ContainsFunc(
		samples,
		func(s *fleetv1.FleetSample) bool { return s.GetSampleId() == last.GetSampleId() },
	) {
		samples = append(samples, last)
	}
	peaks := map[string]float64{}
	var rows []*v1.HistoryRow
	for _, s := range samples {
		at := s.GetReceived().AsTime()
		if !trustedSample(obs, out.GetMachine(), s, instance) || at.Before(from) || at.After(to) {
			continue
		}
		sample := proto.CloneOf(s)
		if len(paths) != 0 {
			projectSample(sample, paths)
		}
		pressurePeaks(peaks, sample)
		rows = append(
			rows,
			&v1.HistoryRow{
				FromMs:        at.UnixMilli(),
				ToMs:          at.UnixMilli(),
				Samples:       1,
				SamplesDetail: []*fleetv1.FleetSample{sample},
			},
		)
	}
	if len(rows) != 0 {
		out.Rows = rows
		out.Note = ""
		out.BucketSeconds = 0
	}
	for _, key := range slices.Sorted(maps.Keys(peaks)) {
		out.Details = append(out.Details, &v1.SignalDetail{Kind: "peak", Key: key, Text: fmt.Sprint(peaks[key])})
	}
	return nil
}

func samplePaths(paths []string) (map[string][]string, error) {
	fields := (&fleetv1.FleetSample{}).ProtoReflect().Descriptor().Fields()
	selected := map[string][]string{}
	for _, path := range paths {
		name, sub, nested := strings.Cut(path, ".")
		field := fields.ByName(protoreflect.Name(name))
		if field == nil {
			return nil, signalInvalid()
		}
		if nested &&
			(field.Message() == nil || field.IsMap() || field.Message().Fields().ByName(protoreflect.Name(sub)) == nil) {
			return nil, signalInvalid()
		}
		selected[name] = append(selected[name], sub)
	}
	return selected, nil
}

func projectSample(s *fleetv1.FleetSample, paths map[string][]string) {
	msg := s.ProtoReflect()
	msg.Range(func(field protoreflect.FieldDescriptor, val protoreflect.Value) bool {
		name := string(field.Name())
		switch name {
		case "sample_id", "machine", "source", "boot_id", "observed", "received", "reset", "missing":
			return true
		}
		sub, ok := paths[name]
		switch {
		case !ok:
			msg.Clear(field)
		case slices.Contains(sub, ""):
		case field.IsList():
			for i := range val.List().Len() {
				selectMetric(val.List().Get(i).Message(), sub)
			}
		default:
			selectMetric(val.Message(), sub)
		}
		return true
	})
}

func selectMetric(msg protoreflect.Message, paths []string) {
	msg.Range(func(field protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
		if !slices.Contains(paths, string(field.Name())) && !strings.HasSuffix(string(field.Name()), "_id") {
			msg.Clear(field)
		}
		return true
	})
}

func pressurePeaks(peaks map[string]float64, s *fleetv1.FleetSample) {
	for name, p := range map[string]*fleetv1.FleetPressure{"cpu": s.GetCpu(), "memory": s.GetMemory(), "io": s.GetIo()} {
		p.ProtoReflect().Range(func(field protoreflect.FieldDescriptor, value protoreflect.Value) bool {
			key := name + "." + string(field.Name())
			peaks[key] = max(peaks[key], value.Float())
			return true
		})
	}
}

func (m *MachineReads) historyLoads(
	ctx context.Context,
	scope SignalScope,
	query *v1.MachineHistoryRequest,
	rows []*signalRow,
	out *v1.MachineHistoryResponse,
	from, to time.Time,
) error {
	name := query.GetMachine()

	runs, readErr := m.Store.InstanceRuns(ctx, name, from, to)
	if readErr != nil {
		return fmt.Errorf("history loads: %w", readErr)
	}
	runs = slices.DeleteFunc(runs, func(run store.ProcessRun) bool {
		return !scope.allows(run.Repository) ||
			(query.GetRequest() != "" || query.GetGrant() != "") &&
				!slices.ContainsFunc(rows, func(row *signalRow) bool { return row.entry.Grant == run.Grant })
	})
	out.RunLoads = runLoadsOf(runs)
	out.Note = "no authenticated instance readings in this window"
	return nil
}
