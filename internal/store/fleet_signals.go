package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	gomaps "maps"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

var _ fleet.SampleSink = (*Store)(nil)

// nodeSample stamps only the additive extension. The inbox also accepts opaque
// legacy records: don't decode and rewrite them just to create an index.
func nodeSample(host string, received time.Time, data []byte) ([]byte, *fleetv1.FleetSample, error) {
	msg := new(fleetv1.Health)
	// Opaque rows predate Health and remain byte-for-byte readable.
	decoded := proto.Unmarshal(data, msg) == nil
	if !decoded || msg.GetReadings().GetSample() == nil {
		return data, nil, nil
	}
	sample := msg.Readings.Sample
	if sample.Machine.GetMachineId() == "" || sample.Source != "node" {
		return nil, nil, errors.New("health requires a named node observation")
	}
	// A remote node knows its OS hostname, not the controller's hosts.toml
	// alias. Only the authenticated relay peer can select the ledger machine.
	sample.Machine.MachineId = host
	sample.Received = timestamppb.New(received)
	stamped, err := proto.Marshal(msg)
	if err != nil {
		return nil, nil, fmt.Errorf("stamp node sample: %w", err)
	}
	return stamped, sample, nil
}

// SaveSample stores a remote observation, or binds an observation to an existing
// health message. A replay cannot move the original observation or receipt.
func (s *Store) SaveSample(ctx context.Context, sample *fleetv1.FleetSample, healthID *int64) error {
	return s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		if healthID != nil {
			var data []byte
			if err := db.QueryRowContext(ctx, "SELECT health FROM host_health WHERE id=?", *healthID).
				Scan(&data); err != nil {
				return fmt.Errorf("load indexed health: %w", err)
			}
			msg := new(fleetv1.Health)
			if err := proto.Unmarshal(data, msg); err != nil {
				return fmt.Errorf("decode indexed health: %w", err)
			}
			if !proto.Equal(sample, msg.GetReadings().GetSample()) {
				return errors.New("indexed sample differs from health")
			}
		}
		return insertSample(ctx, sqlcgen.New(db), sample, healthID)
	})
}

func insertSample(ctx context.Context, queries *sqlcgen.Queries, sample *fleetv1.FleetSample, healthID *int64) error {
	machine := sample.GetMachine()
	if machine.GetMachineId() == "" || machine.GetIncarnation() == "" || sample.SampleId == "" || sample.Source == "" ||
		!sample.Received.IsValid() ||
		!sample.Observed.IsValid() ||
		(sample.Source == "node") != (healthID != nil) {
		return errors.New("incomplete destination sample or wrong storage path")
	}
	row := sqlcgen.InsertSignalSampleParams{
		SampleID:    sample.SampleId,
		MachineID:   machine.MachineId,
		Incarnation: machine.Incarnation,
		Source:      sample.Source,
		BootID: sql.NullString{
			String: sample.BootId,
			Valid:  sample.BootId != "",
		},
		ReceivedUsec: sample.Received.AsTime().UnixMicro(),
		ObservedUsec: sql.NullInt64{Int64: sample.Observed.AsTime().UnixMicro(), Valid: true},
	}
	if healthID != nil {
		row.HealthID = sql.NullInt64{Int64: *healthID, Valid: true}
	} else {
		data, err := proto.Marshal(sample)
		if err != nil {
			return fmt.Errorf("encode destination sample: %w", err)
		}
		row.SamplePb = data
	}
	old, err := queries.GetSignalSample(ctx, row.SampleID)
	if err == nil {
		return checkReplay(old, row, sample)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("find destination sample: %w", err)
	}
	if err = queries.InsertSignalSample(ctx, row); err != nil {
		return fmt.Errorf("index destination sample: %w", err)
	}
	return nil
}

func checkReplay(old sqlcgen.SignalSample, row sqlcgen.InsertSignalSampleParams, sample *fleetv1.FleetSample) error {
	if old.HealthID.Valid && old.HealthID == row.HealthID {
		return nil
	}
	if !old.HealthID.Valid && !row.HealthID.Valid {
		stored := new(fleetv1.FleetSample)
		if err := proto.Unmarshal(old.SamplePb, stored); err != nil {
			return fmt.Errorf("decode previous sample: %w", err)
		}
		if proto.Equal(stored, sample) {
			return nil
		}
	}
	return errors.New("destination sample id already bound")
}

