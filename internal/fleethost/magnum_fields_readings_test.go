package fleethost_test

import (
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// magnumReading is an invented reading of a host, taken at the unix seconds at, with its cpu busy at busy percent.
func magnumReading(at int64, busy float64) *orreryv1.HostRecentReading {
	return &orreryv1.HostRecentReading{
		At:     at,
		Cpu:    &orreryv1.HostCpu{BusyPercent: busy},
		Memory: &orreryv1.HostMemory{Percent: 48, TotalBytes: 16 << 30, AvailableBytes: 8 << 30},
		Disk:   &orreryv1.HostDisk{UsedPercent: 71, ReadBytesPerSec: 6000, WriteBytesPerSec: 2000000},
		Net:    &orreryv1.HostNet{RxBytesPerSec: 1000000, TxBytesPerSec: 298000},
	}
}

// previousHostReadings is the descriptor of fleet.v1.HostReadings as the previous release had it: this release's
// descriptor with the fields it adds, 11 to 13, and the messages they name taken out. A decoder built from it knows
// only the previous release's fields.
func previousHostReadings(t *testing.T) protoreflect.MessageDescriptor {
	t.Helper()
	fdp := protodesc.ToFileDescriptorProto(fleetv1.File_orrery_fleet_v1_fleet_proto)
	added := []string{"HostCpu", "HostDisk", "HostNet"}
	fdp.MessageType = slices.DeleteFunc(fdp.MessageType, func(m *descriptorpb.DescriptorProto) bool {
		return slices.Contains(added, m.GetName())
	})
	for _, m := range fdp.MessageType {
		if m.GetName() == "HostReadings" {
			m.Field = slices.DeleteFunc(m.Field, func(f *descriptorpb.FieldDescriptorProto) bool {
				return f.GetNumber() >= 11
			})
		}
	}
	fd, err := protodesc.NewFile(fdp, protoregistry.GlobalFiles)
	if err != nil {
		t.Fatalf("previous fleet.proto descriptor: %v", err)
	}
	md := fd.Messages().ByName("HostReadings")
	if md == nil {
		t.Fatal("previous fleet.proto descriptor has no HostReadings")
	}
	for _, n := range []protoreflect.FieldNumber{11, 12, 13} {
		if md.Fields().ByNumber(n) != nil {
			t.Fatalf("previous HostReadings still has field %d", n)
		}
	}
	return md
}

// TestMagnumFieldsHostReadings shows that the readings fields Magnum draws round-trip, and that a node and a
// controller of the previous release still exchange readings, each reading what it knows. It uses invented readings
// and no clock.
func TestMagnumFieldsHostReadings(t *testing.T) {
	t.Run("HostReadings cpu, disk and net round-trip", func(t *testing.T) {
		in := &fleetv1.HostReadings{
			LoadPercent:   42.5,
			MemoryPercent: 61.25,
			MemTotal:      16 << 30,
			MemAvailable:  6 << 30,
			Cpus:          8,
			Cpu:           &fleetv1.HostCpu{BusyPercent: 37.5},
			Disk:          &fleetv1.HostDisk{UsedPercent: 49, ReadBytesPerSec: 6000, WriteBytesPerSec: 2000000},
			Net:           &fleetv1.HostNet{RxBytesPerSec: 1000000, TxBytesPerSec: 298000},
		}
		b, err := proto.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		var out fleetv1.HostReadings
		if err := proto.Unmarshal(b, &out); err != nil {
			t.Fatal(err)
		}
		if !proto.Equal(in, &out) {
			t.Errorf("HostReadings after a round trip = %v, want %v", &out, in)
		}
	})

	t.Run("HostEntry cpu, memory, disk, net and recent readings round-trip", func(t *testing.T) {
		heard := time.Date(2026, time.December, 7, 9, 0, 5, 0, time.UTC).Unix()
		in := &orreryv1.HostEntry{
			Name:          "harbor",
			LoadPercent:   120,
			MemoryPercent: 48,
			Reachable:     true,
			Heard:         heard,
			Cpu:           &orreryv1.HostCpu{BusyPercent: 96},
			Memory:        &orreryv1.HostMemory{Percent: 48, TotalBytes: 16 << 30, AvailableBytes: 8 << 30},
			Disk:          &orreryv1.HostDisk{UsedPercent: 71, ReadBytesPerSec: 6000, WriteBytesPerSec: 2000000},
			Net:           &orreryv1.HostNet{RxBytesPerSec: 1000000, TxBytesPerSec: 298000},
			Recent: []*orreryv1.HostRecentReading{
				magnumReading(heard-5, 90),
				magnumReading(heard, 96),
			},
		}

		b, err := proto.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		var fromWire orreryv1.HostEntry
		if err := proto.Unmarshal(b, &fromWire); err != nil {
			t.Fatal(err)
		}
		if !proto.Equal(in, &fromWire) {
			t.Errorf("HostEntry after a wire round trip = %v, want %v", &fromWire, in)
		}

		j, err := protojson.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		var fromJSON orreryv1.HostEntry
		if err := protojson.Unmarshal(j, &fromJSON); err != nil {
			t.Fatal(err)
		}
		if !proto.Equal(in, &fromJSON) {
			t.Errorf("HostEntry after a JSON round trip = %v, want %v", &fromJSON, in)
		}
	})

	t.Run("a previous release's reading decodes on the new controller", func(t *testing.T) {
		// The previous release's node encodes its readings without cpu, disk or net.
		node := dynamicpb.NewMessage(previousHostReadings(t))
		if err := protojson.Unmarshal([]byte(`{"loadPercent": 42.5, "memoryPercent": 61.25, `+
			`"memTotal": "17179869184", "memAvailable": "6442450944", "cpus": 8}`), node); err != nil {
			t.Fatal(err)
		}
		b, err := proto.Marshal(node)
		if err != nil {
			t.Fatal(err)
		}

		var controller fleetv1.HostReadings
		if err := proto.Unmarshal(b, &controller); err != nil {
			t.Fatal(err)
		}
		if got := controller.GetLoadPercent(); got != 42.5 {
			t.Errorf("load_percent = %v, want 42.5", got)
		}
		if got := controller.GetMemoryPercent(); got != 61.25 {
			t.Errorf("memory_percent = %v, want 61.25", got)
		}
		if controller.GetCpu() != nil || controller.GetDisk() != nil || controller.GetNet() != nil {
			t.Errorf("cpu, disk and net = %v, %v, %v, want all unset",
				controller.GetCpu(), controller.GetDisk(), controller.GetNet())
		}
	})

	t.Run("a new reading decodes on the previous release's fields", func(t *testing.T) {
		in := &fleetv1.HostReadings{
			LoadPercent:   42.5,
			MemoryPercent: 61.25,
			Cpu:           &fleetv1.HostCpu{BusyPercent: 37.5},
			Disk:          &fleetv1.HostDisk{UsedPercent: 49, ReadBytesPerSec: 6000, WriteBytesPerSec: 2000000},
			Net:           &fleetv1.HostNet{RxBytesPerSec: 1000000, TxBytesPerSec: 298000},
		}
		b, err := proto.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}

		// The previous release's controller decodes the reading with the fields it knows; the new ones stay unknown to it.
		md := previousHostReadings(t)
		old := dynamicpb.NewMessage(md)
		if err := proto.Unmarshal(b, old); err != nil {
			t.Fatal(err)
		}
		load := md.Fields().ByName("load_percent")
		memory := md.Fields().ByName("memory_percent")
		if load == nil || memory == nil {
			t.Fatal("previous HostReadings has no load_percent or memory_percent")
		}
		if got := old.Get(load).Float(); got != 42.5 {
			t.Errorf("load_percent = %v, want 42.5", got)
		}
		if got := old.Get(memory).Float(); got != 61.25 {
			t.Errorf("memory_percent = %v, want 61.25", got)
		}
	})
}
