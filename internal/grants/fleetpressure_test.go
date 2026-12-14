package grants

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

func (rig *incidentRig) observe(signal fleet.Signal) {
	rig.t.Helper()
	signal.Observed = rig.clock.Now()
	if err := rig.broker.Observe(rig.t.Context(), signal); err != nil {
		rig.t.Fatal(err)
	}
}

func pressureSample() fleet.Signal {
	return fleet.Signal{Destination: &fleetv1.FleetMachine{MachineId: "peer", Incarnation: "instance-a"}, BootID: "a"}
}

func TestFleetR6_PressureEnvelope(t *testing.T) {
	for _, dim := range []struct {
		name    string
		reading func(float64) fleet.Pressure
	}{
		{"CPU", func(v float64) fleet.Pressure { return fleet.Pressure{CPUFraction: &v} }},
		{"memory", func(v float64) fleet.Pressure { return fleet.Pressure{MemoryBytes: new(int64(v * 1000))} }},
		{"IO", func(v float64) fleet.Pressure { return fleet.Pressure{IOFraction: &v} }},
		{"GPU", func(v float64) fleet.Pressure { return fleet.Pressure{GPUFraction: &v} }},
		{"VRAM", func(v float64) fleet.Pressure { return fleet.Pressure{VRAMBytes: new(int64(v * 1000))} }},
	} {
		t.Run(dim.name, func(t *testing.T) {
			rig := newIncidentRig(t)
			signal := pressureSample()
			now := rig.clock.Now()
			signal.Successful = []fleet.PassingWindow{
				{
					Source:     "recent runs",
					Confidence: "measured",
					Runs:       3,
					Start:      now.Add(-time.Hour),
					End:        now.Add(-time.Minute),
					Low:        dim.reading(.1),
					High:       dim.reading(.4),
				},
				{Source: "older peak", End: now.Add(-time.Hour), Runs: 1, High: dim.reading(.95)},
			}
			signal.Pressure = dim.reading(.3)
			rig.observe(signal)
			rig.check("empty queue baseline .3, passing [.1,.4], older peak .95 (bytes x1000)", 0)
			rig.clock.advance(time.Minute)
			signal.Pressure = dim.reading(.5)
			rig.observe(signal)
			rows := rig.check("empty queue .5", 1, dim.name+" above passing")
			row := rows[0]
			t.Logf("baseline evidence: %s", row.Explanation)
			if row.Signal.Destination.GetMachineId() != "peer" || row.Lane != fleet.Distress ||
				!strings.Contains(row.Explanation, dim.name+" passing ") ||
				!strings.Contains(row.Explanation, "source=recent runs runs=3 age=2m0s confidence=measured") {
				t.Fatalf("lost destination or passing evidence: %+v", row)
			}
			rig.broker.Close()
			rig.open(nil)
			rig.pending()
			rig.clock.advance(time.Minute)
			rig.observe(signal)
			restored := rig.check("restart: pending distress once, sustained .5", 2, dim.name+" above passing")
			if restored[0].ID != row.ID {
				t.Fatal("restart replaced the incident")
			}
			rig.decide(restored)
			rig.broker.Close()
			rig.open(nil)
			rig.clock.advance(time.Minute)
			rig.observe(signal)
			rig.check("restart after ack: unchanged .5", 2)
			signal.Pressure = dim.reading(.3)
			rig.clock.advance(time.Minute)
			rig.observe(signal)
			rig.check("eased .3", 3, dim.name+" relief")
		})
		t.Run(dim.name+"-missing", func(t *testing.T) {
			rig := newIncidentRig(t)
			signal := pressureSample()
			signal.Pressure = dim.reading(.1)
			rig.observe(signal)
			rig.check("no history first .1", 0)
			rig.clock.advance(time.Second)
			signal.Pressure = dim.reading(.2)
			rig.observe(signal)
			rows := rig.check("no history .2", 1, dim.name+" rising")
			t.Logf("missing evidence: %s", rows[0].Explanation)
			if !slices.Contains(rows[0].Signal.Missing, dim.name+" history") ||
				!strings.Contains(rows[0].Explanation, dim.name+" missing history") {
				t.Fatal("unknown history hidden")
			}
		})
	}
	t.Run("counters", checkPressureCounters)
}

func checkPressureCounters(t *testing.T) {
	rig := newIncidentRig(t)
	signal := pressureSample()
	count, network := uint64(11), uint64(10)
	signal.OOMCount, signal.NetworkBytes = &count, &network
	rig.observe(signal)
	rig.check("first OOM=11", 0)
	rig.clock.advance(time.Second)
	network = 100000
	rig.observe(signal)
	rig.check("network alone", 0)
	rig.clock.advance(time.Second)
	count = 2
	rig.observe(signal)
	rig.check("OOM counter reset 11->2", 0)
	samples := rig.broker.FleetSignals()
	if len(samples) != 1 || !slices.Contains(samples[0].Reset, "OOM") || *samples[0].NetworkBytes != network {
		t.Fatalf("reset or quiet observation hidden: %+v", samples)
	}
	*samples[0].OOMCount = 200
	rig.clock.advance(time.Second)
	count = 5
	rig.journal.refuse = true
	signal.Observed = rig.clock.Now()
	if err := rig.broker.Observe(t.Context(), signal); !errors.Is(err, fleet.ErrRulingsUnavailable) {
		t.Fatalf("write failure: %v", err)
	}
	rig.check("write refused: edge not delivered", 0)
	rig.journal.refuse = false
	rig.observe(signal)
	rows := rig.check("same boot OOM 2->5", 1, "OOM +3")
	rig.decide(rows)
	rig.clock.advance(time.Second)
	signal.BootID, count = "b", 10
	rig.observe(signal)
	rig.check("new boot OOM=10", 1)
	rig.clock.advance(time.Second)
	signal.Destination.Incarnation, count = "instance-b", 12
	rig.observe(signal)
	rig.check("new incarnation OOM=12", 1)
	rig.clock.advance(time.Second)
	signal.OOMCount = nil
	rig.observe(signal)
	rig.check("counter missing not zero", 1)
	rig.clock.advance(time.Second)
	count++
	signal.OOMCount = &count
	rig.observe(signal)
	rig.check("increment across gap", 2, "OOM +1")
}