// SampleWindow reads one machine incarnation in controller receipt order.
func (s *Store) SampleWindow(
	ctx context.Context,
	machine *fleetv1.FleetMachine,
	from, to time.Time,
) ([]*fleetv1.FleetSample, error) {
	rows, err := sqlcgen.New(s.read).
		ListSignalWindow(ctx, sqlcgen.ListSignalWindowParams{MachineID: machine.GetMachineId(), Incarnation: machine.GetIncarnation(), ReceivedUsec: from.UnixMicro(), ReceivedUsec_2: to.UnixMicro()})
	if err != nil {
		return nil, fmt.Errorf("read destination window: %w", err)
	}
	samples := make([]*fleetv1.FleetSample, 0, len(rows))
	for _, row := range rows {
		sample, decodeErr := decodeSample(row.Health, row.SamplePb)
		if decodeErr != nil {
			return nil, decodeErr
		}
		samples = append(samples, sample)
	}
	return samples, nil
}

func decodeSample(health, data []byte) (*fleetv1.FleetSample, error) {
	if health != nil {
		msg := new(fleetv1.Health)
		if err := proto.Unmarshal(health, msg); err != nil {
			return nil, fmt.Errorf("decode sampled health: %w", err)
		}
		if msg.GetReadings().GetSample() == nil {
			return nil, errors.New("missing indexed health sample")
		}
		return msg.Readings.Sample, nil
	}
	sample := new(fleetv1.FleetSample)
	if err := proto.Unmarshal(data, sample); err != nil {
		return nil, fmt.Errorf("decode destination sample: %w", err)
	}
	return sample, nil
}

func validateWindow(key fleet.AttemptKey, r *fleetv1.FleetReadings) error {
	if key.AttemptID == "" || key.AttemptID != r.GetAttemptId() || r.Machine.GetMachineId() == "" ||
		r.Machine.GetIncarnation() == "" ||
		!r.ExecutionStart.IsValid() ||
		!r.ExecutionEnd.IsValid() {
		return errors.New("unbound execution interval")
	}
	return nil
}

// DestinationMax populates just the destination part of this attempt's readings.
// Both endpoints and samples are on the destination clock. Delivery delay must
// neither import a transfer peak nor hide an observation that arrived late.
func (s *Store) DestinationMax(ctx context.Context, key fleet.AttemptKey, readings *fleetv1.FleetReadings) (err error) {
	if windowErr := validateWindow(key, readings); windowErr != nil {
		return windowErr
	}
	start, end := readings.ExecutionStart.AsTime(), readings.ExecutionEnd.AsTime()
	if !end.After(start) {
		return errors.New("nonpositive execution interval")
	}
	rows, err := s.read.QueryContext(
		ctx,
		`SELECT h.health,s.sample_pb FROM signal_samples s LEFT JOIN host_health h ON h.id=s.health_id
 WHERE s.machine_id=? AND s.incarnation=? AND s.observed_usec BETWEEN ? AND ? ORDER BY s.observed_usec,s.sample_id`,
		readings.Machine.MachineId,
		readings.Machine.Incarnation,
		start.UnixMicro(),
		end.UnixMicro(),
	)
	if err != nil {
		return fmt.Errorf("read execution observations: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	var peak *fleetv1.FleetSample
	for rows.Next() {
		var health, data []byte
		if err = rows.Scan(&health, &data); err != nil {
			return fmt.Errorf("read execution sample: %w", err)
		}
		sample, decodeErr := decodeSample(health, data)
		if decodeErr != nil {
			return decodeErr
		}
		at := sample.Observed.AsTime()
		if at.Before(start) || at.After(end) || !matchesBoot(readings, sample) {
			continue
		}
		if peak == nil {
			peak = &fleetv1.FleetSample{
				Machine: sample.Machine,
				Source:  sample.Source,
				BootId:  sample.BootId,
				Missing: make(map[string]string),
			}
		}
		if peak.BootId != sample.BootId || peak.Source != sample.Source {
			return errors.New("execution spans incompatible observations")
		}
		excludeTransferRates(sample, at.Sub(start))
		addPeak(peak, sample)
	}
	if err = rows.Err(); err != nil {
		return fmt.Errorf("iterate execution samples: %w", err)
	}
	readings.DestinationMax = peak
	return nil
}

func matchesBoot(readings *fleetv1.FleetReadings, sample *fleetv1.FleetSample) bool {
	boot := readings.Scope.GetBootId()
	return boot == "" || boot == sample.BootId
}

// The first observation can fall inside execution while its deltas still
// include transfer. Keep instantaneous readings, but not those deltas.
func excludeTransferRates(sample *fleetv1.FleetSample, elapsed time.Duration) {
	if sample.GetIntervalUsec() <= elapsed.Microseconds() {
		return
	}
	sample.BusyCores = nil
	for _, link := range sample.Network {
		link.RxBytesPerSecond = nil
		link.TxBytesPerSecond = nil
		link.RetransmitsPerSecond = nil
	}
}

func maximize[T int64 | float64 | uint64](dst **T, v *T) {
	if v != nil && (*dst == nil || *v > **dst) {
		*dst = v
	}
}

func pressureMax(dst **fleetv1.FleetPressure, pressure *fleetv1.FleetPressure) {
	if pressure == nil {
		return
	}
	if *dst == nil {
		*dst = new(fleetv1.FleetPressure)
	}
	maximize(&(*dst).SomeAvg10, pressure.SomeAvg10)
	maximize(&(*dst).SomeAvg60, pressure.SomeAvg60)
	maximize(&(*dst).FullAvg10, pressure.FullAvg10)
	maximize(&(*dst).FullAvg60, pressure.FullAvg60)
}

func addPeak(dst, sample *fleetv1.FleetSample) {
	dst.Observed, dst.Received = sample.Observed, sample.Received
	gomaps.Copy(dst.Missing, sample.Missing)
	for _, key := range sample.Reset_ {
		if !slices.Contains(dst.Reset_, key) {
			dst.Reset_ = append(dst.Reset_, key)
		}
	}
	pressureMax(&dst.Cpu, sample.Cpu)
	pressureMax(&dst.Memory, sample.Memory)
	pressureMax(&dst.Io, sample.Io)
	maximize(&dst.BusyCores, sample.BusyCores)
	maximize(&dst.UsedRamBytes, sample.UsedRamBytes)
	maximize(&dst.OomKills, sample.OomKills)
	if sample.AvailableRamBytes != nil &&
		(dst.AvailableRamBytes == nil || *dst.AvailableRamBytes > *sample.AvailableRamBytes) {
		dst.AvailableRamBytes = sample.AvailableRamBytes
	}
	for _, device := range sample.Devices {
		i := slices.IndexFunc(
			dst.Devices,
			func(old *fleetv1.FleetDeviceUsage) bool {
				return old.DeviceId == device.DeviceId && old.HeapId == device.HeapId
			},
		)
		if i < 0 {
			dst.Devices = append(dst.Devices, device)
			continue
		}
		maximize(&dst.Devices[i].Utilization, device.Utilization)
		maximize(&dst.Devices[i].VramBytes, device.VramBytes)
	}
	for _, link := range sample.Network {
		i := slices.IndexFunc(
			dst.Network,
			func(old *fleetv1.FleetNetwork) bool { return old.InterfaceId == link.InterfaceId },
		)
		if i < 0 {
			dst.Network = append(dst.Network, link)
			continue
		}
		old := dst.Network[i]
		maximize(&old.RxBytesPerSecond, link.RxBytesPerSecond)
		maximize(&old.TxBytesPerSecond, link.TxBytesPerSecond)
		maximize(&old.RetransmitsPerSecond, link.RetransmitsPerSecond)
		maximize(&old.RxBytes, link.RxBytes)
		maximize(&old.TxBytes, link.TxBytes)
		maximize(&old.Retransmits, link.Retransmits)
	}
}
